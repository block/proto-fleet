package sdk

import (
	"bytes"
	"strings"
	"testing"
	"time"

	pb "github.com/block/proto-fleet/server/sdk/v1/pb/generated"
	"github.com/stretchr/testify/require"
)

const evidenceMAC = "02:c1:00:00:00:01"

var evidenceCapturedAt = time.Date(2026, 12, 20, 6, 30, 0, 123456000, time.UTC)

func evidenceListRequest() ControllerRecordsRequest {
	return ControllerRecordsRequest{Kind: ControllerRecordsKindEvidenceList, Evidence: &RecoveryEvidenceQuery{MACAddress: evidenceMAC}}
}

func evidenceRequest(id string) ControllerRecordsRequest {
	return ControllerRecordsRequest{Kind: ControllerRecordsKindEvidence, Evidence: &RecoveryEvidenceQuery{MACAddress: evidenceMAC, EvidenceID: id}}
}

func evidenceSummary(id string) RecoveryEvidenceSummary {
	return RecoveryEvidenceSummary{EvidenceID: id, EpisodeID: "episode-1", MACAddress: evidenceMAC, Trigger: "power_recovery", Causes: []string{"HASHBOARD_ERROR_CAUSE_BOARD_UNDER_VOLTAGE"}, CapturedAt: evidenceCapturedAt, CapturedBy: "ct1-a", Truncated: true, PayloadBytes: 42}
}

func evidenceResult(evidence RecoveryEvidenceResult) ControllerRecordsResult {
	return ControllerRecordsResult{Evidence: &evidence}
}

func TestRecoveryEvidenceRequestValidation(t *testing.T) {
	require.NoError(t, evidenceListRequest().Validate())
	require.NoError(t, evidenceRequest("5f0c7a50-7a2b-4f0e-9d44-2f6f3f3a1b10").Validate())
	for name, req := range map[string]ControllerRecordsRequest{
		"no query":             {Kind: ControllerRecordsKindEvidenceList},
		"log query too":        {Kind: ControllerRecordsKindEvidenceList, Logs: &ControllerLogQuery{Limit: 1}, Evidence: evidenceListRequest().Evidence},
		"evidence for logs":    {Kind: ControllerRecordsKindLogs, Logs: &ControllerLogQuery{Limit: 1}, Evidence: evidenceListRequest().Evidence},
		"serial number":        {Kind: ControllerRecordsKindEvidenceList, Evidence: &RecoveryEvidenceQuery{MACAddress: "CT1-0001"}},
		"uppercase MAC":        {Kind: ControllerRecordsKindEvidenceList, Evidence: &RecoveryEvidenceQuery{MACAddress: strings.ToUpper(evidenceMAC)}},
		"long hardware ID":     {Kind: ControllerRecordsKindEvidenceList, Evidence: &RecoveryEvidenceQuery{MACAddress: "02:c1:00:00:00:00:00:01"}},
		"list with an ID":      {Kind: ControllerRecordsKindEvidenceList, Evidence: &RecoveryEvidenceQuery{MACAddress: evidenceMAC, EvidenceID: "a"}},
		"snapshot without ID":  evidenceRequest(""),
		"ID with a space":      evidenceRequest("a b"),
		"ID with control text": evidenceRequest("a\n"),
		"long ID":              evidenceRequest(strings.Repeat("a", recoveryEvidenceIDMaxBytes+1)),
	} {
		require.Error(t, req.Validate(), name)
	}
}

func TestRecoveryEvidenceResultAnswersExactlyTheQuery(t *testing.T) {
	list, detail := evidenceListRequest(), evidenceRequest("a")
	document := []byte(`{"version":1}`)
	read := func(change func(*RecoveryEvidenceSummary), document []byte) ControllerRecordsResult {
		summary := evidenceSummary("a")
		if change != nil {
			change(&summary)
		}
		return evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshot: &RecoveryEvidenceSnapshot{Summary: summary, Document: document}})
	}
	require.NoError(t, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead}).Validate(list), "an empty list is a completed read")
	require.NoError(t, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshots: []RecoveryEvidenceSummary{evidenceSummary("a"), evidenceSummary("b")}, LimitReached: true}).Validate(list))
	require.NoError(t, read(nil, document).Validate(detail))
	for _, outcome := range []RecoveryEvidenceOutcome{RecoveryEvidenceUnavailable, RecoveryEvidenceUnsupported, RecoveryEvidenceInvalid} {
		require.NoError(t, evidenceResult(RecoveryEvidenceResult{Outcome: outcome, Code: "Unavailable"}).Validate(list))
		require.NoError(t, evidenceResult(RecoveryEvidenceResult{Outcome: outcome}).Validate(detail))
	}
	for _, outcome := range []RecoveryEvidenceOutcome{RecoveryEvidenceNotFound, RecoveryEvidenceTooLarge} {
		require.NoError(t, evidenceResult(RecoveryEvidenceResult{Outcome: outcome}).Validate(detail))
		require.Error(t, evidenceResult(RecoveryEvidenceResult{Outcome: outcome}).Validate(list), "a list has no %s outcome", outcome)
	}

	other := evidenceSummary("a")
	other.MACAddress = "02:c1:00:00:00:02"
	long := strings.Repeat("x", recoveryEvidenceFieldMaxBytes+1)
	for name, tc := range map[string]struct {
		req    ControllerRecordsRequest
		result ControllerRecordsResult
	}{
		"missing result":         {list, ControllerRecordsResult{}},
		"logs for evidence":      {list, ControllerRecordsResult{Logs: &ControllerLogSnapshot{Coverage: ControllerLogRetained}}},
		"evidence for logs":      {logsRequest(1), evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead})},
		"unknown outcome":        {list, evidenceResult(RecoveryEvidenceResult{Outcome: "partial"})},
		"rows without a read":    {list, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceUnavailable, Snapshots: []RecoveryEvidenceSummary{evidenceSummary("a")}})},
		"list over the limit":    {list, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshots: make([]RecoveryEvidenceSummary, RecoveryEvidenceListLimit+1)})},
		"another board in list":  {list, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshots: []RecoveryEvidenceSummary{evidenceSummary("a"), other}})},
		"row without an ID":      {list, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshots: []RecoveryEvidenceSummary{evidenceSummary("")}})},
		"snapshot for a list":    {list, read(nil, document)},
		"list for a snapshot":    {detail, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshots: []RecoveryEvidenceSummary{evidenceSummary("a")}})},
		"no snapshot":            {detail, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead})},
		"another board":          {detail, read(func(s *RecoveryEvidenceSummary) { s.MACAddress = other.MACAddress }, document)},
		"another evidence ID":    {detail, read(func(s *RecoveryEvidenceSummary) { s.EvidenceID = "b" }, document)},
		"no capture time":        {detail, read(func(s *RecoveryEvidenceSummary) { s.CapturedAt = time.Time{} }, document)},
		"unbounded trigger":      {detail, read(func(s *RecoveryEvidenceSummary) { s.Trigger = long }, document)},
		"unbounded cause":        {detail, read(func(s *RecoveryEvidenceSummary) { s.Causes = []string{long} }, document)},
		"too many causes":        {detail, read(func(s *RecoveryEvidenceSummary) { s.Causes = make([]string, recoveryEvidenceMaxCauses+1) }, document)},
		"empty document":         {detail, read(nil, nil)},
		"document over the cap":  {detail, read(nil, bytes.Repeat([]byte("1"), RecoveryEvidenceMaxBytes+1))},
		"document is not UTF-8":  {detail, read(nil, []byte{'"', 0xff, '"'})},
		"unbounded status name":  {detail, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceNotFound, Code: long})},
		"limit flag on snapshot": {detail, evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, LimitReached: true, Snapshot: read(nil, document).Evidence.Snapshot})},
	} {
		require.Error(t, tc.result.Validate(tc.req), name)
	}
}

// A document crosses the plugin and the Fleet Node in the encoded result, so
// every byte must survive both, up to the largest document Fleet relays.
func TestRecoveryEvidenceDocumentCrossesThePluginByteForByte(t *testing.T) {
	filler := func(text string) []byte {
		return []byte(strings.Repeat(text, RecoveryEvidenceMaxBytes/len(text)+1)[:RecoveryEvidenceMaxBytes])
	}
	for name, document := range map[string][]byte{
		"spacing and order":    []byte("{ \"b\": 1,\t\"a\" : [ 1.0, 1e3 ],\r\n \"b\": 2 }\n"),
		"escapes and markup":   []byte(`{"text":"\u003cb\u003e <b>&amp;</b> \/ \ufffd \"quoted\" \\u0000"}`),
		"separators":           []byte("{\"text\":\"a\u2028b\u2029c\u00e9\U0001F600\"}"),
		"not JSON":             []byte("\x00\x01 truncated {"),
		"largest, all quotes":  filler(`"`),
		"largest, all control": filler("\x01"),
	} {
		t.Run(name, func(t *testing.T) {
			req := evidenceRequest("a")
			result := evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshot: &RecoveryEvidenceSnapshot{Summary: evidenceSummary("a"), Document: document}})
			var got ControllerRecordsRequest
			server := &DriverGRPCServer{devices: map[string]Device{"ct1": controllerRecordsDevice{result: result, got: &got}}}
			data, err := EncodeControllerRecords(req)
			require.NoError(t, err)
			response, err := server.ControllerRecords(t.Context(), &pb.ControllerRecordsRequest{Ref: &pb.DeviceRef{DeviceId: "ct1"}, Payload: data})
			require.NoError(t, err)
			require.Equal(t, req, got)
			require.LessOrEqual(t, len(response.Payload), controllerRecordsBudget)

			decoded, err := (&DeviceGRPCClient{client: controllerRecordsResponseClient{payload: response.Payload}}).ControllerRecords(t.Context(), req)
			require.NoError(t, err)
			require.Equal(t, result.Evidence.Snapshot.Summary, decoded.Evidence.Snapshot.Summary)
			require.True(t, bytes.Equal(document, decoded.Evidence.Snapshot.Document), "the document changed")
		})
	}
}

func TestOversizedRecoveryEvidenceIsRefusedNotCut(t *testing.T) {
	document := bytes.Repeat([]byte("1"), RecoveryEvidenceMaxBytes+1)
	result := evidenceResult(RecoveryEvidenceResult{Outcome: RecoveryEvidenceRead, Snapshot: &RecoveryEvidenceSnapshot{Summary: evidenceSummary("a"), Document: document}})
	require.Len(t, BoundControllerRecords(result).Evidence.Snapshot.Document, len(document), "bounding never cuts a document")

	var got ControllerRecordsRequest
	server := &DriverGRPCServer{devices: map[string]Device{"ct1": controllerRecordsDevice{result: result, got: &got}}}
	data, err := EncodeControllerRecords(evidenceRequest("a"))
	require.NoError(t, err)
	_, err = server.ControllerRecords(t.Context(), &pb.ControllerRecordsRequest{Ref: &pb.DeviceRef{DeviceId: "ct1"}, Payload: data})
	require.ErrorContains(t, err, "invalid recovery evidence document")
}

// Older plugins and Fleet Nodes reject unknown request fields. Log and audit
// requests must therefore stay exactly as those versions know them.
func TestLogAndAuditRequestsKeepTheirWireFormat(t *testing.T) {
	start := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	for want, req := range map[string]ControllerRecordsRequest{
		`{"kind":"logs","controller_id":"ct1-a","logs":{"limit":5,"min_severity":"warn","component":"plant"}}`:   {Kind: ControllerRecordsKindLogs, ControllerID: "ct1-a", Logs: &ControllerLogQuery{Limit: 5, MinSeverity: ControllerLogWarn, Component: "plant"}},
		`{"kind":"audit","audit":{"start":"2026-11-14T08:00:00Z","end":"2026-11-14T09:00:00Z","limit":100}}`:     auditRequest(start, start.Add(time.Hour)),
		`{"kind":"recovery_evidence_list","evidence":{"mac_address":"02:c1:00:00:00:01"}}`:                       evidenceListRequest(),
		`{"kind":"recovery_evidence","evidence":{"mac_address":"02:c1:00:00:00:01","evidence_id":"snapshot-1"}}`: evidenceRequest("snapshot-1"),
	} {
		data, err := EncodeControllerRecords(req)
		require.NoError(t, err)
		require.Equal(t, want, string(data))
		decoded, err := DecodeControllerRecordsRequest(data)
		require.NoError(t, err)
		require.Equal(t, req, decoded)
	}
}
