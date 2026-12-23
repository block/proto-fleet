package command

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/session"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const (
	evidenceNodeUpgradeReason       = "Upgrade this container's Fleet Node to read recovery snapshots."
	evidencePluginUpgradeReason     = "Update the Proto plugin that reaches this container to read recovery snapshots."
	evidenceControllerUpgradeReason = "This container's controller software does not support recovery snapshots. Update the controller software."
	evidenceUnavailableReason       = "The controller did not return its recovery snapshots. Make sure that the container is online, then try again."
	evidenceBusyReason              = "Fleet could not read the container in time. Another operation, such as a firmware update, can keep it busy. Try again later."
	evidenceCredentialReason        = "The controller rejected the credential that Fleet saved. Authenticate the container again, then try again."
	evidenceDeniedReason            = "You need controller log access at the site where this hashboard was installed to read its recovery snapshots."
	evidenceNotFoundReason          = "The controller has no recovery snapshot of this hashboard with this ID."
	evidenceTooLargeReason          = "This recovery snapshot is larger than Fleet can return. Read it on the controller."
	evidenceInvalidReason           = "The controller returned a recovery snapshot that does not match the request."
	evidenceUnmatchedReason         = "Fleet does not know at which site the controller captured this snapshot, so it cannot check access to it."
	evidenceAddressReason           = "Fleet does not have one MAC address for this hashboard, so it cannot select its recovery snapshots."
)

// BoardRecoveryEvidence is one snapshot and the board's installation when the
// controller captured it.
type BoardRecoveryEvidence struct {
	InstallationID int64
	Summary        sdk.RecoveryEvidenceSummary
}

type BoardRecoveryEvidenceList struct {
	// Newest first. Snapshots from a site the caller cannot read are left out.
	Snapshots    []BoardRecoveryEvidence
	LimitReached bool
	// Snapshots left out because Fleet cannot tell at which site they were
	// captured: no installation covers them, or the container changed sites then.
	Unmatched int
}

// ListBoardRecoveryEvidence lists the snapshots that one container's controller
// retained for one board, on the same path as the controller's logs. authorize
// checks the site recorded for each installation, not the container's current
// site, because a snapshot belongs to the site where it was captured.
func (s *Service) ListBoardRecoveryEvidence(ctx context.Context, identifier string, hashboardID int64, authorize ControllerRecordsAuthorization) (BoardRecoveryEvidenceList, error) {
	var out BoardRecoveryEvidenceList
	installations, evidence, err := s.readRecoveryEvidence(ctx, identifier, hashboardID, sdk.ControllerRecordsKindEvidenceList, "", authorize)
	if err != nil {
		return out, err
	}
	out.LimitReached = evidence.LimitReached
	for _, summary := range evidence.Snapshots {
		installation, ok := installationAt(installations, summary.CapturedAt)
		if !ok {
			out.Unmatched++
			continue
		}
		if installation.readable {
			out.Snapshots = append(out.Snapshots, BoardRecoveryEvidence{InstallationID: installation.ID, Summary: summary})
		}
	}
	return out, nil
}

// GetBoardRecoveryEvidence reads one snapshot of one board. The document is the
// controller's JSON, byte for byte.
func (s *Service) GetBoardRecoveryEvidence(ctx context.Context, identifier string, hashboardID int64, evidenceID string, authorize ControllerRecordsAuthorization) (BoardRecoveryEvidence, []byte, error) {
	installations, evidence, err := s.readRecoveryEvidence(ctx, identifier, hashboardID, sdk.ControllerRecordsKindEvidence, evidenceID, authorize)
	if err != nil {
		return BoardRecoveryEvidence{}, nil, err
	}
	summary := evidence.Snapshot.Summary
	installation, ok := installationAt(installations, summary.CapturedAt)
	if !ok {
		return BoardRecoveryEvidence{}, nil, fleeterror.NewFailedPreconditionError(evidenceUnmatchedReason)
	}
	if !installation.readable {
		return BoardRecoveryEvidence{}, nil, fleeterror.NewForbiddenError(evidenceDeniedReason)
	}
	return BoardRecoveryEvidence{InstallationID: installation.ID, Summary: summary}, evidence.Snapshot.Document, nil
}

func (s *Service) readRecoveryEvidence(ctx context.Context, identifier string, hashboardID int64, kind, evidenceID string, authorize ControllerRecordsAuthorization) ([]evidenceInstallation, *sdk.RecoveryEvidenceResult, error) {
	if hashboardID <= 0 {
		return nil, nil, fleeterror.NewInvalidArgumentError("hashboard ID must be positive")
	}
	if authorize == nil {
		return nil, nil, fleeterror.NewForbiddenError("hashboard authorization required")
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, nil, err
	}
	var installations []evidenceInstallation
	result, err := s.readControllerRecords(ctx, identifier, controllerRecordsRead{
		prepare: func(ctx context.Context, q sqlc.Querier, target sqlc.GetContainerMiningTargetRow) (sdk.ControllerRecordsRequest, error) {
			rows, err := q.ListContainerHashboardInstallations(ctx, sqlc.ListContainerHashboardInstallationsParams{OrgID: info.OrganizationID, HashboardID: hashboardID, DeviceID: target.ID})
			if err != nil {
				return sdk.ControllerRecordsRequest{}, err
			}
			if len(rows) == 0 {
				return sdk.ControllerRecordsRequest{}, fleeterror.NewNotFoundError("hashboard not found in this container")
			}
			if installations, err = authorizeInstallations(ctx, rows, authorize); err != nil {
				return sdk.ControllerRecordsRequest{}, err
			}
			// The controller selects snapshots by MAC address. As for board
			// identify, a board must have exactly one to be addressable.
			if len(rows[0].MacAddresses) != 1 {
				return sdk.ControllerRecordsRequest{}, fleeterror.NewFailedPreconditionError(evidenceAddressReason)
			}
			req := sdk.ControllerRecordsRequest{Kind: kind, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: rows[0].MacAddresses[0], EvidenceID: evidenceID}}
			if err := req.Validate(); err != nil {
				return sdk.ControllerRecordsRequest{}, fleeterror.NewInvalidArgumentError(err.Error())
			}
			return req, nil
		},
		failed: func(err error) error {
			if errors.Is(ctx.Err(), context.Canceled) {
				return fleeterror.NewCanceledError()
			}
			return recoveryEvidenceReadError(ctx, identifier, err)
		},
	})
	if errors.Is(err, context.DeadlineExceeded) {
		// failed maps a read that ran out of time. This time ran out earlier,
		// while another operation held the container's binding.
		slog.WarnContext(ctx, "recovery evidence read did not start", "device_identifier", identifier, "error", err)
		return nil, nil, fleeterror.NewUnavailableErrorf(evidenceBusyReason)
	}
	if err != nil {
		return nil, nil, err
	}
	if err := recoveryEvidenceOutcomeError(ctx, identifier, *result.Evidence); err != nil {
		return nil, nil, err
	}
	return installations, result.Evidence, nil
}

// evidenceInstallation is one installation of a board and the caller's access
// at the site recorded for it.
type evidenceInstallation struct {
	sqlc.ListContainerHashboardInstallationsRow
	readable bool
}

// authorizeInstallations checks each recorded site before any controller I/O,
// and refuses a caller with access to none of them. A denial does not name the
// site: Fleet found it in the board's history, and the caller cannot see it.
func authorizeInstallations(ctx context.Context, rows []sqlc.ListContainerHashboardInstallationsRow, authorize ControllerRecordsAuthorization) ([]evidenceInstallation, error) {
	installations := make([]evidenceInstallation, 0, len(rows))
	readable := false
	for _, row := range rows {
		err := authorize(ctx, recordedSite(row.SiteID))
		if err != nil && !fleeterror.IsForbiddenError(err) {
			return nil, err
		}
		readable = readable || err == nil
		installations = append(installations, evidenceInstallation{ListContainerHashboardInstallationsRow: row, readable: err == nil})
	}
	if !readable {
		return nil, fleeterror.NewForbiddenError(evidenceDeniedReason)
	}
	return installations, nil
}

// installationAt returns the board's installation in this container at a time.
// One board's installations do not overlap. Its first installation also covers
// earlier times, as in the board's metric history.
//
// It returns none for a time when the container's site is uncertain. A site
// change ends an installation only at the next poll, so until then the recorded
// site can be the old one.
func installationAt(installations []evidenceInstallation, at time.Time) (evidenceInstallation, bool) {
	for _, i := range installations {
		started := i.FirstInstallation || !at.Before(i.InstalledAt)
		ended := i.RemovedAt.Valid && !at.Before(i.RemovedAt.Time)
		siteKnown := i.AtCurrentSite || !at.After(i.SiteSeenAt)
		if started && !ended && siteKnown {
			return i, true
		}
	}
	return evidenceInstallation{}, false
}

// recoveryEvidenceReadError maps a failure on the way to the controller. Each
// part that is too old reports Unimplemented and names what to update. A
// rejected controller credential is not the caller's own sign-in, so it must
// not report Unauthenticated.
func recoveryEvidenceReadError(ctx context.Context, identifier string, err error) error {
	switch {
	case errors.Is(err, control.ErrCommandProtocolUpgradeRequired):
		return fleeterror.NewUnimplementedError(evidenceNodeUpgradeReason)
	case fleeterror.IsUnimplementedError(err):
		return fleeterror.NewUnimplementedError(evidencePluginUpgradeReason)
	case fleeterror.IsAuthenticationError(err):
		return fleeterror.NewFailedPreconditionError(evidenceCredentialReason)
	case fleeterror.IsResourceExhaustedError(err):
		// The Fleet Node is busy. Its message says to try again.
		return err
	}
	slog.WarnContext(ctx, "recovery evidence read failed", "device_identifier", identifier, "error", err)
	return fleeterror.NewUnavailableErrorf(evidenceUnavailableReason)
}

// recoveryEvidenceOutcomeError maps an answer that carries no snapshots. It logs
// only the outcome and the status name, never the controller's text.
func recoveryEvidenceOutcomeError(ctx context.Context, identifier string, evidence sdk.RecoveryEvidenceResult) error {
	switch evidence.Outcome {
	case sdk.RecoveryEvidenceRead:
		return nil
	case sdk.RecoveryEvidenceNotFound:
		return fleeterror.NewNotFoundError(evidenceNotFoundReason)
	case sdk.RecoveryEvidenceUnsupported:
		return fleeterror.NewUnimplementedError(evidenceControllerUpgradeReason)
	case sdk.RecoveryEvidenceTooLarge:
		return fleeterror.NewFailedPreconditionError(evidenceTooLargeReason)
	case sdk.RecoveryEvidenceInvalid:
		return fleeterror.NewInternalError(evidenceInvalidReason)
	case sdk.RecoveryEvidenceUnavailable:
	}
	slog.WarnContext(ctx, "recovery evidence read failed", "device_identifier", identifier, "outcome", evidence.Outcome, "code", evidence.Code)
	return fleeterror.NewUnavailableErrorf(evidenceUnavailableReason)
}
