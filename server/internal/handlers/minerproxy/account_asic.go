package minerproxy

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	containerpb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

// GetAccountBoardASICReadings exposes only one authorized board snapshot.
// The caller cannot supply a controller address, proxy path, or board MAC.
func (h *Handler) GetAccountBoardASICReadings(ctx context.Context, actorID, orgID, boardID, installationID int64) (*hostedpb.GetAccountBoardASICReadingsResponse, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, err
	}
	if info.AuthMethod == session.AuthMethodAPIKey || info.UserID != actorID || info.OrganizationID != orgID {
		return nil, fleeterror.NewForbiddenError("account ASIC readings require a session")
	}
	if boardID <= 0 || installationID <= 0 {
		return nil, fleeterror.NewInvalidArgumentError("board and installation required")
	}
	ctx, cancel := context.WithTimeout(ctx, proxyClientTimeout)
	defer cancel()
	board, err := db.WithTransaction(ctx, h.conn, func(q sqlc.Querier) (sqlc.ListBoardIdentifyTargetsRow, error) {
		return accountASICBoard(ctx, q, actorID, orgID, boardID, installationID)
	})
	if err != nil {
		return nil, err
	}
	target, err := h.resolveTarget(ctx, board.DeviceIdentifier, orgID)
	if err != nil {
		return nil, err
	}
	// Check both account authority and the exact board again under the binding
	// gate, immediately before a physical request can leave Fleet.
	target.dispatch = func(ctx context.Context, _ bool, call func(context.Context) error) error {
		return h.writeService.WithBindingObservation(ctx, target.binding.ID, func(q sqlc.Querier) error {
			if err := h.revalidateTarget(ctx, q, target.binding); err != nil {
				return err
			}
			// Account locks protect admission only. Retain the binding locks, but
			// release organization and membership locks before controller I/O.
			fresh, err := db.WithTransaction(ctx, h.conn, func(admission sqlc.Querier) (sqlc.ListBoardIdentifyTargetsRow, error) {
				return accountASICBoard(ctx, admission, actorID, orgID, boardID, installationID)
			})
			if err != nil {
				return err
			}
			if fresh.DeviceID != target.binding.ID || fresh.MacAddresses[0] != board.MacAddresses[0] {
				return fleeterror.NewNotFoundError("board unavailable in selected account")
			}
			return nil
		}, call)
	}
	release, err := h.acquireProxySlot()
	if err != nil {
		return nil, err
	}
	defer release()
	path := "/api/v2/hashboards/" + url.PathEscape(board.MacAddresses[0]) + "/asics"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.baseURL+path, nil)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("create ASIC snapshot request: %w", err)
	}
	var result *hostedpb.GetAccountBoardASICReadingsResponse
	err = h.writeService.WithHostObservation(ctx, orgID, target.binding.ID, target.binding.WriteEpoch, func(ctx context.Context) error {
		return h.writeService.WithBindingTransaction(ctx, func(ctx context.Context, _ sqlc.Querier) (resultErr error) {
			response, err := h.forwardAuthenticated(ctx, request, target, path, nil)
			if err != nil {
				return err
			}
			defer func() {
				if err := response.Body.Close(); err != nil && resultErr == nil {
					resultErr = fleeterror.NewUnavailableErrorf("controller ASIC response could not be closed")
				}
			}()
			if response.StatusCode != http.StatusOK {
				slog.WarnContext(ctx, "controller ASIC snapshot failed", "status", response.StatusCode, "device_id", board.DeviceID)
				return fleeterror.NewUnavailableErrorf("controller ASIC readings unavailable")
			}
			// Snapshot debug fields are not returned to Fleet. Bound their input too.
			const maxSnapshotBytes = 4 << 20
			body, err := io.ReadAll(io.LimitReader(response.Body, maxSnapshotBytes+1))
			if err != nil || len(body) > maxSnapshotBytes {
				return fleeterror.NewUnavailableErrorf("controller ASIC response incomplete or too large")
			}
			result, err = decodeAccountASICSnapshot(boardID, body)
			return err
		})
	})
	return result, err
}

func accountASICBoard(ctx context.Context, q sqlc.Querier, actorID, orgID, boardID, installationID int64) (sqlc.ListBoardIdentifyTargetsRow, error) {
	rows, err := q.ListBoardIdentifyTargets(ctx, sqlc.ListBoardIdentifyTargetsParams{
		OrgID: orgID, HashboardIds: []int64{boardID}, ModuleIds: []int64{},
	})
	if err != nil {
		return sqlc.ListBoardIdentifyTargetsRow{}, err
	}
	unavailable := func() (sqlc.ListBoardIdentifyTargetsRow, error) {
		return sqlc.ListBoardIdentifyTargetsRow{}, fleeterror.NewNotFoundError("board unavailable in selected account")
	}
	if len(rows) != 1 {
		return unavailable()
	}
	row := rows[0]
	var site *int64
	if row.SiteID.Valid {
		site = &row.SiteID.Int64
	}
	if err := hostedaccounts.AuthorizeBoardASICRead(ctx, q, actorID, orgID, boardID, site); err != nil {
		return sqlc.ListBoardIdentifyTargetsRow{}, err
	}
	if row.InstallationID != installationID || !row.IdentityConfirmed || !row.SlotMatches ||
		row.Occupancy.String != "occupied" || row.UnavailableReason.String != "" || len(row.MacAddresses) != 1 {
		return unavailable()
	}
	address := sdk.BoardIdentifyTarget{Tank: row.TankPosition, Module: row.ModulePosition, Slot: row.Slot,
		ModuleReportedID: strings.TrimSpace(row.ReportedID), MACAddress: row.MacAddresses[0]}
	if address.Validate() != nil {
		return unavailable()
	}
	now := time.Now()
	for _, observed := range []time.Time{row.ModuleSeenAt, row.ObservedAt, row.SlotObservedAt.Time} {
		if observed.IsZero() || now.Sub(observed) > sdk.ContainerReadingMaxAge || observed.Sub(now) > sdk.ContainerClockSkewAllowance {
			return unavailable()
		}
	}
	return row, nil
}

func decodeAccountASICSnapshot(boardID int64, body []byte) (*hostedpb.GetAccountBoardASICReadingsResponse, error) {
	var snapshot mdk.GetHashboardASICsResponse
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &snapshot); err != nil {
		return nil, fleeterror.NewUnavailableErrorf("invalid controller ASIC response")
	}
	if len(snapshot.Asics) > 4096 || len(snapshot.GetLayout().GetEntries()) > 4096 {
		return nil, fleeterror.NewUnavailableErrorf("controller ASIC response too large")
	}
	positions := map[int32]*containerpb.BoardASICPosition{}
	for _, entry := range snapshot.GetLayout().GetEntries() {
		if entry.Index < 0 || positions[entry.Index] != nil {
			return nil, fleeterror.NewUnavailableErrorf("invalid controller ASIC layout")
		}
		positions[entry.Index] = &containerpb.BoardASICPosition{StackId: entry.StackId, StackIndex: entry.StackIndex, X: entry.X, Y: entry.Y}
	}
	result := &hostedpb.GetAccountBoardASICReadingsResponse{HashboardId: boardID, AsicsPerStack: snapshot.GetLayout().GetAsicsPerStack(),
		LayoutCleared: snapshot.Layout != nil && len(snapshot.Layout.Entries) == 0 && len(snapshot.Asics) == 0}
	seen := map[int32]bool{}
	for _, asic := range snapshot.Asics {
		if asic.Index < 0 || seen[asic.Index] {
			return nil, fleeterror.NewUnavailableErrorf("invalid controller ASIC readings")
		}
		seen[asic.Index] = true
		result.Asics = append(result.Asics, &containerpb.BoardASICReading{Index: asic.Index,
			TemperatureC: float64(asic.TemperatureDc) / 10, HashrateGhs: float64(asic.HashrateGhs10) / 10,
			VoltageV: float64(asic.VoltageMv) / 1000, FrequencyMhz: float64(asic.FrequencyMhz),
			PassRatePercent: float64(asic.PassRateBp) / 100, ThermalQuarantined: asic.ThermalQuarantined, Position: positions[asic.Index]})
	}
	return result, nil
}
