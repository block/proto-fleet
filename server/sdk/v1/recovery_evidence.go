package sdk

import (
	"fmt"
	"net"
	"time"
	"unicode/utf8"
)

// CapabilityRecoveryEvidence marks drivers that read the recovery snapshots a
// controller retained for one hashboard. A driver that has only
// CapabilityControllerRecords rejects these reads, so callers check this first
// and can say which part to update.
const CapabilityRecoveryEvidence = "recovery_evidence"

const (
	// ControllerRecordsKindEvidenceList lists one board's snapshots, without
	// their documents.
	ControllerRecordsKindEvidenceList = "recovery_evidence_list"
	// ControllerRecordsKindEvidence reads one snapshot with its document.
	ControllerRecordsKindEvidence = "recovery_evidence"

	// RecoveryEvidenceListLimit is the controller's own cap on one list. It
	// keeps far fewer snapshots than this per board.
	RecoveryEvidenceListLimit = 100
	// RecoveryEvidenceMaxBytes bounds one relayed document, at four times what a
	// controller can store. A larger document is refused, never cut.
	RecoveryEvidenceMaxBytes = 1 << 20

	recoveryEvidenceIDMaxBytes    = 128
	recoveryEvidenceFieldMaxBytes = 256
	recoveryEvidenceMaxCauses     = 64
)

// RecoveryEvidenceOutcome says how a read ended. A driver reports each answer it
// can classify as an outcome, not as an error. Plugin and Fleet Node errors do
// not keep the difference between a missing snapshot and a lost device handle,
// or between an offline controller and a failed command.
type RecoveryEvidenceOutcome string

const (
	// The controller answered. A list can be empty.
	RecoveryEvidenceRead RecoveryEvidenceOutcome = "read"
	// The controller has no snapshot of this board with this ID.
	RecoveryEvidenceNotFound RecoveryEvidenceOutcome = "not_found"
	// No controller answered, or it could not read its snapshots.
	RecoveryEvidenceUnavailable RecoveryEvidenceOutcome = "unavailable"
	// The controller software does not have these reads.
	RecoveryEvidenceUnsupported RecoveryEvidenceOutcome = "unsupported"
	// The document is larger than RecoveryEvidenceMaxBytes.
	RecoveryEvidenceTooLarge RecoveryEvidenceOutcome = "too_large"
	// The answer was for another board or snapshot, or broke these bounds.
	RecoveryEvidenceInvalid RecoveryEvidenceOutcome = "invalid"
)

// RecoveryEvidenceQuery selects one board's snapshots.
type RecoveryEvidenceQuery struct {
	// The board's MAC address, lowercase and separated by colons.
	MACAddress string `json:"mac_address"`
	// The snapshot to read. Empty for a list.
	EvidenceID string `json:"evidence_id,omitempty"`
}

type RecoveryEvidenceResult struct {
	Outcome RecoveryEvidenceOutcome `json:"outcome"`
	// Name of the gRPC status behind a failed read. The controller's error text
	// is left out, so a log line can never carry part of a snapshot.
	Code string `json:"code,omitempty"`
	// List reads only. Newest first, as the controller sent them.
	Snapshots []RecoveryEvidenceSummary `json:"snapshots,omitempty"`
	// List reads only. The page is full, so older snapshots can exist.
	LimitReached bool `json:"limit_reached,omitempty"`
	// Detail reads only.
	Snapshot *RecoveryEvidenceSnapshot `json:"snapshot,omitempty"`
}

// RecoveryEvidenceSummary describes one snapshot without its document.
type RecoveryEvidenceSummary struct {
	EvidenceID string    `json:"evidence_id"`
	EpisodeID  string    `json:"episode_id,omitempty"`
	MACAddress string    `json:"mac_address"`
	Trigger    string    `json:"trigger,omitempty"`
	Causes     []string  `json:"causes,omitempty"`
	CapturedAt time.Time `json:"captured_at"`
	// Server ID of the controller that captured the snapshot.
	CapturedBy string `json:"captured_by,omitempty"`
	// The controller left data out to keep the document within its own limit.
	Truncated    bool   `json:"truncated,omitempty"`
	PayloadBytes uint32 `json:"payload_bytes,omitempty"`
}

type RecoveryEvidenceSnapshot struct {
	Summary RecoveryEvidenceSummary `json:"summary"`
	// The controller's JSON, byte for byte. Bytes cross the plugin and Fleet
	// Node boundaries as base64, so no text encoding can change them.
	Document []byte `json:"document"`
}

func (q RecoveryEvidenceQuery) validate(kind string) error {
	// The controller treats any other identifier as a serial number.
	mac, err := net.ParseMAC(q.MACAddress)
	if err != nil || len(mac) != 6 || mac.String() != q.MACAddress {
		return fmt.Errorf("hashboard MAC address required")
	}
	if kind == ControllerRecordsKindEvidenceList {
		if q.EvidenceID != "" {
			return fmt.Errorf("a recovery evidence list has no evidence ID")
		}
		return nil
	}
	return validateEvidenceID(q.EvidenceID)
}

func validateEvidenceID(id string) error {
	if id == "" || len(id) > recoveryEvidenceIDMaxBytes {
		return fmt.Errorf("evidence ID must have 1 to %d characters", recoveryEvidenceIDMaxBytes)
	}
	for _, c := range []byte(id) {
		if c <= ' ' || c > '~' {
			return fmt.Errorf("evidence ID must be printable ASCII without spaces")
		}
	}
	return nil
}

// validate checks that the result answers exactly this query, so a faulty
// controller, driver or Fleet Node cannot relay another board's snapshot.
func (r RecoveryEvidenceResult) validate(kind string, q RecoveryEvidenceQuery) error {
	detail := kind == ControllerRecordsKindEvidence
	if len(r.Code) > recoveryEvidenceFieldMaxBytes {
		return fmt.Errorf("recovery evidence status too long")
	}
	switch r.Outcome {
	case RecoveryEvidenceRead:
	case RecoveryEvidenceNotFound, RecoveryEvidenceTooLarge:
		if !detail {
			return fmt.Errorf("invalid recovery evidence list outcome")
		}
		return r.validateEmpty()
	case RecoveryEvidenceUnavailable, RecoveryEvidenceUnsupported, RecoveryEvidenceInvalid:
		return r.validateEmpty()
	default:
		return fmt.Errorf("unknown recovery evidence outcome")
	}
	if detail {
		if r.Snapshot == nil || len(r.Snapshots) > 0 || r.LimitReached {
			return fmt.Errorf("invalid recovery evidence snapshot")
		}
		// Fleet returns the document as a protobuf string.
		if n := len(r.Snapshot.Document); n == 0 || n > RecoveryEvidenceMaxBytes || !utf8.Valid(r.Snapshot.Document) {
			return fmt.Errorf("invalid recovery evidence document")
		}
		return r.Snapshot.Summary.validate(q)
	}
	if r.Snapshot != nil || len(r.Snapshots) > RecoveryEvidenceListLimit {
		return fmt.Errorf("invalid recovery evidence list")
	}
	for _, summary := range r.Snapshots {
		if err := summary.validate(q); err != nil {
			return err
		}
	}
	return nil
}

func (r RecoveryEvidenceResult) validateEmpty() error {
	if len(r.Snapshots) > 0 || r.LimitReached || r.Snapshot != nil {
		return fmt.Errorf("recovery evidence without a completed read")
	}
	return nil
}

func (s RecoveryEvidenceSummary) validate(q RecoveryEvidenceQuery) error {
	if s.MACAddress != q.MACAddress {
		return fmt.Errorf("recovery evidence is from another hashboard")
	}
	if q.EvidenceID != "" && s.EvidenceID != q.EvidenceID {
		return fmt.Errorf("recovery evidence has another evidence ID")
	}
	if err := validateEvidenceID(s.EvidenceID); err != nil {
		return err
	}
	if s.CapturedAt.IsZero() {
		return fmt.Errorf("recovery evidence has no capture time")
	}
	if len(s.Causes) > recoveryEvidenceMaxCauses {
		return fmt.Errorf("recovery evidence has too many causes")
	}
	for _, field := range append([]string{s.EpisodeID, s.Trigger, s.CapturedBy}, s.Causes...) {
		if jsonTextLen(field) > recoveryEvidenceFieldMaxBytes {
			return fmt.Errorf("recovery evidence field too long")
		}
	}
	return nil
}
