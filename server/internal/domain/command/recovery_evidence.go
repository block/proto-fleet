package command

import (
	"context"
	"database/sql"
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
	evidenceUnknownSiteReason       = "Fleet does not know at which site the controller captured this snapshot. You need controller log access at every site to read it."
	evidenceAddressReason           = "Fleet does not have one MAC address for this hashboard, so it cannot select its recovery snapshots."
)

// RecoveryEvidenceAuthorization checks the caller's access to controller logs.
// AtEverySite also covers sites where Fleet never saw the container, because a
// snapshot from an unknown site can be from any of them.
type RecoveryEvidenceAuthorization struct {
	AtSite      ControllerRecordsAuthorization
	AtEverySite func(context.Context) error
}

// BoardRecoveryEvidence is one snapshot and the board's installation when the
// controller captured it.
type BoardRecoveryEvidence struct {
	// 0 when Fleet has no record of the board in the container at that time.
	InstallationID int64
	Summary        sdk.RecoveryEvidenceSummary
}

type BoardRecoveryEvidenceList struct {
	// Newest first. Snapshots from a site the caller cannot read are left out.
	Snapshots    []BoardRecoveryEvidence
	LimitReached bool
	// Snapshots left out because Fleet does not know their site, and the caller
	// cannot read controller logs at every site.
	UnknownSite int
}

// ListBoardRecoveryEvidence lists the snapshots that one container's controller
// retained for one board, on the same path as the controller's logs. authorize
// checks each site where the container was, not only its current one, because a
// snapshot belongs to the site where it was captured.
func (s *Service) ListBoardRecoveryEvidence(ctx context.Context, identifier string, hashboardID int64, authorize RecoveryEvidenceAuthorization) (BoardRecoveryEvidenceList, error) {
	var out BoardRecoveryEvidenceList
	access, evidence, err := s.readRecoveryEvidence(ctx, identifier, hashboardID, sdk.ControllerRecordsKindEvidenceList, "", authorize)
	if err != nil {
		return out, err
	}
	out.LimitReached = evidence.LimitReached
	for _, summary := range evidence.Snapshots {
		place := access.placeAt(summary.CapturedAt)
		if place.readable {
			out.Snapshots = append(out.Snapshots, BoardRecoveryEvidence{InstallationID: place.installationID, Summary: summary})
		} else if !place.siteKnown {
			out.UnknownSite++
		}
	}
	return out, nil
}

// GetBoardRecoveryEvidence reads one snapshot of one board. The document is the
// controller's JSON, byte for byte.
func (s *Service) GetBoardRecoveryEvidence(ctx context.Context, identifier string, hashboardID int64, evidenceID string, authorize RecoveryEvidenceAuthorization) (BoardRecoveryEvidence, []byte, error) {
	access, evidence, err := s.readRecoveryEvidence(ctx, identifier, hashboardID, sdk.ControllerRecordsKindEvidence, evidenceID, authorize)
	if err != nil {
		return BoardRecoveryEvidence{}, nil, err
	}
	summary := evidence.Snapshot.Summary
	place := access.placeAt(summary.CapturedAt)
	if !place.readable {
		reason := evidenceDeniedReason
		if !place.siteKnown {
			reason = evidenceUnknownSiteReason
		}
		return BoardRecoveryEvidence{}, nil, fleeterror.NewForbiddenError(reason)
	}
	return BoardRecoveryEvidence{InstallationID: place.installationID, Summary: summary}, evidence.Snapshot.Document, nil
}

func (s *Service) readRecoveryEvidence(ctx context.Context, identifier string, hashboardID int64, kind, evidenceID string, authorize RecoveryEvidenceAuthorization) (evidenceAccess, *sdk.RecoveryEvidenceResult, error) {
	var access evidenceAccess
	if hashboardID <= 0 {
		return access, nil, fleeterror.NewInvalidArgumentError("hashboard ID must be positive")
	}
	if authorize.AtSite == nil || authorize.AtEverySite == nil {
		return access, nil, fleeterror.NewForbiddenError("hashboard authorization required")
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		return access, nil, err
	}
	result, err := s.readControllerRecords(ctx, identifier, controllerRecordsRead{
		prepare: func(ctx context.Context, q sqlc.Querier, target sqlc.GetContainerMiningTargetRow) (sdk.ControllerRecordsRequest, error) {
			rows, err := q.ListContainerHashboardInstallations(ctx, sqlc.ListContainerHashboardInstallationsParams{OrgID: info.OrganizationID, HashboardID: hashboardID, DeviceID: target.ID})
			if err != nil {
				return sdk.ControllerRecordsRequest{}, err
			}
			if len(rows) == 0 {
				return sdk.ControllerRecordsRequest{}, fleeterror.NewNotFoundError("hashboard not found in this container")
			}
			periods, err := q.ListContainerSitePeriods(ctx, target.ID)
			if err != nil {
				return sdk.ControllerRecordsRequest{}, err
			}
			if access, err = authorizeEvidence(ctx, rows, periods, authorize); err != nil {
				return sdk.ControllerRecordsRequest{}, err
			}
			if access.changes, err = q.ListContainerSiteChanges(ctx, target.ID); err != nil {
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
		return access, nil, fleeterror.NewUnavailableErrorf(evidenceBusyReason)
	}
	if err != nil {
		return access, nil, err
	}
	if err := recoveryEvidenceOutcomeError(ctx, identifier, *result.Evidence); err != nil {
		return access, nil, err
	}
	return access, result.Evidence, nil
}

// evidenceAccess is what the caller can read. It is decided before any
// controller I/O.
type evidenceAccess struct {
	installations []sqlc.ListContainerHashboardInstallationsRow
	periods       []sqlc.ListContainerSitePeriodsRow
	changes       []sqlc.ListContainerSiteChangesRow
	// Access to controller logs at each site of the above. A container without a
	// site can be at any of them, so no site needs access everywhere.
	readable   map[sql.NullInt64]bool
	everywhere bool // At every site, also those without a record.
}

// authorizeEvidence refuses a caller with access to none of the board's recorded
// sites. A denial does not name the site: Fleet found it in the board's history,
// and the caller cannot see it.
func authorizeEvidence(ctx context.Context, installations []sqlc.ListContainerHashboardInstallationsRow, periods []sqlc.ListContainerSitePeriodsRow, authorize RecoveryEvidenceAuthorization) (evidenceAccess, error) {
	everywhere, err := granted(authorize.AtEverySite(ctx))
	if err != nil {
		return evidenceAccess{}, err
	}
	access := evidenceAccess{installations: installations, periods: periods, readable: map[sql.NullInt64]bool{{}: everywhere}, everywhere: everywhere}
	sites := make([]sql.NullInt64, 0, len(periods)+len(installations))
	for _, period := range periods {
		sites = append(sites, period.SiteID)
	}
	for _, installation := range installations {
		sites = append(sites, installation.SiteID)
	}
	for _, site := range sites {
		if !site.Valid {
			continue
		}
		if access.readable[site], err = granted(authorize.AtSite(ctx, recordedSite(site))); err != nil {
			return evidenceAccess{}, err
		}
	}
	for _, installation := range installations {
		if access.readable[installation.SiteID] {
			return access, nil
		}
	}
	return evidenceAccess{}, fleeterror.NewForbiddenError(evidenceDeniedReason)
}

// granted separates a denial from a permission check that failed.
func granted(err error) (bool, error) {
	if fleeterror.IsForbiddenError(err) {
		return false, nil
	}
	return err == nil, err
}

// evidencePlace is where the controller captured a snapshot, as far as Fleet knows.
type evidencePlace struct {
	installationID int64 // 0 when Fleet has no record of the board there.
	siteKnown      bool
	readable       bool
}

// placeAt returns where the container was at a time. Fleet knows its site only
// while polls saw it there. It does not know the site before its first poll,
// between the last poll before a site change and the first one after it, or while
// the container has no site. A snapshot from then can be from any site, so it
// needs access at every site.
func (a evidenceAccess) placeAt(at time.Time) evidencePlace {
	// The periods alone do not show a change that the container undid before a poll.
	for _, change := range a.changes {
		if at.After(change.SiteKnownUntil) && (!change.SiteKnownFrom.Valid || at.Before(change.SiteKnownFrom.Time)) {
			return evidencePlace{readable: a.everywhere}
		}
	}
	place, seen := evidencePlace{siteKnown: true, readable: true}, false
	for _, period := range a.periods {
		if !at.Before(period.SeenFrom) && (period.AtCurrentSite || !at.After(period.SeenUntil)) {
			seen = true
			place.siteKnown = place.siteKnown && period.SiteID.Valid
			place.readable = place.readable && a.readable[period.SiteID]
		}
	}
	if !seen {
		return evidencePlace{readable: a.everywhere}
	}
	for _, i := range a.installations {
		if !at.Before(i.InstalledAt) && (!i.RemovedAt.Valid || at.Before(i.RemovedAt.Time)) {
			place.installationID = i.ID
		}
	}
	return place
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
