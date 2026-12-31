// Package models defines the curtailment domain types, kept independent of
// sqlc-generated types so the selector / modes / handler don't import them.
package models

import (
	"time"

	"github.com/google/uuid"

	"github.com/block/proto-fleet/server/internal/domain/curtailment/schedulewindow"
)

// OrgConfig is the per-org candidate-power floor.
type OrgConfig struct {
	OrgID int64
	// MaxDurationDefaultSec is stored but not applied: events have no cap
	// unless their Start sets one.
	MaxDurationDefaultSec int32
	CandidateMinPowerW    int32
}

// ResponseProfile is reusable curtailment response behavior. Automation rules
// bind source triggers to these profiles; profiles themselves do not execute.
type ResponseProfile struct {
	EnabledAutomationRuleCount  int64
	ID                          int64
	OrgID                       int64
	Revision                    uuid.UUID
	ProfileName                 string
	SiteID                      *int64
	ScopeJSON                   []byte
	AuthorizationEnvelopeJSON   []byte
	Mode                        Mode
	Strategy                    Strategy
	Level                       Level
	Priority                    Priority
	TargetKW                    *float64
	ToleranceKW                 *float64
	CurtailBatchSize            *int32
	CurtailBatchIntervalSec     int32
	RestoreBatchSize            int32
	RestoreBatchIntervalSec     int32
	IncludeMaintenance          bool
	ForceIncludeMaintenance     bool
	ForceIncludeAllPairedMiners bool
	PostEventCooldownSec        int32
	FacilityFanDeviceIDs        []int64
	FanOffDelaySec              int32
	FanRestoreDelaySec          int32
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
}

// ResponseProfileFanSettings is the fan state observed before an operation.
// Stores use it as an optimistic guard so a concurrent replacement cannot be
// overwritten or bound by a stale request.
type ResponseProfileFanSettings struct {
	FacilityFanDeviceIDs []int64
	FanOffDelaySec       int32
	FanRestoreDelaySec   int32
}

// ResponseProfileInfrastructureDevice is the protocol-blind device state
// needed while validating a response profile's facility-fan references.
type ResponseProfileInfrastructureDevice struct {
	ID      int64
	SiteID  int64
	Enabled bool
}

// AutomationTriggerType identifies what drives an automation rule: an MQTT
// source's signal, or the windows of a time schedule.
type AutomationTriggerType string

const (
	AutomationTriggerTypeMQTT     AutomationTriggerType = "MQTT"
	AutomationTriggerTypeSchedule AutomationTriggerType = "SCHEDULE"
)

// AutomationSchedule is a SCHEDULE rule's window definition. ServiceUserID is
// the user who last saved the schedule; it attributes scheduled events.
// Revision changes on every save and fences window execution.
type AutomationSchedule struct {
	Definition    schedulewindow.Definition
	ServiceUserID int64
	Revision      uuid.UUID
}

// ScheduledAutomationRule is an enabled SCHEDULE rule as the window producer
// reads it.
type ScheduledAutomationRule struct {
	RuleID   int64
	Schedule AutomationSchedule
}

// AutomationSignal is the latest normalized trigger state for a rule.
type AutomationSignal string

const (
	AutomationSignalOff AutomationSignal = "OFF"
	AutomationSignalOn  AutomationSignal = "ON"
)

// AutomationRule binds an external trigger source to a response profile.
type AutomationRule struct {
	AdminControlsGranted     bool
	BindingStatus            string
	ExecutionStatus          string
	ID                       int64
	OrgID                    int64
	RuleName                 string
	TriggerType              AutomationTriggerType
	MQTTSourceID             int64
	MQTTSourceName           string
	Schedule                 *AutomationSchedule
	ResponseProfileID        int64
	ResponseProfileRevision  uuid.UUID
	ResponseProfileName      string
	ResponseProfileSiteID    *int64
	ResponseProfileScopeJSON []byte
	Enabled                  bool
	LastSignal               *AutomationSignal
	LastSignalAt             *time.Time
	ActiveEventUUID          *uuid.UUID
	LastStartedAt            *time.Time
	LastRestoredAt           *time.Time
	LastError                *string
	LastErrorAt              *time.Time
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

// MQTTSourceActiveCurtailment identifies an MQTT source (enabled or not)
// whose automation has a non-terminal curtailment event.
type MQTTSourceActiveCurtailment struct {
	SourceID       int64
	OrganizationID int64
	SourceName     string
}

// EventState is a typed wrapper for `curtailment_event.state` to keep the
// pending/active/restoring/terminal lifecycle visible in Go.
type EventState string

const (
	EventStatePending               EventState = "pending"
	EventStateActive                EventState = "active"
	EventStateRestoring             EventState = "restoring"
	EventStateCompleted             EventState = "completed"
	EventStateCompletedWithFailures EventState = "completed_with_failures"
	EventStateCancelled             EventState = "cancelled"
	EventStateFailed                EventState = "failed"
)

// IsTerminal reports whether the event has reached a final state.
func (s EventState) IsTerminal() bool {
	switch s {
	case EventStateCompleted, EventStateCompletedWithFailures,
		EventStateCancelled, EventStateFailed:
		return true
	case EventStatePending, EventStateActive, EventStateRestoring:
		return false
	}
	return false
}

// DesiredState values for `curtailment_target.desired_state`. The active
// phase requests "curtailed"; Stop flips non-terminal targets to "active"
// (restore phase). Plain strings rather than a typed alias to match the
// existing column shape; constants give callers a single source of truth.
const (
	DesiredStateCurtailed = "curtailed"
	DesiredStateActive    = "active"
)

// TargetState is a typed wrapper for `curtailment_target.state`.
type TargetState string

const (
	TargetStatePending TargetState = "pending"
	// TargetStateDispatching is the pre-command transient. AdminTerminate's
	// in-flight gate counts DISPATCHING+desired_state='curtailed' rows so a
	// terminate cannot race past an outstanding Curtail.
	TargetStateDispatching   TargetState = "dispatching"
	TargetStateDispatched    TargetState = "dispatched"
	TargetStateConfirmed     TargetState = "confirmed"
	TargetStateDrifted       TargetState = "drifted"
	TargetStateUnavailable   TargetState = "unavailable"
	TargetStateResolved      TargetState = "resolved"
	TargetStateReleased      TargetState = "released"
	TargetStateRestoreFailed TargetState = "restore_failed"
)

// LoopType distinguishes open-loop modes (frozen target set) from
// closed-loop modes that re-evaluate desired targets each tick.
type LoopType string

const (
	LoopTypeOpen   LoopType = "open"
	LoopTypeClosed LoopType = "closed"
)

// ScopeType identifies how a curtailment request expressed its target set.
type ScopeType string

const (
	ScopeTypeWholeOrg   ScopeType = "whole_org"
	ScopeTypeSite       ScopeType = "site"
	ScopeTypeDeviceList ScopeType = "device_list"
	ScopeTypeMixed      ScopeType = "mixed"
)

// SourceActorType identifies who triggered an event, for audit attribution.
type SourceActorType string

const (
	SourceActorUser       SourceActorType = "user"
	SourceActorAPIKey     SourceActorType = "api_key"
	SourceActorWebhook    SourceActorType = "webhook"
	SourceActorScheduler  SourceActorType = "scheduler"
	SourceActorAutomation SourceActorType = "automation"
)

// Mode is the curtailment dispatch mode. FIXED_KW (select until a kW target)
// and FULL_FLEET (curtail every eligible candidate in scope); reserved values
// are rejected by the service validator.
type Mode string

const (
	ModeFixedKw   Mode = "FIXED_KW"
	ModeFullFleet Mode = "FULL_FLEET"
)

// Strategy is the candidate-ranking strategy. Currently
// LEAST_EFFICIENT_FIRST only; reserved values are rejected by the validator.
type Strategy string

const (
	StrategyLeastEfficientFirst Strategy = "LEAST_EFFICIENT_FIRST"
)

// Level is the curtailment depth. The Fleet event layer dispatches FULL
// only; EFFICIENCY is plumbed at the SDK/plugin layer.
type Level string

const (
	LevelFull Level = "FULL"
)

// Priority controls curtailment urgency. HIGH is proto-reserved but rejected
// by the validator.
type Priority string

const (
	PriorityNormal    Priority = "NORMAL"
	PriorityEmergency Priority = "EMERGENCY"
	PriorityHigh      Priority = "HIGH"
)

// Event represents a `curtailment_event` row; JSON columns are raw bytes.
type Event struct {
	ID                           int64
	EventUUID                    uuid.UUID
	OrgID                        int64
	State                        EventState
	Mode                         Mode
	Strategy                     Strategy
	Level                        Level
	Priority                     Priority
	LoopType                     LoopType
	ScopeType                    ScopeType
	ScopeJSON                    []byte
	AuthorizationEnvelopeJSON    []byte
	ModeParamsJSON               []byte
	CurtailBatchSize             *int32
	CurtailBatchIntervalSec      int32
	LastCurtailPendingDispatchAt *time.Time
	RestoreBatchSize             int32
	RestoreBatchIntervalSec      int32
	EffectiveBatchSize           *int32
	MinCurtailedDurationSec      int32
	MaxDurationSeconds           *int32
	AllowUnbounded               bool
	IncludeMaintenance           bool
	ForceIncludeMaintenance      bool
	ForceIncludeAllPairedMiners  bool
	FacilityFanDeviceIDs         []int64
	FacilityFanSiteIDs           []int64
	FanOffDelaySec               int32
	FanRestoreDelaySec           int32
	FanOffSentAt                 *time.Time
	FanOnSentAt                  *time.Time
	FanAirflowReopenedAt         *time.Time
	FanLastError                 *string
	DecisionSnapshotJSON         []byte
	SourceActorType              SourceActorType
	SourceActorID                *string
	ExternalSource               *string
	ExternalReference            *string
	IdempotencyKey               *string
	SupersedesEventID            *int64
	Reason                       string
	ScheduledStartAt             *time.Time
	ScheduleRevision             uuid.UUID
	StartedAt                    *time.Time
	EndedAt                      *time.Time
	CreatedByUserID              int64
	CreatedAt                    time.Time
	UpdatedAt                    time.Time
	TargetRollup                 *TargetRollup
	TargetSiteCoverage           *TargetSiteCoverage
}

// TargetRollup summarizes all target rows for an event. Counts stay int64 at
// the domain boundary because SQL COUNT returns int64; handlers clamp to the
// proto int32 fields when rendering.
type TargetRollup struct {
	Pending            int64
	Dispatched         int64
	Confirmed          int64
	Drifted            int64
	Resolved           int64
	Released           int64
	RestoreFailed      int64
	Unavailable        int64
	Total              int64
	UnavailableReasons []TargetUnavailableReasonCount
	// FailureCount includes targets that failed to curtail and were restored later.
	FailureCount   int64
	FailureReasons []TargetFailureReason
}

// ContainerCurtailReadiness tells if Fleet can curtail a container now.
type ContainerCurtailReadiness struct {
	Name    string
	Refusal string // Empty if Fleet can curtail the container.
}

// TargetFailureReason groups the targets that failed in one phase for one reason.
type TargetFailureReason struct {
	Phase       TargetPhase
	Reason      string
	Count       int64
	DeviceNames []string // some of these devices, for display
}

// TargetUnavailableReasonCount summarizes unavailable target reasons.
type TargetUnavailableReasonCount struct {
	Reason string
	Count  int64
}

// TargetSiteCoverage summarizes how persisted target rows map back to current
// device site assignments. Incomplete coverage means at least one target no
// longer resolves to a live device with a site.
type TargetSiteCoverage struct {
	SiteIDs           []int64
	Complete          bool
	TargetCount       int64
	MappedTargetCount int64
}

func (c TargetSiteCoverage) UnknownTargetCount() int64 {
	unknown := c.TargetCount - c.MappedTargetCount
	if unknown < 0 {
		return 0
	}
	return unknown
}

// InsertEventParams is the caller-supplied fields; id / created_at /
// updated_at come from the DB. EffectiveBatchSize is stamped at Start from
// the explicit restore wave size or the bounded selected-target count.
type InsertEventParams struct {
	EventUUID                   uuid.UUID
	OrgID                       int64
	State                       EventState
	Mode                        Mode
	Strategy                    Strategy
	Level                       Level
	Priority                    Priority
	LoopType                    LoopType
	ScopeType                   ScopeType
	ScopeJSON                   []byte
	AuthorizationEnvelopeJSON   []byte
	ExpectedDeviceSites         map[string]*int64
	ModeParamsJSON              []byte
	CurtailBatchSize            *int32
	CurtailBatchIntervalSec     int32
	RestoreBatchSize            int32
	RestoreBatchIntervalSec     int32
	MinCurtailedDurationSec     int32
	MaxDurationSeconds          *int32
	AllowUnbounded              bool
	IncludeMaintenance          bool
	ForceIncludeMaintenance     bool
	ForceIncludeAllPairedMiners bool
	FacilityFanDeviceIDs        []int64
	// ExpectedFacilityFanSites is an optional authorization snapshot keyed by
	// device ID. The SQL store compares it against row-locked live devices
	// before persisting FacilityFanSiteIDs, closing handler-to-insert races.
	ExpectedFacilityFanSites map[int64]int64
	FanOffDelaySec           int32
	FanRestoreDelaySec       int32
	// Execution-fence fields are consumed by the store and are not persisted on
	// the event.
	ResponseProfileID          int64
	ResponseProfileRevision    uuid.UUID
	AutomationRuleID           int64
	AutomationMQTTSourceID     int64
	AutomationScheduleRevision uuid.UUID
	// AutomationWindowEndAt is a scheduled event's window end; the store
	// rejects the insert once it passes and caps the event at it.
	AutomationWindowEndAt time.Time
	DecisionSnapshotJSON  []byte
	SourceActorType       SourceActorType
	SourceActorID         *string
	ExternalSource        *string
	ExternalReference     *string
	IdempotencyKey        *string
	Reason                string
	ScheduledStartAt      *time.Time
	StartedAt             *time.Time
	// EndedAt is set only when an event is inserted already terminal — a
	// vacuously-COMPLETED FULL_FLEET start with no eligible targets — so the
	// completion time is recorded; the reconciler/restorer set it otherwise.
	EndedAt            *time.Time
	CreatedByUserID    int64
	EffectiveBatchSize int32
}

const AuthorizationEnvelopeSchemaVersion int32 = 1

// AuthorizationEnvelope is the immutable resource-coverage snapshot captured
// when a profile or event is persisted. It is deliberately separate from the
// executable selector so authorization coverage can never widen targeting.
type AuthorizationEnvelope struct {
	SchemaVersion             int32   `json:"schema_version"`
	SelectedResourceSiteIDs   []int64 `json:"selected_resource_site_ids"`
	CurrentMemberSiteIDs      []int64 `json:"current_member_site_ids"`
	MinerScopeUnbounded       bool    `json:"miner_scope_unbounded"`
	FacilityFanSiteIDs        []int64 `json:"facility_fan_site_ids"`
	FacilityFanScopeUnbounded bool    `json:"facility_fan_scope_unbounded"`
}

// InsertEventResult is what InsertEventWithTargets returns to the caller.
type InsertEventResult struct {
	ID        int64
	EventUUID uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Target mirrors a `curtailment_target` row at the domain boundary.
type Target struct {
	CurtailmentEventID    int64
	DeviceIdentifier      string
	TargetType            string
	State                 TargetState
	DesiredState          string
	BaselinePowerW        *float64
	AddedAt               time.Time
	ReleasedAt            *time.Time
	LastDispatchedAt      *time.Time
	LastBatchUUID         *string
	ObservedPowerW        *float64
	ObservedAt            *time.Time
	ConfirmedAt           *time.Time
	RetryCount            int32
	LastError             *string
	SelectorRationaleJSON []byte
	// CurtailPossiblySent reports a Curtail attempt whose send is ambiguous.
	// Retry history alone does not imply a send.
	CurtailPossiblySent bool
	CurtailPhase        TargetPhaseSummary
	RestorePhase        *TargetPhaseSummary
	// CommandError is the stored error of the command that this target waits for.
	// The reconciler reads it on each tick; it is not a column of the target.
	CommandError string
}

// TargetPhase identifies the durable per-phase target summary that backs
// historical activity expansion.
type TargetPhase string

const (
	TargetPhaseCurtail TargetPhase = "curtail"
	TargetPhaseRestore TargetPhase = "restore"
)

// TargetPhaseSummary preserves the outcome of a curtail or restore phase even
// when the rolling target state/cursor columns are reset for the next phase.
type TargetPhaseSummary struct {
	Phase        TargetPhase
	State        TargetState
	StartedAt    *time.Time
	DispatchedAt *time.Time
	BatchUUID    *string
	CompletedAt  *time.Time
	RetryCount   int32
	FailureCount int32
	LastError    *string
}

// InsertTargetParams captures the fields a caller supplies when inserting a
// per-event target row. Many fields default to NULL/zero at the DB level and
// are populated by later reconciler/restorer ticks.
type InsertTargetParams struct {
	CurtailmentEventID    int64
	DeviceIdentifier      string
	TargetType            string
	State                 TargetState
	DesiredState          string
	BaselinePowerW        *float64
	LastError             *string
	SelectorRationaleJSON []byte
}

// Heartbeat mirrors the singleton liveness row.
type Heartbeat struct {
	ID                 int16
	LastTickAt         time.Time
	LastTickUUID       uuid.UUID
	LastTickDurationMS *int32
	ActiveEventCount   int32
}

// Candidate is per-device state assembled by the curtailment store from
// a cross-table join (device + telemetry + pairing + status). nil-pointer
// fields mean "no row joined" and map to the natural skip reason (e.g.,
// absent telemetry → stale).
type Candidate struct {
	DeviceDatabaseID int64
	DeviceIdentifier string
	DriverName       *string
	Model            string
	// IsContainer reports a container controller, such as a CT1, by its stored
	// device class.
	IsContainer bool
	// ContainerStopped reports that a container was stopped in the sample at
	// LatestMetricsAt. Isolated boards can still mine. This ranks above power.
	// Pumps and fans run on after a stop, so when few boards were mining, power
	// cannot show a stop or a start.
	ContainerStopped bool

	// DeviceStatus is the current device_status_enum value as a string
	// (e.g., "ACTIVE", "OFFLINE", "MAINTENANCE", "UPDATING",
	// "REBOOT_REQUIRED"). The empty string means no device_status row.
	DeviceStatus string

	// PairingStatus is the current pairing_status_enum value as a string
	// (e.g., "PAIRED", "UNPAIRED", "PENDING", "FAILED",
	// "AUTHENTICATION_NEEDED"). The store substitutes "UNPAIRED" when no
	// pairing row exists, matching the existing miner-state convention.
	PairingStatus string

	// LatestMetricsAt is the timestamp of the most recent telemetry sample
	// within the staleness window (15 min). nil means no recent sample.
	LatestMetricsAt  *time.Time
	LatestPowerW     *float64
	LatestHashRateHS *float64

	// AvgEfficiencyJH is the latest device_metrics_hourly avg_efficiency
	// value. nil means the continuous aggregate has no row for this
	// device — the selector ranks unknown-efficiency miners last.
	AvgEfficiencyJH *float64
}

// ConfirmationTarget is one eligible `dispatched` work row returned by the
// reconciler-only ListEligibleConfirmationTargets read that backs the
// confirmation fast path. It carries everything the pulse needs to confirm a
// target from a fresh telemetry sample without re-listing per-event targets:
//
//   - EventState + DesiredState identify the phase. Curtail work is a
//     pending/active event with DesiredState 'curtailed'; restore work is a
//     restoring event with DesiredState 'active'.
//   - BatchUUID is the applicable phase batch UUID (curtail_batch_uuid or
//     restore_batch_uuid); it is the ABA token the guarded promoting write
//     passes as ExpectedDispatchBatchUUID.
//   - BaselinePowerW feeds the existing isCurtailed / isRestored predicates
//     (the live power/hash sample arrives from the telemetry sampler, not this
//     read). nil when selection captured no baseline.
//   - PairingStatus + ForceIncludeAllPairedMiners reproduce the all-paired
//     policy pairing gate the full tick applies in confirmOneDispatched.
type ConfirmationTarget struct {
	EventID                     int64
	EventUUID                   uuid.UUID
	OrgID                       int64
	EventState                  EventState
	DeviceDatabaseID            int64
	DeviceIdentifier            string
	DesiredState                string
	BaselinePowerW              *float64
	BatchUUID                   string
	PairingStatus               string
	ForceIncludeAllPairedMiners bool
}

// AutomationExecution is one leased desired-state assertion for a rule.
// Generation fences completion when a newer signal replaces in-flight work.
// ScheduleRevision is the schedule revision a window boundary was produced
// from; it is nil for MQTT work.
type AutomationExecution struct {
	LeaseExpiresAt                          time.Time
	RuleID, OrgID, MQTTSourceID, Generation int64
	Direction                               string
	Target                                  AutomationSignal
	TargetAt, ReceivedAt, PriorEdgeAt       time.Time
	ReceivedBroker                          string
	ScheduleRevision                        uuid.UUID
}
