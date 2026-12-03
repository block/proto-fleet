package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2/mdkv2connect"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	plantAlarmEpisodesPath = "/api/v2/telemetry/container/alarms"
	plantEventsPath        = "/api/v2/telemetry/container/events"
)

func getPlantHistory(t *testing.T, srv *httptest.Server, path string, out proto.Message) {
	t.Helper()
	var raw json.RawMessage
	getJSON(t, srv, path, &raw)
	if err := protojson.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

func TestPlantAlarmHistoryAcrossRESTAndConnect(t *testing.T) {
	srv, state := newAlarmConnectServer(t, alarmConfig(true, false))
	client := mdkv2connect.NewTelemetryServiceClient(srv.Client(), srv.URL)
	query := url.Values{"active": {"true"}, "limit": {"1"}, "severities": {"SEVERITY_WARNING", "SEVERITY_CRITICAL"}}
	first := new(mdk.ListContainerPlantAlarmEpisodesResponse)
	getPlantHistory(t, srv, plantAlarmEpisodesPath+"?"+query.Encode(), first)
	firstRows := first.GetEpisodes()
	if len(firstRows) != 1 || firstRows[0].GetAlarmId() != "tank-b-outlet-over-temperature" ||
		!firstRows[0].GetFirstSeenTruncated() || first.GetNextPageToken() == "" {
		t.Fatalf("newest active alarm page = %v", first)
	}

	second, err := client.ListContainerPlantAlarmEpisodes(t.Context(), connect.NewRequest(&mdk.ListContainerPlantAlarmEpisodesRequest{
		Limit: 1, Active: new(true), PageToken: first.GetNextPageToken(),
		Severities: []mdk.Severity{mdk.Severity_SEVERITY_WARNING, mdk.Severity_SEVERITY_CRITICAL},
	}))
	if err != nil {
		t.Fatal(err)
	}
	secondRows := second.Msg.GetEpisodes()
	if len(secondRows) != 1 || secondRows[0].GetAlarmId() != "coolant-low-pressure" || second.Msg.GetNextPageToken() != "" {
		t.Fatalf("older active alarm page = %v", second.Msg)
	}

	resetAt := state.StartTime.Add(time.Minute)
	state.mu.Lock()
	state.now = func() time.Time { return resetAt }
	state.mu.Unlock()
	power := mdkv2connect.NewPowerServiceClient(srv.Client(), srv.URL)
	for range 2 {
		if _, err := power.ResetContainerAlarm(t.Context(), connect.NewRequest(&mdk.ResetContainerAlarmRequest{})); err != nil {
			t.Fatal(err)
		}
	}
	cleared := new(mdk.ListContainerPlantAlarmEpisodesResponse)
	getPlantHistory(t, srv, plantAlarmEpisodesPath+"?active=false&componentId=coolant-pump", cleared)
	if rows := cleared.GetEpisodes(); len(rows) != 1 || rows[0].GetOpeningEventId() != secondRows[0].GetOpeningEventId() ||
		rows[0].GetActive() || !rows[0].GetClearedAt().AsTime().Equal(resetAt) {
		t.Fatalf("cleared alarm = %v", cleared)
	}

	events := new(mdk.ListContainerPlantEventsResponse)
	getPlantHistory(t, srv, plantEventsPath+"?category=alarm&componentId=coolant-low-pressure", events)
	if rows := events.GetEvents(); len(rows) != 2 || rows[0].BoolValue == nil || rows[0].GetBoolValue() ||
		!rows[0].GetPreviousBoolValue() || rows[0].GetAffectedComponentId() != "coolant-pump" || !rows[1].GetBoolValue() {
		t.Fatalf("alarm transition history = %v", events)
	}
}

func TestPlantHistoryRangesAndFaults(t *testing.T) {
	srv, state := newAlarmConnectServer(t, alarmConfig(true, false))
	faultStarted := state.StartTime.Add(-90 * time.Minute)
	faultCleared := state.StartTime.Add(-80 * time.Minute)
	query := url.Values{
		"category":    {"fault"},
		"componentId": {demoPlantFaultComponentID},
		"range.start": {faultStarted.Format(time.RFC3339Nano)},
		"range.end":   {faultCleared.Format(time.RFC3339Nano)},
		"limit":       {"1"},
	}
	events := new(mdk.ListContainerPlantEventsResponse)
	getPlantHistory(t, srv, plantEventsPath+"?"+query.Encode(), events)
	if rows := events.GetEvents(); len(rows) != 1 || rows[0].GetName() != "error_bitmap" || rows[0].GetNumberValue() != 4 ||
		rows[0].PreviousNumberValue == nil || rows[0].GetPreviousNumberValue() != 0 {
		t.Fatalf("fault history in half-open range = %v", events)
	}

	query.Del("category")
	query.Set("active", "false")
	query.Set("range.start", faultStarted.Add(time.Minute).Format(time.RFC3339Nano))
	episodes := new(mdk.ListContainerPlantAlarmEpisodesResponse)
	getPlantHistory(t, srv, plantAlarmEpisodesPath+"?"+query.Encode(), episodes)
	if rows := episodes.GetEpisodes(); len(rows) != 1 || rows[0].GetName() != "high-pressure alarm" ||
		rows[0].GetFirstSeenTruncated() || !rows[0].GetClearedAt().AsTime().Equal(faultCleared) {
		t.Fatalf("overlapping component alarm = %v", episodes)
	}
	query.Set("range.start", faultCleared.Format(time.RFC3339Nano))
	query.Set("range.end", state.StartTime.Format(time.RFC3339Nano))
	getPlantHistory(t, srv, plantAlarmEpisodesPath+"?"+query.Encode(), episodes)
	if len(episodes.GetEpisodes()) != 0 {
		t.Fatalf("alarm closed at range start = %v", episodes)
	}

	var health containerTelemetryResponse
	getJSON(t, srv, "/api/v2/telemetry/container", &health)
	wantReadings := []struct {
		component string
		code      uint32
		bitmap    uint32
	}{
		{demoPlantFaultComponentID, 0, 0},
		{demoActiveFaultComponentID, 7, 8},
	}
	if len(health.Faults) != len(wantReadings) {
		t.Fatalf("current component fault readings = %+v", health.Faults)
	}
	for index, want := range wantReadings {
		fault := health.Faults[index]
		if fault.ComponentID != want.component || fault.Code != want.code ||
			fault.ErrorBitmap == nil || *fault.ErrorBitmap != want.bitmap {
			t.Fatalf("current fault for %s = %+v", want.component, fault)
		}
		query := url.Values{"category": {"fault"}, "componentId": {want.component}, "limit": {"2"}}
		getPlantHistory(t, srv, plantEventsPath+"?"+query.Encode(), events)
		if rows := events.GetEvents(); len(rows) != 2 || rows[0].GetName() != plantFaultBitmapName ||
			rows[0].GetNumberValue() != float64(want.bitmap) || rows[1].GetName() != plantFaultCodeName ||
			rows[1].GetNumberValue() != float64(want.code) {
			t.Fatalf("most recent recorded readings for %s = %v", want.component, events)
		}
	}

	// At the onset of the recovered fault, the journal still shows it as active.
	if faults, alarms := state.plantComponentTelemetryAt(faultStarted); len(faults) != 1 ||
		faults[0].Code != 7 || faults[0].ErrorBitmap == nil || *faults[0].ErrorBitmap != 4 || len(alarms) != 1 {
		t.Fatalf("fault and alarm at onset = %+v, %+v", faults, alarms)
	}
}

func TestPlantHistoryInvalidRequests(t *testing.T) {
	srv, _ := newAlarmConnectServer(t, testConfig())
	for _, path := range []string{
		plantEventsPath + "?range.start=2026-09-18T00:00:00Z",
		plantEventsPath + "?limit=-1",
		plantAlarmEpisodesPath + "?active=unknown",
		plantAlarmEpisodesPath + "?severities=SEVERITY_UNSPECIFIED",
		plantAlarmEpisodesPath + "?pageToken=invalid",
	} {
		resp, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s returned %d, want 400", path, resp.StatusCode)
		}
	}
}

func TestRESTPlantAlarmSeverityParsing(t *testing.T) {
	srv, _ := newAlarmConnectServer(t, alarmConfig(true, false))
	episodes := new(mdk.ListContainerPlantAlarmEpisodesResponse)
	getPlantHistory(t, srv, plantAlarmEpisodesPath+"?severities=", episodes)
	if len(episodes.GetEpisodes()) != 4 {
		t.Fatalf("empty severity filtered alarm episodes: %v", episodes)
	}
	getPlantHistory(t, srv, plantAlarmEpisodesPath+"?severities=&severities=2", episodes)
	if rows := episodes.GetEpisodes(); len(rows) != 1 || rows[0].GetSeverity() != mdk.Severity_SEVERITY_WARNING {
		t.Fatalf("numeric warning severity filter = %v", episodes)
	}

	for _, value := range []string{"warning", "2147483648", "4294967298"} {
		resp, err := srv.Client().Get(srv.URL + plantAlarmEpisodesPath + "?severities=" + value)
		if err != nil {
			t.Fatal(err)
		}
		var body errorResponse
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || err != nil ||
			!strings.Contains(body.Message, "Invalid alarm severity") || !strings.Contains(body.Message, value) {
			t.Errorf("invalid severity %q returned %d, %v, decode error %v", value, resp.StatusCode, body, err)
		}
	}
}

func TestPlantHistoryNativeGRPC(t *testing.T) {
	state := newContainerState(alarmConfig(true, false), time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC))
	state.now = func() time.Time { return state.StartTime }
	server := newGRPCServer(state)
	listener := bufconn.Listen(1024 * 1024)
	t.Cleanup(server.Stop)
	go func() { _ = server.Serve(listener) }()
	conn, err := grpc.NewClient("passthrough:///fake-ct1",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := mdk.NewTelemetryServiceClient(conn)
	episodes, err := client.ListContainerPlantAlarmEpisodes(ctx, &mdk.ListContainerPlantAlarmEpisodesRequest{})
	if err != nil || len(episodes.GetEpisodes()) != 4 {
		t.Fatalf("native alarm history = %v, %v", episodes, err)
	}
	events, err := client.ListContainerPlantEvents(ctx, &mdk.ListContainerPlantEventsRequest{Category: "component_alarm"})
	if err != nil || len(events.GetEvents()) != 3 {
		t.Fatalf("native component alarm events = %v, %v", events, err)
	}
}
