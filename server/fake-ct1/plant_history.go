package main

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	plantAlarmCategory          = "alarm"
	plantComponentAlarmCategory = "component_alarm"
	plantFaultCategory          = "fault"
	plantFaultCodeName          = "fault_code"
	plantFaultBitmapName        = "error_bitmap"
	demoPlantFaultComponentID   = "air-conditioner-1"
	demoActiveFaultComponentID  = "air-conditioner-2"
)

// seedPlantHistory records the component faults and PLC alarms in the demo.
func (s *ContainerState) seedPlantHistory() {
	recoveredAlarm := simulatedPlantAlarm{
		ID: "component-error-bitmap:air-conditioner-1:bit:2", Name: "high-pressure alarm",
		Severity: "SEVERITY_ERROR", ComponentID: demoPlantFaultComponentID,
	}
	activeAlarm := simulatedPlantAlarm{
		ID: "component-error-bitmap:air-conditioner-2:bit:3", Name: "low-pressure alarm",
		Severity: "SEVERITY_ERROR", ComponentID: demoActiveFaultComponentID,
	}
	for _, change := range []struct {
		at     time.Time
		alarm  simulatedPlantAlarm
		bitmap float64
		active bool
	}{
		{s.StartTime.Add(-90 * time.Minute), recoveredAlarm, 1 << 2, true},
		{s.StartTime.Add(-80 * time.Minute), recoveredAlarm, 1 << 2, false},
		{s.StartTime.Add(-20 * time.Minute), activeAlarm, 1 << 3, true},
	} {
		for _, reading := range []struct {
			name      string
			faultedAt float64
		}{
			{plantFaultCodeName, 7},
			{plantFaultBitmapName, change.bitmap},
		} {
			previous, value := 0.0, reading.faultedAt
			if !change.active {
				previous, value = value, previous
			}
			s.recordPlantEvent(change.at, &mdk.ContainerPlantEvent{
				Category: plantFaultCategory, ComponentId: change.alarm.ComponentID, Name: reading.name,
				NumberValue: &value, PreviousNumberValue: &previous,
			})
		}
		s.recordPlantAlarmEvent(change.at, plantComponentAlarmCategory, change.alarm, change.active, new(!change.active))
	}
	for _, alarm := range s.plantAlarms {
		s.recordPlantAlarmEvent(s.StartTime, plantAlarmCategory, alarm, true, nil)
	}
}

// plantComponentTelemetryAt applies recorded changes through the sample time.
// A recorded zero stays present after a component recovers.
func (s *ContainerState) plantComponentTelemetryAt(at time.Time) ([]plantFault, []plantAlarm) {
	if len(s.plantEvents) == 0 {
		return nil, nil
	}
	faults := make(map[string]plantFault)
	alarms := make(map[string]plantAlarm)
	for _, event := range s.plantEvents {
		if event.GetObservedAt().AsTime().After(at) {
			break
		}
		id := event.GetComponentId()
		switch event.GetCategory() {
		case plantFaultCategory:
			fault := faults[id]
			fault.ComponentID = id
			switch event.GetName() {
			case plantFaultCodeName:
				fault.Code = uint32(event.GetNumberValue())
			case plantFaultBitmapName:
				fault.ErrorBitmap = new(uint32(event.GetNumberValue()))
			default:
				continue
			}
			faults[id] = fault
		case plantComponentAlarmCategory:
			if !event.GetBoolValue() {
				delete(alarms, id)
				continue
			}
			alarms[id] = plantAlarm{
				ID: id, Name: event.GetName(), Scope: "air_conditioner",
				Severity: event.GetSeverity().String(), ComponentID: event.GetAffectedComponentId(),
			}
		}
	}
	return slices.SortedFunc(maps.Values(faults), func(a, b plantFault) int {
			return cmp.Compare(a.ComponentID, b.ComponentID)
		}), slices.SortedFunc(maps.Values(alarms), func(a, b plantAlarm) int {
			return cmp.Compare(a.ID, b.ID)
		})
}

func (s *ContainerState) recordPlantEvent(at time.Time, event *mdk.ContainerPlantEvent) {
	event.Id = int64(len(s.plantEvents)) + 1
	event.ObservedAt = timestamppb.New(at)
	s.plantEvents = append(s.plantEvents, event)
}

func (s *ContainerState) recordPlantAlarmEvent(at time.Time, category string, alarm simulatedPlantAlarm, active bool, previous *bool) {
	s.recordPlantEvent(at, &mdk.ContainerPlantEvent{
		Category: category, ComponentId: alarm.ID, Name: alarm.Name, AffectedComponentId: alarm.ComponentID,
		Severity: mdk.Severity(mdk.Severity_value[alarm.Severity]), BoolValue: &active, PreviousBoolValue: previous,
	})
}

func plantHistoryRange(window *mdk.TimeRange) (time.Time, time.Time, error) {
	if window == nil {
		return time.Time{}, time.Time{}, nil
	}
	if !window.GetStart().IsValid() || !window.GetEnd().IsValid() {
		return time.Time{}, time.Time{}, invalidArgument("Enter a valid start time and end time.")
	}
	start, end := window.GetStart().AsTime(), window.GetEnd().AsTime()
	if !end.After(start) {
		return time.Time{}, time.Time{}, invalidArgument("The end time must be after the start time.")
	}
	return start, end, nil
}

func (s *ContainerState) listPlantEvents(req *mdk.ListContainerPlantEventsRequest) (*mdk.ListContainerPlantEventsResponse, error) {
	start, end, err := plantHistoryRange(req.GetRange())
	if err != nil {
		return nil, err
	}
	limit := int(min(req.GetLimit(), 1001))
	if limit == 0 {
		limit = 200
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := &mdk.ListContainerPlantEventsResponse{}
	for _, event := range slices.Backward(s.plantEvents) {
		at := event.GetObservedAt().AsTime()
		if req.GetRange() != nil && !inWindow(at, start, end) {
			continue
		}
		if req.GetCategory() != "" && req.GetCategory() != event.GetCategory() {
			continue
		}
		if req.GetComponentId() != "" && req.GetComponentId() != event.GetComponentId() {
			continue
		}
		out.Events = append(out.Events, event)
		if len(out.Events) == limit {
			break
		}
	}
	return out, nil
}

type plantAlarmPageToken struct {
	StartedAt time.Time `json:"started_at"`
	EventID   int64     `json:"event_id"`
}

func (s *ContainerState) listPlantAlarmEpisodes(req *mdk.ListContainerPlantAlarmEpisodesRequest) (*mdk.ListContainerPlantAlarmEpisodesResponse, error) {
	start, end, err := plantHistoryRange(req.GetRange())
	if err != nil {
		return nil, err
	}
	limit := int(min(req.GetLimit(), 1000))
	if limit == 0 {
		limit = 100
	}
	for _, severity := range req.GetSeverities() {
		if severity < mdk.Severity_SEVERITY_INFO || severity > mdk.Severity_SEVERITY_CRITICAL {
			return nil, invalidArgument("Choose an alarm severity from SEVERITY_INFO, SEVERITY_WARNING, SEVERITY_ERROR, or SEVERITY_CRITICAL.")
		}
	}
	var cursor plantAlarmPageToken
	if token := strings.TrimSpace(req.GetPageToken()); token != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.StartedAt.IsZero() || cursor.EventID <= 0 {
			return nil, invalidArgument("The alarm page token is invalid. Request the first page again.")
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	type alarmKey struct{ category, id, name string }
	clears := make(map[alarmKey]*timestamppb.Timestamp)
	component := strings.TrimSpace(req.GetComponentId())
	out := &mdk.ListContainerPlantAlarmEpisodesResponse{}
	for _, event := range slices.Backward(s.plantEvents) {
		if event.GetCategory() != plantAlarmCategory && event.GetCategory() != plantComponentAlarmCategory {
			continue
		}
		key := alarmKey{event.GetCategory(), event.GetComponentId(), event.GetName()}
		if !event.GetBoolValue() {
			clears[key] = event.GetObservedAt()
			continue
		}
		clearedAt := clears[key]
		delete(clears, key)
		active := clearedAt == nil
		at := event.GetObservedAt().AsTime()
		if req.GetRange() != nil && (!at.Before(end) || (!active && !clearedAt.AsTime().After(start))) {
			continue
		}
		if !cursor.StartedAt.IsZero() && (at.After(cursor.StartedAt) || (at.Equal(cursor.StartedAt) && event.GetId() >= cursor.EventID)) {
			continue
		}
		if component != "" && component != event.GetAffectedComponentId() ||
			req.Active != nil && req.GetActive() != active ||
			len(req.GetSeverities()) > 0 && !slices.Contains(req.GetSeverities(), event.GetSeverity()) {
			continue
		}
		if len(out.Episodes) == limit {
			last := out.Episodes[limit-1]
			body, err := json.Marshal(plantAlarmPageToken{StartedAt: last.GetStartedAt().AsTime(), EventID: last.GetOpeningEventId()})
			if err != nil {
				return nil, err
			}
			out.NextPageToken = base64.RawURLEncoding.EncodeToString(body)
			break
		}
		out.Episodes = append(out.Episodes, &mdk.ContainerPlantAlarmEpisode{
			OpeningEventId: event.GetId(), AlarmId: event.GetComponentId(), Name: event.GetName(),
			Severity: event.GetSeverity(), ComponentId: event.GetAffectedComponentId(),
			StartedAt: event.GetObservedAt(), ClearedAt: clearedAt, Active: active,
			FirstSeenTruncated: event.PreviousBoolValue == nil,
		})
	}
	return out, nil
}
