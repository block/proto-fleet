package sqlstores

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	fm "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	tm "github.com/block/proto-fleet/server/generated/grpc/telemetry/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/credentialblob"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/enrollment"
	minermodels "github.com/block/proto-fleet/server/internal/domain/miner/models"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	stores "github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	"github.com/block/proto-fleet/server/internal/infrastructure/secrets"
	"github.com/block/proto-fleet/server/internal/runtimepolicy"
)

var _ stores.DeviceStore = &SQLDeviceStore{}

// handleQueryError wraps database query errors with appropriate FleetError types.
// It converts sql.ErrNoRows to NotFoundError with a user-friendly message,
// and wraps unexpected database errors as InternalError with full error context.
// notFoundMsg should be a complete user-friendly message (e.g., "device not found with id=123").
// internalMsg should describe the operation context (e.g., "failed to query device").
func handleQueryError(err error, notFoundMsg, internalMsg string) error {
	if err == nil {
		return nil
	}
	if err == sql.ErrNoRows {
		return fleeterror.NewNotFoundError(notFoundMsg)
	}
	return fleeterror.NewInternalErrorf("%s: %v", internalMsg, err)
}

type SQLDeviceStore struct {
	SQLConnectionManager
	statusRefreshInterval time.Duration
}

func NewSQLDeviceStore(conn *sql.DB) *SQLDeviceStore {
	return &SQLDeviceStore{
		SQLConnectionManager:  NewSQLConnectionManager(conn),
		statusRefreshInterval: time.Minute,
	}
}

// WithStatusFreshnessThreshold limits the refresh interval to half the closer's
// freshness threshold, capped at one minute. Call it before polling starts.
// Nonpositive thresholds retain the default, matching diagnostics configuration.
func (s *SQLDeviceStore) WithStatusFreshnessThreshold(threshold time.Duration) *SQLDeviceStore {
	if threshold > 0 {
		s.statusRefreshInterval = min(time.Minute, threshold/2)
	}
	return s
}

func (s *SQLDeviceStore) getQueries(ctx context.Context) sqlc.Querier {
	return s.GetQueries(ctx)
}

func (s *SQLDeviceStore) GetDeviceByDeviceIdentifier(ctx context.Context, identifier string, orgID int64) (*pb.Device, error) {
	device, err := s.getQueries(ctx).GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: identifier,
		OrgID:            orgID,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("device not found with identifier=%s org_id=%d", identifier, orgID),
			fmt.Sprintf("failed to query device with identifier=%s org_id=%d", identifier, orgID))
	}

	discoveredDevice, err := s.getQueries(ctx).GetDiscoveredDeviceByID(ctx, sqlc.GetDiscoveredDeviceByIDParams{
		ID:    device.DiscoveredDeviceID,
		OrgID: orgID,
	})

	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("discovered device not found with id=%d org_id=%d", device.DiscoveredDeviceID, orgID),
			"failed to query discovered device")
	}

	result := &pb.Device{
		DeviceIdentifier: device.DeviceIdentifier,
		MacAddress:       device.MacAddress,
		SerialNumber:     device.SerialNumber.String,
		Model:            discoveredDevice.Model.String,
		DeviceClass:      commonpb.DeviceClass(discoveredDevice.DeviceClass),
		DriverName:       discoveredDevice.DriverName,
		Manufacturer:     discoveredDevice.Manufacturer.String,
		IpAddress:        discoveredDevice.IpAddress,
		Port:             discoveredDevice.Port,
		UrlScheme:        discoveredDevice.UrlScheme,
		RpcPort:          discoveredDevice.RpcPort,
		RpcTls:           discoveredDevice.RpcTls,
	}

	return result, nil
}

func (s *SQLDeviceStore) GetDeviceSiteID(ctx context.Context, identifier string, orgID int64) (*int64, error) {
	device, err := s.getQueries(ctx).GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: identifier,
		OrgID:            orgID,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("device not found with identifier=%s org_id=%d", identifier, orgID),
			fmt.Sprintf("failed to query device with identifier=%s org_id=%d", identifier, orgID))
	}
	if !device.SiteID.Valid {
		return nil, nil
	}

	siteID := device.SiteID.Int64
	return &siteID, nil
}

func (s *SQLDeviceStore) GetDistinctDeviceSiteIDs(ctx context.Context, orgID int64, identifiers []string) ([]*int64, error) {
	rows, err := s.getQueries(ctx).GetDistinctDeviceSiteIDs(ctx, sqlc.GetDistinctDeviceSiteIDsParams{
		OrgID:             orgID,
		DeviceIdentifiers: identifiers,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("devices not found for org_id=%d", orgID),
			fmt.Sprintf("failed to query distinct device site_ids for org_id=%d", orgID))
	}
	return nullInt64sToPtrs(rows), nil
}

func (s *SQLDeviceStore) UpdateDeviceInfo(ctx context.Context, device *pb.Device, orgID int64) error {
	err := s.getQueries(ctx).UpdateDeviceInfo(ctx, sqlc.UpdateDeviceInfoParams{
		MacAddress:       networking.NormalizeMAC(device.MacAddress),
		SerialNumber:     device.SerialNumber,
		DeviceIdentifier: device.DeviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		// %w so callers can recover the DB cause (e.g. a serial unique-violation).
		return fleeterror.NewInternalErrorf("failed to update device info for identifier=%s org_id=%d: %w", device.DeviceIdentifier, orgID, err)
	}
	return nil
}

func (s *SQLDeviceStore) InsertDevice(ctx context.Context, device *pb.Device, orgID int64, discoveredDeviceIdentifier string) error {
	// Look up the discovered device database ID
	discoveredDevice, err := s.getQueries(ctx).GetDiscoveredDeviceByDeviceIdentifier(ctx, sqlc.GetDiscoveredDeviceByDeviceIdentifierParams{
		DeviceIdentifier: discoveredDeviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return handleQueryError(err,
			fmt.Sprintf("discovered device not found with identifier=%s org_id=%d", discoveredDeviceIdentifier, orgID),
			fmt.Sprintf("failed to query discovered device with identifier=%s org_id=%d", discoveredDeviceIdentifier, orgID))
	}

	_, err = s.getQueries(ctx).InsertDevice(ctx, sqlc.InsertDeviceParams{
		OrgID:              orgID,
		DiscoveredDeviceID: discoveredDevice.ID,
		DeviceIdentifier:   device.DeviceIdentifier,
		MacAddress:         networking.NormalizeMAC(device.MacAddress),
		SerialNumber:       sql.NullString{String: device.SerialNumber, Valid: device.SerialNumber != ""},
	})

	if err != nil {
		return err
	}

	return nil
}

func (s *SQLDeviceStore) UpsertMinerCredentials(ctx context.Context, device *pb.Device, orgID int64, usernameEnc string, passwordEnc *secrets.Text) error {
	dbDevice, err := s.getQueries(ctx).GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: device.DeviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return handleQueryError(err,
			fmt.Sprintf("device not found for credentials update with identifier=%s org_id=%d", device.DeviceIdentifier, orgID),
			"failed to query device")
	}
	err = s.getQueries(ctx).UpsertMinerCredentials(ctx, sqlc.UpsertMinerCredentialsParams{
		DeviceID:    dbDevice.ID,
		UsernameEnc: usernameEnc,
		PasswordEnc: passwordEnc.Value(),
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to upsert miner credentials: %v", err)
	}
	return nil
}

func (s *SQLDeviceStore) UpsertDevicePairing(ctx context.Context, device *pb.Device, orgID int64, pairingStatus string) error {
	dbDevice, err := s.getQueries(ctx).GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: device.DeviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return handleQueryError(err,
			fmt.Sprintf("device not found for pairing update with identifier=%s org_id=%d", device.DeviceIdentifier, orgID),
			"failed to query device")
	}
	_, err = s.getQueries(ctx).UpsertDevicePairing(ctx, sqlc.UpsertDevicePairingParams{
		DeviceID:      dbDevice.ID,
		PairingStatus: sqlc.PairingStatusEnum(pairingStatus),
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to upsert device pairing: %v", err)
	}
	return nil
}

func (s *SQLDeviceStore) SetDevicePairingAuthNeededIfNotPaired(ctx context.Context, device *pb.Device, orgID int64) (bool, error) {
	dbDevice, err := s.getQueries(ctx).GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: device.DeviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return false, handleQueryError(err,
			fmt.Sprintf("device not found for pairing update with identifier=%s org_id=%d", device.DeviceIdentifier, orgID),
			"failed to query device")
	}
	rows, err := s.getQueries(ctx).SetDevicePairingAuthNeededIfNotPaired(ctx, dbDevice.ID)
	if err != nil {
		return false, fleeterror.NewInternalErrorf("failed to set auth-needed pairing: %v", err)
	}
	return rows > 0, nil
}

// UpdateDevicePairingStatusByIdentifier writes the new pairing_status for
// the device when the device exists and is not soft-deleted.
func (s *SQLDeviceStore) UpdateDevicePairingStatusByIdentifier(ctx context.Context, deviceIdentifier string, pairingStatus string) error {
	err := s.getQueries(ctx).UpdateDevicePairingStatusByIdentifier(ctx, sqlc.UpdateDevicePairingStatusByIdentifierParams{
		PairingStatus:    sqlc.PairingStatusEnum(pairingStatus),
		DeviceIdentifier: deviceIdentifier,
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to update device pairing status for device %s: %v", deviceIdentifier, err)
	}
	return nil
}

// ReconcileDefaultPasswordPairingStatusByIdentifier reconciles only the
// paired-like PAIRED <-> DEFAULT_PASSWORD state machine. eligible=false means
// the current row was deleted, missing, or in a non paired-like state; updated
// says whether the status actually changed.
func (s *SQLDeviceStore) ReconcileDefaultPasswordPairingStatusByIdentifier(ctx context.Context, deviceIdentifier string, pairingStatus string) (eligible bool, updated bool, err error) {
	row, err := s.getQueries(ctx).ReconcileDefaultPasswordPairingStatusByIdentifier(ctx, sqlc.ReconcileDefaultPasswordPairingStatusByIdentifierParams{
		DeviceIdentifier: deviceIdentifier,
		PairingStatus:    sqlc.PairingStatusEnum(pairingStatus),
	})
	if err != nil {
		return false, false, fleeterror.NewInternalErrorf("failed to reconcile default-password pairing status for device %s: %v", deviceIdentifier, err)
	}
	return row.Eligible, row.Updated, nil
}

// ReconcileAuthenticationNeededPairingStatusByIdentifier moves only paired-like
// rows to AUTHENTICATION_NEEDED. eligible=false means the current row was
// deleted, missing, at another endpoint, or in a lifecycle state telemetry must not resurrect.
func (s *SQLDeviceStore) ReconcileAuthenticationNeededPairingStatusByIdentifier(ctx context.Context, deviceIdentifier string, orgID int64, endpoint networking.ConnectionInfo) (eligible bool, updated bool, err error) {
	row, err := db.WithTransaction(ctx, s.conn.DB, func(q sqlc.Querier) (sqlc.ReconcileAuthenticationNeededPairingStatusByIdentifierRow, error) {
		locked, err := q.LockDeviceByIdentifier(ctx, sqlc.LockDeviceByIdentifierParams{
			DeviceIdentifier: deviceIdentifier,
			OrgID:            orgID,
		})
		if err != nil || len(locked) == 0 {
			return sqlc.ReconcileAuthenticationNeededPairingStatusByIdentifierRow{}, err
		}
		// Recheck the endpoint in a fresh statement after any concurrent recovery.
		return q.ReconcileAuthenticationNeededPairingStatusByIdentifier(ctx, sqlc.ReconcileAuthenticationNeededPairingStatusByIdentifierParams{
			DeviceIdentifier:  deviceIdentifier,
			OrgID:             orgID,
			ExpectedIpAddress: string(endpoint.IPAddress),
			ExpectedPort:      endpoint.Port.String(),
			ExpectedUrlScheme: endpoint.Protocol.String(),
		})
	})
	if err != nil {
		return false, false, fleeterror.NewInternalErrorf("failed to reconcile auth-needed pairing status for device %s: %v", deviceIdentifier, err)
	}
	return row.Eligible, row.Updated, nil
}

func (s *SQLDeviceStore) LockDeviceForCloudRecoveryByIdentifier(ctx context.Context, deviceIdentifier string, orgID int64) (bool, error) {
	rows, err := s.getQueries(ctx).LockDeviceByIdentifier(ctx, sqlc.LockDeviceByIdentifierParams{
		DeviceIdentifier: deviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return false, fleeterror.NewInternalErrorf("failed to lock device %s for cloud recovery: %w", deviceIdentifier, err)
	}
	return len(rows) != 0, nil
}

func (s *SQLDeviceStore) ReconcileCloudAuthenticationNeededPairingStatusByIdentifier(ctx context.Context, deviceIdentifier string, orgID int64) (eligible bool, updated bool, err error) {
	row, err := s.getQueries(ctx).ReconcileCloudAuthNeededByIdentifier(ctx, sqlc.ReconcileCloudAuthNeededByIdentifierParams{
		DeviceIdentifier: deviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return false, false, fleeterror.NewInternalErrorf("failed to reconcile cloud auth-needed pairing status for device %s: %w", deviceIdentifier, err)
	}
	return row.Eligible, row.Updated, nil
}

func (s *SQLDeviceStore) GetDevicePairingStatusByIdentifier(ctx context.Context, deviceIdentifier string, orgID int64) (string, error) {
	device, err := s.getQueries(ctx).GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: deviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return "", handleQueryError(err,
			fmt.Sprintf("device not found for pairing status with identifier=%s org_id=%d", deviceIdentifier, orgID),
			"failed to query device")
	}

	pairingStatus, err := s.getQueries(ctx).GetDevicePairingStatusByDeviceDatabaseID(ctx, device.ID)
	if err != nil {
		return "", handleQueryError(err,
			fmt.Sprintf("pairing status not found for device_id=%d identifier=%s", device.ID, deviceIdentifier),
			"failed to query device pairing status")
	}

	return string(pairingStatus), nil
}

func (s *SQLDeviceStore) GetMinerCredentials(ctx context.Context, device *pb.Device, orgID int64) (*pb.Credentials, error) {
	dbDevice, err := s.GetQueries(ctx).GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: device.DeviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("device not found for credentials retrieval with identifier=%s org_id=%d", device.DeviceIdentifier, orgID),
			"failed to query device")
	}
	credentials, err := s.GetQueries(ctx).GetMinerCredentialsByDeviceID(ctx, dbDevice.ID)
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("miner credentials not found for device_id=%d identifier=%s", dbDevice.ID, device.DeviceIdentifier),
			"failed to get miner credentials")
	}
	return &pb.Credentials{
		Username: credentials.UsernameEnc,
		Password: &credentials.PasswordEnc,
	}, nil
}

func (s *SQLDeviceStore) GetDeviceWithIPAssignment(ctx context.Context, deviceIdentifier string, orgID int64) (*discoverymodels.DiscoveredDevice, error) {
	q := s.GetQueries(ctx)

	device, err := q.GetDeviceByDeviceIdentifier(ctx, sqlc.GetDeviceByDeviceIdentifierParams{
		DeviceIdentifier: deviceIdentifier,
		OrgID:            orgID,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("device not found for IP assignment with identifier=%s org_id=%d", deviceIdentifier, orgID),
			"failed to query device")
	}

	discoveredDevice, err := s.getQueries(ctx).GetDiscoveredDeviceByID(ctx, sqlc.GetDiscoveredDeviceByIDParams{
		ID:    device.DiscoveredDeviceID,
		OrgID: orgID,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("discovered device not found for device_identifier=%s org_id=%d", deviceIdentifier, orgID),
			fmt.Sprintf("failed to query discovered device for device_identifier=%s org_id=%d", deviceIdentifier, orgID))
	}

	return &discoverymodels.DiscoveredDevice{
		Device: pb.Device{
			DeviceIdentifier: device.DeviceIdentifier,
			MacAddress:       device.MacAddress,
			SerialNumber:     device.SerialNumber.String,
			Model:            discoveredDevice.Model.String,
			DeviceClass:      commonpb.DeviceClass(discoveredDevice.DeviceClass),
			Manufacturer:     discoveredDevice.Manufacturer.String,
			IpAddress:        discoveredDevice.IpAddress,
			Port:             discoveredDevice.Port,
			UrlScheme:        discoveredDevice.UrlScheme,
			RpcPort:          discoveredDevice.RpcPort,
			RpcTls:           discoveredDevice.RpcTls,
		},
		OrgID: orgID,
	}, nil
}

func (s *SQLDeviceStore) GetTotalPairedDevices(ctx context.Context, orgID int64, filter *stores.MinerFilter) (int64, error) {
	fp := buildFilterParams(filter)

	// site_ids may be nil (all-sites); the query COALESCEs NULL to an empty
	// array so the cardinality()=0 "no filter" branch fires.
	var siteIDs []int64
	includeUnassigned := false
	if filter != nil {
		siteIDs = filter.SiteIDs
		includeUnassigned = filter.IncludeUnassigned
	}

	return s.GetQueries(ctx).GetTotalPairedDevices(ctx, sqlc.GetTotalPairedDevicesParams{
		OrgID:             orgID,
		StatusFilter:      fp.statusFilter,
		ModelFilter:       fp.modelFilter,
		SiteIds:           siteIDs,
		IncludeUnassigned: includeUnassigned,
	})
}

func (s *SQLDeviceStore) GetTotalPairedMiners(ctx context.Context, orgID int64, filter *stores.MinerFilter) (int64, error) {
	fp := buildFilterParams(filter)

	// site_ids may be nil (all-sites); the query COALESCEs NULL to an empty
	// array so the cardinality()=0 "no filter" branch fires.
	var siteIDs []int64
	includeUnassigned := false
	if filter != nil {
		siteIDs = filter.SiteIDs
		includeUnassigned = filter.IncludeUnassigned
	}

	return s.GetQueries(ctx).GetTotalPairedMiners(ctx, sqlc.GetTotalPairedMinersParams{
		OrgID:             orgID,
		StatusFilter:      fp.statusFilter,
		ModelFilter:       fp.modelFilter,
		SiteIds:           siteIDs,
		IncludeUnassigned: includeUnassigned,
	})
}

func (s *SQLDeviceStore) GetTotalDevicesPendingAuth(ctx context.Context, orgID int64) (int64, error) {
	return s.GetQueries(ctx).GetTotalDevicesPendingAuth(ctx, orgID)
}

func (s *SQLDeviceStore) GetAlreadyPairedDeviceIdentifiers(ctx context.Context, orgID int64, deviceIdentifiers []string) ([]string, error) {
	identifiers, err := s.GetQueries(ctx).GetAlreadyPairedDeviceIdentifiers(ctx, sqlc.GetAlreadyPairedDeviceIdentifiersParams{
		OrgID:             orgID,
		DeviceIdentifiers: deviceIdentifiers,
	})
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get already-paired device identifiers: %w", err)
	}
	return identifiers, nil
}

func (s *SQLDeviceStore) GetAllPairedDeviceIdentifiers(ctx context.Context) ([]models.DeviceIdentifier, error) {
	identifiers, err := s.GetQueries(ctx).GetAllPairedDeviceIdentifiers(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get all paired device identifiers: %v", err)
	}

	deviceIDs := make([]models.DeviceIdentifier, 0, len(identifiers))
	for _, identifier := range identifiers {
		deviceIDs = append(deviceIDs, models.DeviceIdentifier(identifier))
	}

	return deviceIDs, nil
}

func (s *SQLDeviceStore) GetTelemetryEligibleDeviceIdentifiers(ctx context.Context, deviceIDs []models.DeviceIdentifier) ([]models.DeviceIdentifier, error) {
	identifiers := make([]string, len(deviceIDs))
	for i, id := range deviceIDs {
		identifiers[i] = id.String()
	}
	eligible, err := s.GetQueries(ctx).GetTelemetryEligibleDeviceIdentifiers(ctx, identifiers)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get telemetry-eligible device identifiers: %w", err)
	}
	return models.ToDeviceIdentifiers(eligible), nil
}

// GetDeviceOrgDriverAndSite returns the trusted (org_id, driver_name, site_id)
// for a paired-like device. site_id is 0 when the device is not assigned to a site.
func (s *SQLDeviceStore) GetDeviceOrgDriverAndSite(ctx context.Context, deviceIdentifier models.DeviceIdentifier) (int64, string, int64, error) {
	row, err := s.GetQueries(ctx).GetDeviceWithCredentialsAndIPByDeviceIdentifier(ctx, string(deviceIdentifier))
	if err != nil {
		return 0, "", 0, handleQueryError(err,
			fmt.Sprintf("device not found with identifier=%s", deviceIdentifier),
			fmt.Sprintf("failed to resolve org/driver/site for device identifier=%s", deviceIdentifier))
	}
	var siteID int64
	if row.SiteID.Valid {
		siteID = row.SiteID.Int64
	}
	return row.OrgID, row.DriverName, siteID, nil
}

// GetMinerStateCounts returns counts of miners by operational state.
// Bucket rules live in CountMinersByState in server/sqlc/queries/device.sql
// and mirror MinerStatus.tsx (auth-needed overrides sleeping).
func (s *SQLDeviceStore) GetMinerStateCounts(ctx context.Context, orgID int64, filter *stores.MinerFilter) (*tm.MinerStateCounts, error) {
	fp := buildMinerFilterParams(filter)
	// The dashboard counts would diverge from the filtered list if this routed
	// differently than the list query.
	if fp.requiresDynamicQuery() {
		return s.executeStateCountsQuery(ctx, orgID, fp)
	}

	counts, err := s.getQueries(ctx).CountMinersByState(ctx, sqlc.CountMinersByStateParams{
		OrgID:                   orgID,
		StatusFilter:            fp.statusFilter,
		StatusValues:            fp.statusValues,
		NeedsAttentionFilter:    sql.NullBool{Bool: fp.needsAttentionFilter, Valid: fp.needsAttentionFilter},
		IncludeNullStatusFilter: sql.NullBool{Bool: fp.includeNullStatus, Valid: fp.includeNullStatus},
		ModelFilter:             fp.modelFilter,
		ModelValues:             fp.modelValues,
		DeviceIdentifiersFilter: fp.deviceIdentifiersFilter,
		DeviceIdentifierValues:  fp.deviceIdentifierValues,
		GroupIdsFilter:          fp.groupIDsFilter,
		GroupIDValues:           fp.groupIDValues,
		RackIdsFilter:           fp.rackIDsFilter,
		RackIDValues:            fp.rackIDValues,
		FirmwareVersionsFilter:  fp.firmwareVersionsFilter,
		FirmwareVersionValues:   fp.firmwareVersionValues,
	})
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to count miners by state: %v", err)
	}

	return &tm.MinerStateCounts{
		HashingCount:  int32(counts.HashingCount),  //nolint:gosec // Miner counts bounded by fleet size (<millions)
		BrokenCount:   int32(counts.BrokenCount),   //nolint:gosec // Miner counts bounded by fleet size (<millions)
		OfflineCount:  int32(counts.OfflineCount),  //nolint:gosec // Miner counts bounded by fleet size (<millions)
		SleepingCount: int32(counts.SleepingCount), //nolint:gosec // Miner counts bounded by fleet size (<millions)
	}, nil
}

func (s *SQLDeviceStore) GetContainerModuleStateCounts(ctx context.Context, orgID int64, filter *stores.MinerFilter, readable stores.SiteReadScope) (int64, *tm.MinerStateCounts, error) {
	var siteIDs []int64
	includeUnassigned := false
	if filter != nil {
		siteIDs = filter.SiteIDs
		includeUnassigned = filter.IncludeUnassigned
	}

	row, err := s.getQueries(ctx).CountContainerModulesByState(ctx, sqlc.CountContainerModulesByStateParams{
		OrgID:             orgID,
		SiteIds:           siteIDs,
		IncludeUnassigned: includeUnassigned,
		ReadOrgWide:       readable.OrgWide,
		ReadSiteIds:       readable.SiteIDs,
	})
	if err != nil {
		return 0, nil, fleeterror.NewInternalErrorf("failed to count container modules by state: %v", err)
	}

	return row.ModuleCount, &tm.MinerStateCounts{
		HashingCount:  int32(row.HashingCount),  //nolint:gosec // Module counts bounded by fleet size (<millions)
		BrokenCount:   int32(row.BrokenCount),   //nolint:gosec // Module counts bounded by fleet size (<millions)
		OfflineCount:  int32(row.OfflineCount),  //nolint:gosec // Module counts bounded by fleet size (<millions)
		SleepingCount: int32(row.SleepingCount), //nolint:gosec // Module counts bounded by fleet size (<millions)
	}, nil
}

func (s *SQLDeviceStore) GetAvailableModels(ctx context.Context, orgID int64) ([]string, error) {
	nullModels, err := s.getQueries(ctx).GetAvailableModels(ctx, orgID)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get available models: %v", err)
	}
	models := make([]string, 0, len(nullModels))
	for _, m := range nullModels {
		if m.Valid && m.String != "" {
			models = append(models, m.String)
		}
	}
	return models, nil
}

func (s *SQLDeviceStore) GetAvailableFirmwareVersions(ctx context.Context, orgID int64) ([]string, error) {
	nullVersions, err := s.getQueries(ctx).GetAvailableFirmwareVersions(ctx, orgID)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get available firmware versions: %v", err)
	}
	versions := make([]string, 0, len(nullVersions))
	for _, v := range nullVersions {
		if v.Valid && v.String != "" {
			versions = append(versions, v.String)
		}
	}
	return versions, nil
}

func (s *SQLDeviceStore) GetMinerModelGroups(ctx context.Context, orgID int64, filter *stores.MinerFilter) ([]stores.MinerModelGroupResult, error) {
	// The bulk-action modal shows these counts beside the filtered list, so both
	// must route the same way.
	if buildMinerFilterParams(filter).requiresDynamicQuery() {
		return s.executeModelGroupsDynamicQuery(ctx, orgID, filter)
	}

	fp := buildFilterParams(filter)

	rows, err := s.getQueries(ctx).GetMinerModelGroups(ctx, sqlc.GetMinerModelGroupsParams{
		OrgID:          orgID,
		ModelFilter:    fp.modelFilter,
		StatusFilter:   fp.statusFilter,
		FirmwareFilter: fp.firmwareFilter,
		FirmwareValues: fp.firmwareValues,
	})
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get miner model groups: %v", err)
	}

	results := make([]stores.MinerModelGroupResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, stores.MinerModelGroupResult{
			Model:        row.Model.String,
			Manufacturer: row.Manufacturer.String,
			Count:        row.Count,
		})
	}
	return results, nil
}

// executeModelGroupsDynamicQuery runs the dynamic equivalent of the static
// GetMinerModelGroups sqlc query, used when the filter contains predicates
// the static query can't express (numeric ranges, CIDR membership).
func (s *SQLDeviceStore) executeModelGroupsDynamicQuery(ctx context.Context, orgID int64, filter *stores.MinerFilter) ([]stores.MinerModelGroupResult, error) {
	fp := buildMinerFilterParams(filter)
	query, args := s.buildModelGroupsQuerySQL(orgID, fp)

	sqlRows, err := s.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get miner model groups: %v", err)
	}
	defer sqlRows.Close()

	var results []stores.MinerModelGroupResult
	for sqlRows.Next() {
		var row stores.MinerModelGroupResult
		var model, manufacturer sql.NullString
		if err := sqlRows.Scan(&model, &manufacturer, &row.Count); err != nil {
			return nil, fleeterror.NewInternalErrorf("failed to scan miner model group row: %v", err)
		}
		row.Model = model.String
		row.Manufacturer = manufacturer.String
		results = append(results, row)
	}
	if err := sqlRows.Err(); err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to iterate miner model groups: %v", err)
	}
	return results, nil
}

// buildModelGroupsQuerySQL mirrors the static GetMinerModelGroups query's
// shape (password-update eligible, non-empty model, GROUP BY model+manufacturer)
// while reusing appendFilterSQL so numeric/CIDR predicates and the
// OFFLINE-exclusion rule stay consistent with the list query.
func (s *SQLDeviceStore) buildModelGroupsQuerySQL(orgID int64, fp minerFilterParams) (string, []any) {
	var sb strings.Builder
	args := []any{orgID}
	argNum := 2

	filterNeedsTelemetry := len(fp.numericRanges) > 0
	appendTelemetryCTEPrefix(&sb, filterNeedsTelemetry, "NULL", false)

	sb.WriteString(`SELECT discovered_device.model, discovered_device.manufacturer, COUNT(*)::int AS count`)
	sb.WriteString(minerFromJoins)
	if filterNeedsTelemetry {
		sb.WriteString(" " + minerTelemetryInnerJoin)
	}
	sb.WriteString(minerWhereClause)
	sb.WriteString(`
    AND device_pairing.pairing_status IN ('PAIRED', 'DEFAULT_PASSWORD')
    AND discovered_device.model IS NOT NULL
    AND discovered_device.model != ''`)

	args, _ = appendFilterSQL(&sb, args, argNum, orgID, fp)

	sb.WriteString(`
GROUP BY discovered_device.model, discovered_device.manufacturer
ORDER BY discovered_device.manufacturer, discovered_device.model`)

	return sb.String(), args
}

// modelGroupFilterParams carries the parameters consumed by GetTotalPairedDevices
// and GetMinerModelGroups. Status and model use the legacy CSV+string_to_array
// pattern (their values are enum/UI-controlled and never contain commas);
// firmware versions and zones pass as real PG arrays (sentinel + values) so
// values like "Austin, Building 1" survive intact. The unset sentinel signals
// "no filter applied".
type modelGroupFilterParams struct {
	statusFilter   sql.NullString
	modelFilter    sql.NullString
	firmwareFilter sql.NullString
	firmwareValues []string
}

// csvNullString joins values with commas. An empty input produces an unset
// (NULL-valued) NullString so the SQL narg check treats the filter as absent.
func csvNullString(values []string) sql.NullString {
	if len(values) == 0 {
		return sql.NullString{}
	}
	return sql.NullString{String: strings.Join(values, ","), Valid: true}
}

func buildFilterParams(filter *stores.MinerFilter) modelGroupFilterParams {
	var fp modelGroupFilterParams
	if filter == nil {
		return fp
	}

	if len(filter.DeviceStatusFilter) > 0 {
		statuses := make([]string, 0, len(filter.DeviceStatusFilter))
		for _, status := range filter.DeviceStatusFilter {
			statuses = append(statuses, string(toDeviceStatus(status)))
		}
		fp.statusFilter = csvNullString(statuses)
	}
	fp.modelFilter = csvNullString(filter.ModelNames)

	if len(filter.FirmwareVersions) > 0 {
		fp.firmwareFilter = sql.NullString{Valid: true}
		fp.firmwareValues = filter.FirmwareVersions
	}

	return fp
}

func (s *SQLDeviceStore) UpsertDeviceStatus(ctx context.Context, deviceIdentifier models.DeviceIdentifier, status minermodels.MinerStatus, details string) error {
	return s.upsertDeviceStatus(ctx, deviceIdentifier, status, details, sql.NullTime{})
}

// MarkFirmwareRebootRequiredStatus records when the installed firmware first
// required a reboot independently of when polling notices the terminal state.
func (s *SQLDeviceStore) MarkFirmwareRebootRequiredStatus(ctx context.Context, deviceIdentifier models.DeviceIdentifier, rebootRequiredAfter time.Time) error {
	return s.upsertDeviceStatus(ctx, deviceIdentifier, minermodels.MinerStatusRebootRequired, "", sql.NullTime{Time: rebootRequiredAfter, Valid: !rebootRequiredAfter.IsZero()})
}

func (s *SQLDeviceStore) upsertDeviceStatus(ctx context.Context, deviceIdentifier models.DeviceIdentifier, status minermodels.MinerStatus, details string, rebootRequiredAfter sql.NullTime) error {
	sqlStatus := toDeviceStatus(status)
	deviceID, err := s.getQueries(ctx).GetDeviceIDByDeviceIdentifier(ctx, deviceIdentifier.String())
	if err != nil {
		return handleQueryError(err,
			fmt.Sprintf("device not found for status update with identifier=%s", deviceIdentifier),
			"failed to get device ID")
	}

	err = s.getQueries(ctx).UpsertDeviceStatus(ctx, sqlc.UpsertDeviceStatusParams{
		DeviceID:            deviceID,
		Status:              sqlStatus,
		StatusTimestamp:     sql.NullTime{Time: time.Now(), Valid: true},
		StatusDetails:       sql.NullString{String: details, Valid: false},
		RebootRequiredAfter: rebootRequiredAfter,
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to upsert device status: %v", err)
	}
	return nil
}

// ReconcileRebootRequiredStatus clears a pending reboot only when the observed
// boot is newer than the current installation's reboot boundary. The conditional
// update also protects a newer installation that raced with the telemetry sample.
func (s *SQLDeviceStore) ReconcileRebootRequiredStatus(ctx context.Context, deviceIdentifier models.DeviceIdentifier, bootedAfter time.Time, status minermodels.MinerStatus) (bool, error) {
	updated, err := s.getQueries(ctx).ReconcileRebootRequiredStatus(ctx, sqlc.ReconcileRebootRequiredStatusParams{
		DeviceIdentifier: deviceIdentifier.String(),
		BootedAfter:      bootedAfter,
		Status:           toDeviceStatus(status),
	})
	if err != nil {
		return false, fleeterror.NewInternalErrorf("failed to reconcile reboot-required device status: %v", err)
	}
	return updated > 0, nil
}

// UpsertDeviceStatuses writes status changes immediately and refreshes unchanged
// statuses at most once per refresh interval in a single bulk query.
func (s *SQLDeviceStore) UpsertDeviceStatuses(ctx context.Context, updates []stores.DeviceStatusUpdate) error {
	if len(updates) == 0 {
		return nil
	}

	// Batch lookup: get device IDs for all identifiers
	identifiers := make([]string, len(updates))
	for i, u := range updates {
		identifiers[i] = u.DeviceIdentifier.String()
	}

	rows, err := s.getQueries(ctx).GetDeviceIDsWithIdentifiers(ctx, identifiers)
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to get device IDs for status update: %v", err)
	}

	idMap := make(map[string]int64, len(rows))
	for _, row := range rows {
		idMap[row.DeviceIdentifier] = row.ID
	}

	// Collect valid updates with their device IDs, deduplicating by device_id.
	// PostgreSQL's ON CONFLICT DO UPDATE cannot affect the same row twice in one INSERT,
	// so we keep only the last update for each device_id (last-write-wins semantics).
	type deviceStatusUpdateWithID struct {
		deviceID int64
		update   stores.DeviceStatusUpdate
	}
	dedupedByDeviceID := make(map[int64]deviceStatusUpdateWithID)
	notFoundCount := 0
	for _, u := range updates {
		deviceID, found := idMap[u.DeviceIdentifier.String()]
		if !found {
			notFoundCount++
			continue
		}
		dedupedByDeviceID[deviceID] = deviceStatusUpdateWithID{deviceID: deviceID, update: u}
	}

	validUpdates := make([]deviceStatusUpdateWithID, 0, len(dedupedByDeviceID))
	for _, v := range dedupedByDeviceID {
		validUpdates = append(validUpdates, v)
	}
	if notFoundCount > 0 {
		slog.Warn("some devices not found for status update",
			"not_found", notFoundCount,
			"total", len(updates),
			"succeeded", len(validUpdates))
	}

	if len(validUpdates) == 0 {
		return fleeterror.NewInternalErrorf("all %d devices not found for status update", len(updates))
	}

	// Sort by device_id for consistent lock ordering. This prevents deadlocks
	// with queries that scan device_status in index order (e.g., CloseStaleErrors
	// EXISTS subquery which acquires shared locks during its scan).
	sort.Slice(validUpdates, func(i, j int) bool {
		return validUpdates[i].deviceID < validUpdates[j].deviceID
	})

	// Build args in sorted order
	args := make([]any, 0, len(validUpdates)*4+1)
	for _, v := range validUpdates {
		hasEvidence := v.update.Status != minermodels.MinerStatusOffline || v.update.OfflineConfirmed
		args = append(args, v.deviceID, toDeviceStatus(v.update.Status), "", hasEvidence)
	}
	args = append(args, s.statusRefreshInterval.Microseconds())

	query := buildDeviceStatusBulkUpsert(len(validUpdates))
	_, err = s.conn.ExecContext(ctx, query, args...)
	if err != nil {
		return fleeterror.NewInternalErrorf("bulk status upsert failed: %v", err)
	}
	return nil
}

// buildDeviceStatusBulkUpsert builds a bulk INSERT ... ON CONFLICT DO UPDATE query for PostgreSQL.
//
// We use a manual query instead of:
//   - N individual queries in a transaction: Creates long-running transactions that hold
//     locks and exhaust DB connections under load.
//   - sqlc :copyfrom: Uses COPY which doesn't support ON CONFLICT DO UPDATE,
//     requiring DELETE+INSERT which is slower and not atomic.
//
// A single bulk INSERT with ON CONFLICT DO UPDATE is both fast (1 round-trip) and atomic.
// The WHERE clause prevents telemetry status writes from overwriting firmware update
// states (UPDATING, REBOOT_REQUIRED) that are managed by the command execution
// service, and ignores late results for unpaired Node-discovered miners.
// Unchanged statuses refresh periodically without rewriting a stable device's row
// on every poll. A change in reachability evidence also updates the row, even
// when the status stays the same. Both timestamps use the database clock.
func buildDeviceStatusBulkUpsert(rowCount int) string {
	var b strings.Builder
	paramNum := 1
	for i := range rowCount {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "($%d, $%d, statement_timestamp(), $%d, CASE WHEN $%d THEN statement_timestamp() END)", paramNum, paramNum+1, paramNum+2, paramNum+3)
		paramNum += 4
	}

	return fmt.Sprintf(
		"INSERT INTO device_status (device_id, status, status_timestamp, status_details, telemetry_status_at) VALUES %s "+
			"ON CONFLICT (device_id) DO UPDATE SET "+
			"status = EXCLUDED.status, "+
			"status_timestamp = EXCLUDED.status_timestamp, "+
			"telemetry_status_at = EXCLUDED.telemetry_status_at, "+
			"status_details = EXCLUDED.status_details, "+
			"reboot_required_after = NULL "+
			"WHERE device_status.status NOT IN ('UPDATING', 'REBOOT_REQUIRED') "+
			"AND device_status.status_details IS DISTINCT FROM 'fleet_node_revoked' "+
			"AND (device_status.status IS DISTINCT FROM EXCLUDED.status "+
			"OR COALESCE(device_status.telemetry_status_at = device_status.status_timestamp, FALSE) IS DISTINCT FROM (EXCLUDED.telemetry_status_at IS NOT NULL) "+
			"OR device_status.status_timestamp IS NULL "+
			"OR device_status.status_timestamp <= statement_timestamp() - ($%d::bigint * interval '1 microsecond')) "+
			"AND NOT EXISTS ("+
			"SELECT 1 FROM device d "+
			"JOIN device_pairing dp ON dp.device_id = d.id AND dp.pairing_status = 'UNPAIRED' "+
			"JOIN discovered_device dd ON dd.id = d.discovered_device_id "+
			"WHERE d.id = EXCLUDED.device_id "+
			"AND dd.discovered_by_fleet_node_id IS NOT NULL "+
			"AND NOT EXISTS (SELECT 1 FROM fleet_node_device fnd WHERE fnd.device_id = d.id))",
		b.String(), paramNum,
	)
}

func toDeviceStatus(status minermodels.MinerStatus) sqlc.DeviceStatusEnum {
	//nolint:exhaustive // We handle all known statuses, but we may not handle all possible statuses.
	switch status {
	case minermodels.MinerStatusActive:
		return sqlc.DeviceStatusEnumACTIVE
	case minermodels.MinerStatusOffline:
		return sqlc.DeviceStatusEnumOFFLINE
	case minermodels.MinerStatusInactive:
		return sqlc.DeviceStatusEnumINACTIVE
	case minermodels.MinerStatusMaintenance:
		return sqlc.DeviceStatusEnumMAINTENANCE
	case minermodels.MinerStatusError:
		return sqlc.DeviceStatusEnumERROR
	case minermodels.MinerStatusNeedsMiningPool:
		return sqlc.DeviceStatusEnumNEEDSMININGPOOL
	case minermodels.MinerStatusUpdating:
		return sqlc.DeviceStatusEnumUPDATING
	case minermodels.MinerStatusRebootRequired:
		return sqlc.DeviceStatusEnumREBOOTREQUIRED
	default:
		return sqlc.DeviceStatusEnumUNKNOWN
	}
}

func toMinerStatus(status sqlc.DeviceStatusEnum) minermodels.MinerStatus {
	//nolint:exhaustive // We handle all known statuses, but we may not handle all possible statuses.
	switch status {
	case sqlc.DeviceStatusEnumACTIVE:
		return minermodels.MinerStatusActive
	case sqlc.DeviceStatusEnumOFFLINE:
		return minermodels.MinerStatusOffline
	case sqlc.DeviceStatusEnumINACTIVE:
		return minermodels.MinerStatusInactive
	case sqlc.DeviceStatusEnumMAINTENANCE:
		return minermodels.MinerStatusMaintenance
	case sqlc.DeviceStatusEnumERROR:
		return minermodels.MinerStatusError
	case sqlc.DeviceStatusEnumNEEDSMININGPOOL:
		return minermodels.MinerStatusNeedsMiningPool
	case sqlc.DeviceStatusEnumUPDATING:
		return minermodels.MinerStatusUpdating
	case sqlc.DeviceStatusEnumREBOOTREQUIRED:
		return minermodels.MinerStatusRebootRequired
	default:
		return minermodels.MinerStatusUnknown
	}
}

// ProtoDeviceStatusToSQL converts protobuf DeviceStatus enum to sqlc DeviceStatusStatus
// Exported helper for use across packages (e.g., command service)
func ProtoDeviceStatusToSQL(status fm.DeviceStatus) sqlc.DeviceStatusEnum {
	switch status {
	case fm.DeviceStatus_DEVICE_STATUS_UNSPECIFIED:
		return sqlc.DeviceStatusEnumUNKNOWN
	case fm.DeviceStatus_DEVICE_STATUS_ONLINE:
		return sqlc.DeviceStatusEnumACTIVE
	case fm.DeviceStatus_DEVICE_STATUS_OFFLINE:
		return sqlc.DeviceStatusEnumOFFLINE
	case fm.DeviceStatus_DEVICE_STATUS_MAINTENANCE:
		return sqlc.DeviceStatusEnumMAINTENANCE
	case fm.DeviceStatus_DEVICE_STATUS_ERROR:
		return sqlc.DeviceStatusEnumERROR
	case fm.DeviceStatus_DEVICE_STATUS_INACTIVE:
		return sqlc.DeviceStatusEnumINACTIVE
	case fm.DeviceStatus_DEVICE_STATUS_NEEDS_MINING_POOL:
		return sqlc.DeviceStatusEnumNEEDSMININGPOOL
	case fm.DeviceStatus_DEVICE_STATUS_UPDATING:
		return sqlc.DeviceStatusEnumUPDATING
	case fm.DeviceStatus_DEVICE_STATUS_REBOOT_REQUIRED:
		return sqlc.DeviceStatusEnumREBOOTREQUIRED
	default:
		return sqlc.DeviceStatusEnumUNKNOWN
	}
}

// ProtoPairingStatusToSQL converts protobuf PairingStatus enum to sqlc DevicePairingPairingStatus
// Exported helper for use across packages (e.g., command service)
func ProtoPairingStatusToSQL(status fm.PairingStatus) sqlc.PairingStatusEnum {
	switch status {
	case fm.PairingStatus_PAIRING_STATUS_UNSPECIFIED:
		return sqlc.PairingStatusEnumUNPAIRED
	case fm.PairingStatus_PAIRING_STATUS_PAIRED:
		return sqlc.PairingStatusEnumPAIRED
	case fm.PairingStatus_PAIRING_STATUS_UNPAIRED:
		return sqlc.PairingStatusEnumUNPAIRED
	case fm.PairingStatus_PAIRING_STATUS_AUTHENTICATION_NEEDED:
		return sqlc.PairingStatusEnumAUTHENTICATIONNEEDED
	case fm.PairingStatus_PAIRING_STATUS_DEFAULT_PASSWORD:
		return sqlc.PairingStatusEnumDEFAULTPASSWORD
	case fm.PairingStatus_PAIRING_STATUS_PENDING:
		return sqlc.PairingStatusEnumPENDING
	case fm.PairingStatus_PAIRING_STATUS_FAILED:
		return sqlc.PairingStatusEnumFAILED
	default:
		return sqlc.PairingStatusEnumUNPAIRED
	}
}

func (s *SQLDeviceStore) GetDeviceStatusForDeviceIdentifiers(ctx context.Context, deviceIdentifiers []models.DeviceIdentifier) (map[models.DeviceIdentifier]minermodels.MinerStatus, error) {
	statusMap := make(map[models.DeviceIdentifier]minermodels.MinerStatus)

	if len(deviceIdentifiers) == 0 {
		return statusMap, nil
	}

	// Convert identifiers to string slice for the query
	ids := make([]string, len(deviceIdentifiers))
	for i, id := range deviceIdentifiers {
		ids[i] = id.String()
	}

	statuses, err := s.getQueries(ctx).GetDeviceStatusForDeviceIdentifiers(ctx, ids)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get device statuses: %v", err)
	}

	for _, status := range statuses {
		deviceID := models.DeviceIdentifier(status.DeviceIdentifier)
		minerStatus := toMinerStatus(status.Status)
		statusMap[deviceID] = minerStatus
	}

	return statusMap, nil
}

// GetOfflineDevices retrieves a list of offline devices that need IP scanning
func (s *SQLDeviceStore) GetOfflineDevices(ctx context.Context, limit int) ([]stores.OfflineDeviceInfo, error) {
	const minLimit = 1
	// Validate limit parameter
	if limit < minLimit {
		return nil, fmt.Errorf("limit must be at least %d, got %d", minLimit, limit)
	}
	// Ensure limit is within valid int32 range to prevent overflow
	if limit > math.MaxInt32 {
		limit = math.MaxInt32
	}

	rows, err := s.getQueries(ctx).GetOfflineDevices(ctx, int32(limit)) // #nosec G115 -- overflow check above using math.MaxInt32
	if err != nil {
		return nil, fmt.Errorf("failed to get offline devices: %w", err)
	}

	offlineDevices := make([]stores.OfflineDeviceInfo, 0, len(rows))
	for _, row := range rows {
		device := stores.OfflineDeviceInfo{
			DeviceID:                   row.ID,
			DeviceIdentifier:           row.DeviceIdentifier,
			MacAddress:                 row.MacAddress,
			DriverName:                 row.DriverName,
			OrgID:                      row.OrgID,
			DiscoveredDeviceIdentifier: row.DiscoveredDeviceIdentifier,
			LastKnownIP:                row.IpAddress,
			LastKnownPort:              row.Port,
			LastKnownURLScheme:         row.UrlScheme,
		}

		offlineDevices = append(offlineDevices, device)
	}

	return offlineDevices, nil
}

func (s *SQLDeviceStore) GetOfflineFleetNodeDevices(ctx context.Context) ([]stores.FleetNodeRecoveryTarget, error) {
	rows, err := s.getQueries(ctx).GetOfflineFleetNodeDevices(ctx)
	if err != nil {
		return nil, fmt.Errorf("get offline Fleet Node devices: %w", err)
	}
	targets := make([]stores.FleetNodeRecoveryTarget, 0, len(rows))
	for _, row := range rows {
		targets = append(targets, stores.FleetNodeRecoveryTarget{
			RPCPort: row.RpcPort, RPCTLS: row.RpcTls, DeviceClass: row.DeviceClass,
			FleetNodeID: row.FleetNodeID, DeviceIdentifier: row.DeviceIdentifier,
			OrgID: row.OrgID, SerialNumber: row.SerialNumber.String, MacAddress: row.MacAddress,
			DriverName: row.DriverName, LastKnownIP: row.IpAddress, LastKnownPort: row.Port,
			LastKnownScheme: row.UrlScheme, CredentialUsername: decodeFleetNodeCredential(row.UsernameEnc),
			CredentialPassword: decodeFleetNodeCredential(row.PasswordEnc),
		})
	}
	return targets, nil
}

func (s *SQLDeviceStore) ApplyFleetNodeRecoveredEndpoint(ctx context.Context, target stores.FleetNodeRecoveryTarget, ipAddress, port, urlScheme string) (bool, error) {
	return db.WithTransaction(ctx, s.conn.DB, func(q sqlc.Querier) (bool, error) {
		// Hold node identity while waiting for the device; do not delay revocation.
		node, err := q.LockFleetNodeIdentityByID(ctx, sqlc.LockFleetNodeIdentityByIDParams{ID: target.FleetNodeID, OrgID: target.OrgID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil || node.EnrollmentStatus != string(enrollment.FleetNodeStatusConfirmed) {
			return false, err
		}
		locked, err := q.LockDeviceByIdentifier(ctx, sqlc.LockDeviceByIdentifierParams{
			DeviceIdentifier: target.DeviceIdentifier,
			OrgID:            target.OrgID,
		})
		if err != nil || len(locked) == 0 {
			return false, err
		}
		// Enrollment may have been revoked during the device wait. Serialize the
		// final check with revocation only after the device is available.
		recheckedNode, err := q.LockFleetNodeByID(ctx, sqlc.LockFleetNodeByIDParams{ID: target.FleetNodeID, OrgID: target.OrgID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil || recheckedNode.EnrollmentStatus != string(enrollment.FleetNodeStatusConfirmed) {
			return false, err
		}
		_, err = q.ApplyFleetNodeRecoveredEndpoint(ctx, sqlc.ApplyFleetNodeRecoveredEndpointParams{
			IpAddress: ipAddress, Port: port, UrlScheme: urlScheme,
			DeviceIdentifier: target.DeviceIdentifier, OrgID: target.OrgID, SerialNumber: sql.NullString{String: target.SerialNumber, Valid: true},
			MacAddress: target.MacAddress, FleetNodeID: target.FleetNodeID,
			ExpectedIpAddress: target.LastKnownIP, ExpectedPort: target.LastKnownPort, ExpectedUrlScheme: target.LastKnownScheme,
			ExpectedRpcPort: target.RPCPort, ExpectedRpcTls: target.RPCTLS,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
}

func (s *SQLDeviceStore) ApplyFleetNodeRecoveryAuthenticationNeeded(ctx context.Context, target stores.FleetNodeRecoveryTarget, ipAddress, port, urlScheme string) (bool, error) {
	return db.WithTransaction(ctx, s.conn.DB, func(q sqlc.Querier) (bool, error) {
		// Hold node identity while waiting for the device; do not delay revocation.
		node, err := q.LockFleetNodeIdentityByID(ctx, sqlc.LockFleetNodeIdentityByIDParams{ID: target.FleetNodeID, OrgID: target.OrgID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil || node.EnrollmentStatus != string(enrollment.FleetNodeStatusConfirmed) {
			return false, err
		}
		locked, err := q.LockDeviceByIdentifier(ctx, sqlc.LockDeviceByIdentifierParams{
			DeviceIdentifier: target.DeviceIdentifier,
			OrgID:            target.OrgID,
		})
		if err != nil || len(locked) == 0 {
			return false, err
		}
		// Enrollment may have been revoked during the device wait. Serialize the
		// final check with revocation only after the device is available.
		recheckedNode, err := q.LockFleetNodeByID(ctx, sqlc.LockFleetNodeByIDParams{ID: target.FleetNodeID, OrgID: target.OrgID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil || recheckedNode.EnrollmentStatus != string(enrollment.FleetNodeStatusConfirmed) {
			return false, err
		}
		_, err = q.ApplyFleetNodeRecoveryAuthenticationNeeded(ctx, sqlc.ApplyFleetNodeRecoveryAuthenticationNeededParams{
			IpAddress:         ipAddress,
			Port:              port,
			UrlScheme:         urlScheme,
			DeviceIdentifier:  target.DeviceIdentifier,
			OrgID:             target.OrgID,
			SerialNumber:      sql.NullString{String: target.SerialNumber, Valid: true},
			MacAddress:        target.MacAddress,
			FleetNodeID:       target.FleetNodeID,
			ExpectedIpAddress: target.LastKnownIP,
			ExpectedPort:      target.LastKnownPort,
			ExpectedUrlScheme: target.LastKnownScheme,
			ExpectedRpcPort:   target.RPCPort, ExpectedRpcTls: target.RPCTLS,
			CredentialUsernameEnc: base64.StdEncoding.EncodeToString(target.CredentialUsername),
			CredentialPasswordEnc: base64.StdEncoding.EncodeToString(target.CredentialPassword),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
}

func decodeFleetNodeCredential(value sql.NullString) []byte {
	if !value.Valid {
		return nil
	}
	decoded, err := base64.StdEncoding.DecodeString(value.String)
	if err != nil || !credentialblob.IsValid(decoded) {
		return nil
	}
	return decoded
}

// GetKnownSubnets retrieves unique subnets inferred from paired devices' last known IP addresses.
func (s *SQLDeviceStore) GetKnownSubnets(ctx context.Context, orgID int64, maskBits int, isIPv4 bool) ([]string, error) {
	maxBits := 128
	if isIPv4 {
		maxBits = 32
	}
	if maskBits < 0 || maskBits > maxBits {
		return nil, fmt.Errorf("maskBits must be between 0 and %d for %s, got %d",
			maxBits, map[bool]string{true: "IPv4", false: "IPv6"}[isIPv4], maskBits)
	}

	rows, err := s.getQueries(ctx).GetKnownSubnets(ctx, sqlc.GetKnownSubnetsParams{
		OrgID:    orgID,
		MaskBits: int32(maskBits), // #nosec G115 -- validated above to fit within int32 range
		IsIpv4:   isIPv4,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get known subnets: %w", err)
	}

	return rows, nil
}

// ListMinerStateSnapshots retrieves both paired and unpaired devices using a query builder.
// Supports sorted pagination using keyset pagination with cursor encoding.
func (s *SQLDeviceStore) ListMinerStateSnapshots(ctx context.Context, orgID int64, cursor string, pageSize int32, filter *stores.MinerFilter, sortConfig *stores.SortConfig) ([]sqlc.ListMinerStateSnapshotsRow, string, int64, error) {
	// Decode cursor - sorted cursor format
	decodedCursor, err := decodeSortedCursor(cursor, sortConfig)
	if err != nil {
		return nil, "", 0, err
	}

	// Build filter parameters
	fp := buildMinerFilterParams(filter)

	// Execute query with filters and sorting
	rows, err := s.executeListQuery(ctx, orgID, decodedCursor, pageSize, fp, sortConfig)
	if err != nil {
		return nil, "", 0, err
	}

	// Process results
	hasMore := len(rows) > int(pageSize)
	if hasMore {
		rows = rows[:pageSize]
	}

	// Build next cursor - sorted cursor encoding
	var nextCursor string
	if hasMore && len(rows) > 0 {
		lastRow := rows[len(rows)-1]
		sortField := stores.SortFieldUnspecified
		sortDir := stores.SortDirectionUnspecified
		if sortConfig != nil {
			sortField = sortConfig.Field
			sortDir = sortConfig.Direction
		}
		nextCursor = encodeSortedCursor(&sortedCursor{
			SortField:     sortField,
			SortDirection: sortDir,
			SortValue:     extractSortValueForCursorFromRow(lastRow, sortConfig),
			CursorID:      lastRow.CursorID,
		})
	}

	// The total must route the same way as the rows above it, or it describes a
	// wider set than what was listed.
	var total int64
	if fp.requiresDynamicQuery() {
		total, err = s.executeCountQuery(ctx, orgID, fp)
		if err != nil {
			return nil, "", 0, err
		}
	} else {
		total, err = s.getQueries(ctx).GetTotalMinerStateSnapshots(ctx, sqlc.GetTotalMinerStateSnapshotsParams{
			OrgID:                     orgID,
			StatusFilter:              fp.statusFilter,
			StatusValues:              fp.statusValues,
			ModelFilter:               fp.modelFilter,
			ModelValues:               fp.modelValues,
			PairingStatusFilter:       fp.pairingStatusFilter,
			PairingStatusValues:       fp.pairingStatusValues,
			NeedsAttentionFilter:      sql.NullBool{Bool: fp.needsAttentionFilter, Valid: fp.needsAttentionFilter},
			IncludeNullStatusFilter:   sql.NullBool{Bool: fp.includeNullStatus, Valid: fp.includeNullStatus},
			ErrorComponentTypesFilter: fp.errorComponentTypesFilter,
			ErrorComponentTypeValues:  fp.errorComponentTypeValues,
			GroupIdsFilter:            fp.groupIDsFilter,
			GroupIDValues:             fp.groupIDValues,
			RackIdsFilter:             fp.rackIDsFilter,
			RackIDValues:              fp.rackIDValues,
			FirmwareVersionsFilter:    fp.firmwareVersionsFilter,
			FirmwareVersionValues:     fp.firmwareVersionValues,
		})
		if err != nil {
			return nil, "", 0, fleeterror.NewInternalErrorf("failed to get total count: %w", err)
		}
	}

	// Convert to SQLC row type for return
	result := make([]sqlc.ListMinerStateSnapshotsRow, len(rows))
	for i, row := range rows {
		result[i] = row.ListMinerStateSnapshotsRow
	}

	return result, nextCursor, total, nil
}

// minerStateRow extends the SQLC row with optional telemetry sort value.
type minerStateRow struct {
	sqlc.ListMinerStateSnapshotsRow
	SortValue sql.NullFloat64
}

// executeListQuery builds and executes the miner list query with all filters and sorting.
func (s *SQLDeviceStore) executeListQuery(ctx context.Context, orgID int64, cursor *sortedCursor, pageSize int32, fp minerFilterParams, sortConfig *stores.SortConfig) ([]minerStateRow, error) {
	query, args := s.buildListQuerySQL(orgID, cursor, pageSize, fp, sortConfig)

	sqlRows, err := s.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to list miner state snapshots: %w", err)
	}
	defer sqlRows.Close()

	rows := make([]minerStateRow, 0, pageSize+1)
	for sqlRows.Next() {
		var row minerStateRow
		err = sqlRows.Scan(
			&row.DeviceIdentifier,
			&row.MacAddress,
			&row.SerialNumber,
			&row.Model,
			&row.Manufacturer,
			&row.FirmwareVersion,
			&row.WorkerName,
			&row.DeviceStatus,
			&row.StatusTimestamp,
			&row.StatusDetails,
			&row.IpAddress,
			&row.Port,
			&row.UrlScheme,
			&row.PairingStatus,
			&row.CursorID,
			&row.DeviceID,
			&row.DriverName,
			&row.DeviceClass,
			&row.CustomName,
			&row.SiteID,
			&row.SiteLabel,
			&row.BuildingID,
			&row.BuildingLabel,
			&row.FleetNodeUnavailable,
			&row.EmbeddedWebViewAvailable,
			&row.FleetNodeID,
			&row.SortValue,
		)
		if err != nil {
			return nil, fleeterror.NewInternalErrorf("failed to list miner state snapshots: %w", err)
		}
		rows = append(rows, row)
	}

	if err := sqlRows.Err(); err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to list miner state snapshots: %w", err)
	}

	return rows, nil
}

// executeStateCountsQuery returns miner state counts using the dynamic filter
// builder. This path is required for filters that the static sqlc query cannot
// express (numeric telemetry ranges, CIDR membership).
func (s *SQLDeviceStore) executeStateCountsQuery(ctx context.Context, orgID int64, fp minerFilterParams) (*tm.MinerStateCounts, error) {
	query, args := s.buildStateCountsQuerySQL(orgID, fp)

	var offlineCount, sleepingCount, brokenCount, hashingCount int64
	if err := s.conn.QueryRowContext(ctx, query, args...).Scan(&offlineCount, &sleepingCount, &brokenCount, &hashingCount); err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to count miners by state: %v", err)
	}

	return &tm.MinerStateCounts{
		HashingCount:  int32(hashingCount),  //nolint:gosec // Miner counts bounded by fleet size (<millions)
		BrokenCount:   int32(brokenCount),   //nolint:gosec // Miner counts bounded by fleet size (<millions)
		OfflineCount:  int32(offlineCount),  //nolint:gosec // Miner counts bounded by fleet size (<millions)
		SleepingCount: int32(sleepingCount), //nolint:gosec // Miner counts bounded by fleet size (<millions)
	}, nil
}

// executeCountQuery returns the total count of miners matching fp by running
// the dynamic builder. Used when filter shape can't be expressed in the static
// sqlc count query (numeric ranges, CIDR membership).
func (s *SQLDeviceStore) executeCountQuery(ctx context.Context, orgID int64, fp minerFilterParams) (int64, error) {
	query, args := s.buildCountQuerySQL(orgID, fp)
	var total int64
	if err := s.conn.QueryRowContext(ctx, query, args...).Scan(&total); err != nil {
		return 0, fleeterror.NewInternalErrorf("failed to get total count: %w", err)
	}
	return total, nil
}

// buildCountQuerySQL mirrors buildListQuerySQL's WHERE/JOIN composition but
// projects COUNT(*) and skips ordering/pagination.
func (s *SQLDeviceStore) buildCountQuerySQL(orgID int64, fp minerFilterParams) (string, []any) {
	var sb strings.Builder
	args := []any{orgID}
	argNum := 2

	filterNeedsTelemetry := len(fp.numericRanges) > 0
	appendTelemetryCTEPrefix(&sb, filterNeedsTelemetry, "NULL", false)

	sb.WriteString(`SELECT COUNT(*)` + minerFromJoins)
	if filterNeedsTelemetry {
		sb.WriteString(" " + minerTelemetryInnerJoin)
	}
	sb.WriteString(minerWhereClause)

	args, _ = appendFilterSQL(&sb, args, argNum, orgID, fp)

	return sb.String(), args
}

// buildStateCountsQuerySQL mirrors CountMinersByState's bucket logic while
// routing predicate composition through appendFilterSQL so numeric/CIDR filters
// stay aligned with the filtered list response.
func (s *SQLDeviceStore) buildStateCountsQuerySQL(orgID int64, fp minerFilterParams) (string, []any) {
	var sb strings.Builder
	args := []any{orgID}
	argNum := 2

	filterNeedsTelemetry := len(fp.numericRanges) > 0
	appendTelemetryCTEPrefix(&sb, filterNeedsTelemetry, "NULL", true)

	sb.WriteString(`open_errors AS (
    SELECT DISTINCT device_id
    FROM errors
    WHERE errors.org_id = $1
      AND errors.closed_at IS NULL
      AND errors.severity IN (1, 2, 3, 4)
)
SELECT
    COALESCE(SUM(CASE
        WHEN filtered.status = 'OFFLINE'
             OR (filtered.status IS NULL AND filtered.pairing_status NOT IN ('AUTHENTICATION_NEEDED'))
        THEN 1 ELSE 0
    END), 0)::bigint AS offline_count,
    COALESCE(SUM(CASE
        WHEN filtered.status IN ('MAINTENANCE', 'INACTIVE')
             AND filtered.pairing_status NOT IN ('AUTHENTICATION_NEEDED')
        THEN 1 ELSE 0
    END), 0)::bigint AS sleeping_count,
    COALESCE(SUM(CASE
        WHEN filtered.status IS DISTINCT FROM 'OFFLINE'
             AND NOT (filtered.status IS NULL AND filtered.pairing_status NOT IN ('AUTHENTICATION_NEEDED'))
             AND NOT (filtered.status IN ('MAINTENANCE', 'INACTIVE') AND filtered.pairing_status NOT IN ('AUTHENTICATION_NEEDED'))
             AND (filtered.status IN ('ERROR', 'NEEDS_MINING_POOL', 'UPDATING', 'REBOOT_REQUIRED')
                  OR filtered.pairing_status IN ('AUTHENTICATION_NEEDED')
                  OR filtered.has_open_error)
        THEN 1 ELSE 0
    END), 0)::bigint AS broken_count,
    COALESCE(SUM(CASE
        WHEN filtered.status = 'ACTIVE'
             AND filtered.pairing_status NOT IN ('AUTHENTICATION_NEEDED')
             AND NOT filtered.has_open_error
        THEN 1 ELSE 0
    END), 0)::bigint AS hashing_count
FROM (
    SELECT
		effective_status.status,
        device_pairing.pairing_status,
        open_errors.device_id IS NOT NULL AS has_open_error`)
	sb.WriteString(minerFromJoins)
	if filterNeedsTelemetry {
		sb.WriteString(" " + minerTelemetryInnerJoin)
	}
	sb.WriteString(`
LEFT JOIN open_errors ON device.id = open_errors.device_id`)
	sb.WriteString(minerWhereClause)
	sb.WriteString(`
    AND ` + actionablePairingStatusesExpr("device_pairing"))

	args, _ = appendFilterSQL(&sb, args, argNum, orgID, fp)
	sb.WriteString(`
) filtered`)

	return sb.String(), args
}

// buildListQuerySQL builds the SQL query for listing miners with filters and sorting.
func (s *SQLDeviceStore) buildListQuerySQL(orgID int64, cursor *sortedCursor, pageSize int32, fp minerFilterParams, sortConfig *stores.SortConfig) (string, []any) {
	var sb strings.Builder
	args := []any{orgID}
	argNum := 2

	isTelemetrySort := sortConfig != nil && sortConfig.IsTelemetrySort()
	filterNeedsTelemetry := len(fp.numericRanges) > 0
	needsCTE := isTelemetrySort || filterNeedsTelemetry

	if needsCTE {
		metricExpr := "NULL"
		if isTelemetrySort {
			metricExpr = getTelemetryMetricExpression(sortConfig.Field)
		}
		fmt.Fprintf(&sb, latestMetricsCTE+" ", metricExpr)
	}

	// Base query with appropriate sort column. When the CTE is built we always
	// route through the WithSortValue variant so the column count stays stable.
	switch {
	case isTelemetrySort:
		sb.WriteString(minerBaseQueryWithSortValue("latest_metrics.sort_value"))
	case filterNeedsTelemetry:
		sb.WriteString(minerBaseQueryWithSortValue("NULL::float8"))
	default:
		sb.WriteString(minerBaseQuery)
	}
	if needsCTE {
		if filterNeedsTelemetry {
			sb.WriteString(" " + minerTelemetryInnerJoin)
		} else {
			sb.WriteString(" " + minerTelemetryJoin)
		}
		sb.WriteString(minerWhereClause)
	}

	// Keyset pagination condition
	keysetSQL, keysetArgs := buildKeysetSQL(cursor, sortConfig, argNum)
	if keysetSQL != "" {
		sb.WriteString(" " + keysetSQL)
		args = append(args, keysetArgs...)
		argNum += len(keysetArgs)
	}

	// Apply filters
	args, argNum = appendFilterSQL(&sb, args, argNum, orgID, fp)

	// ORDER BY and LIMIT
	sb.WriteString(" " + buildSortOrderClause(sortConfig))
	fmt.Fprintf(&sb, " LIMIT $%d", argNum)
	args = append(args, pageSize+1)

	return sb.String(), args
}

// AllDevicesBelongToOrg returns true if all provided device identifiers belong to the specified organization.
// Used for authorization checks - returns false if any device is not owned by the org.
func (s *SQLDeviceStore) AllDevicesBelongToOrg(ctx context.Context, deviceIdentifiers []string, orgID int64) (bool, error) {
	if len(deviceIdentifiers) == 0 {
		return true, nil
	}

	return s.getQueries(ctx).AllDevicesBelongToOrg(ctx, sqlc.AllDevicesBelongToOrgParams{
		ExpectedCount:     len(deviceIdentifiers),
		DeviceIdentifiers: deviceIdentifiers,
		OrgID:             orgID,
	})
}

// FilterDeviceIdentifiersByOrg returns the provided identifiers that are live
// devices in the org, in input order. Identifiers owned by another org are
// omitted exactly like unknown ones.
func (s *SQLDeviceStore) FilterDeviceIdentifiersByOrg(ctx context.Context, deviceIdentifiers []string, orgID int64) ([]string, error) {
	if len(deviceIdentifiers) == 0 {
		return []string{}, nil
	}

	rows, err := s.getQueries(ctx).GetOrgDeviceIDsWithIdentifiers(ctx, sqlc.GetOrgDeviceIDsWithIdentifiersParams{
		DeviceIdentifiers: deviceIdentifiers,
		OrgID:             orgID,
	})
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to filter device identifiers for org %d: %v", orgID, err)
	}
	owned := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		owned[row.DeviceIdentifier] = struct{}{}
	}
	filtered := make([]string, 0, len(rows))
	for _, identifier := range deviceIdentifiers {
		if _, ok := owned[identifier]; ok {
			filtered = append(filtered, identifier)
			delete(owned, identifier)
		}
	}
	return filtered, nil
}

// SoftDeleteDevices verifies ownership and soft-deletes devices and their associated
// discovered_device records in a single transaction to prevent TOCTOU races.
// Returns a Forbidden error if any device does not belong to the specified org.
func (s *SQLDeviceStore) SoftDeleteDevices(ctx context.Context, deviceIdentifiers []string, orgID int64) (int64, error) {
	if len(deviceIdentifiers) == 0 {
		return 0, nil
	}

	deletedCount, err := db.WithTransactionTimeout(ctx, s.conn.DB, runtimepolicy.CommandTransactionBound, func(q sqlc.Querier) (int64, error) {
		allBelong, err := q.AllDevicesBelongToOrg(ctx, sqlc.AllDevicesBelongToOrgParams{
			ExpectedCount:     len(deviceIdentifiers),
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		})
		if err != nil {
			return 0, fleeterror.NewInternalErrorf("failed to validate device ownership: %v", err)
		}
		if !allBelong {
			return 0, fleeterror.NewForbiddenError("access denied to one or more requested devices")
		}

		if err := devicewrite.PrepareDeletion(ctx, q, orgID, deviceIdentifiers); err != nil {
			return 0, err
		}

		if _, err := q.DeleteMinerCredentialsForDeviceIdentifiers(ctx, sqlc.DeleteMinerCredentialsForDeviceIdentifiersParams{
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		}); err != nil {
			return 0, fleeterror.NewInternalErrorf("failed to delete miner credentials: %w", err)
		}

		if _, err := q.DeleteFleetNodeDevicePairings(ctx, sqlc.DeleteFleetNodeDevicePairingsParams{
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		}); err != nil {
			return 0, fleeterror.NewInternalErrorf("failed to delete fleet node device pairings: %w", err)
		}

		count, err := q.SoftDeleteDevices(ctx, sqlc.SoftDeleteDevicesParams{
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		})
		if err != nil {
			return 0, fleeterror.NewInternalErrorf("failed to soft-delete devices: %v", err)
		}

		if err := q.RetirePoolConfigurationEquipmentAssignments(ctx, sqlc.RetirePoolConfigurationEquipmentAssignmentsParams{OrganizationID: orgID, DeviceIdentifiers: deviceIdentifiers}); err != nil {
			return 0, fleeterror.NewInternalErrorf("failed to retire deleted devices' pool assignments: %w", err)
		}

		err = q.SoftDeleteDiscoveredDevicesForDeletedDevices(ctx, sqlc.SoftDeleteDiscoveredDevicesForDeletedDevicesParams{
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		})
		if err != nil {
			return 0, fleeterror.NewInternalErrorf("failed to soft-delete discovered devices: %v", err)
		}

		return count, nil
	})
	if err != nil {
		return 0, err
	}

	return deletedCount, nil
}

// GetDeviceIdentifiersByOrgWithFilter returns device identifiers filtered by optional
// pairing status, device status, model, search, and error component types. Uses appendFilterSQL
// (the same dynamic filter logic as the list view) to ensure semantic parity — particularly
// for the "needs attention" status filter that includes devices with open actionable errors.
// If no pairing status filter is specified, defaults to PAIRED for backward compatibility.
func (s *SQLDeviceStore) GetDeviceIdentifiersByOrgWithFilter(ctx context.Context, orgID int64, filter *stores.MinerFilter) ([]string, error) {
	fp := buildMinerFilterParams(filter)

	// Default to PAIRED if no pairing status filter specified (backward compatibility)
	if !fp.pairingStatusFilter.Valid {
		fp.pairingStatusFilter = sql.NullString{Valid: true}
		fp.pairingStatusValues = []string{"PAIRED"}
	}

	query, args := buildDeviceIdentifiersByOrgWithFilterQuerySQL(orgID, fp)

	rows, err := s.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get filtered device identifiers for org %d: %v", orgID, err)
	}
	defer rows.Close()

	var identifiers []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fleeterror.NewInternalErrorf("failed to scan device identifier: %v", err)
		}
		identifiers = append(identifiers, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to iterate device identifiers: %v", err)
	}

	return identifiers, nil
}

func buildDeviceIdentifiersByOrgWithFilterQuerySQL(orgID int64, fp minerFilterParams) (string, []any) {
	var sb strings.Builder
	args := []any{orgID}
	argNum := 2
	filterNeedsTelemetry := len(fp.numericRanges) > 0

	appendTelemetryCTEPrefix(&sb, filterNeedsTelemetry, "NULL", false)
	sb.WriteString(`SELECT device.device_identifier
FROM device
JOIN discovered_device ON device.discovered_device_id = discovered_device.id
JOIN device_pairing ON device.id = device_pairing.device_id
LEFT JOIN device_status ON device.id = device_status.device_id`)
	if fp.statusFilter.Valid || filterNeedsTelemetry {
		sb.WriteString(`
LEFT JOIN fleet_node_device fleet_node_assignment ON fleet_node_assignment.device_id = device.id
    AND fleet_node_assignment.org_id = device.org_id
LEFT JOIN fleet_node_live assigned_fleet_node ON assigned_fleet_node.id = fleet_node_assignment.fleet_node_id
    AND assigned_fleet_node.org_id = fleet_node_assignment.org_id
LEFT JOIN LATERAL (SELECT ` + effectiveDeviceStatusExpr + ` AS status) effective_status ON TRUE`)
	}
	if filterNeedsTelemetry {
		sb.WriteString(" " + minerTelemetryInnerJoin)
	}
	sb.WriteString(`
WHERE device.deleted_at IS NULL
    AND device.org_id = $1
    AND discovered_device.is_active = TRUE
    AND discovered_device.deleted_at IS NULL`)
	if !fp.includeContainers {
		sb.WriteString(" AND discovered_device.device_class <> 2")
	}

	args, argNum = appendFilterSQL(&sb, args, argNum, orgID, fp)
	// Limit bounds the result at the SQL level so callers using this for
	// fail-fast over-cap detection (the stats RPCs) don't materialize the
	// entire fleet just to discard most of it.
	if fp.limit > 0 {
		fmt.Fprintf(&sb, " LIMIT $%d", argNum)
		args = append(args, fp.limit)
	}
	return sb.String(), args
}

func appendTelemetryCTEPrefix(sb *strings.Builder, includeLatestMetrics bool, metricExpr string, keepWithOpen bool) {
	switch {
	case includeLatestMetrics && keepWithOpen:
		fmt.Fprintf(sb, latestMetricsCTE+", ", metricExpr)
	case includeLatestMetrics:
		fmt.Fprintf(sb, latestMetricsCTE+" ", metricExpr)
	case keepWithOpen:
		sb.WriteString("WITH ")
	}
}

// GetMinerStateCountsByCollections returns miner state counts grouped by collection ID.
// Bucket logic (offline/sleeping/broken/hashing) mirrors CountMinersByState in
// server/sqlc/queries/device.sql — see that query's header comment for priority rules.
func (s *SQLDeviceStore) GetMinerStateCountsByCollections(ctx context.Context, orgID int64, collectionIDs []int64) (map[int64]stores.MinerStateCounts, error) {
	if len(collectionIDs) == 0 {
		return make(map[int64]stores.MinerStateCounts), nil
	}

	query := fmt.Sprintf(`SELECT dcm.device_set_id,
    -- Offline
    COALESCE(SUM(CASE
        WHEN effective_status.status = 'OFFLINE'
             OR (effective_status.status IS NULL AND dp.pairing_status NOT IN ('AUTHENTICATION_NEEDED'))
        THEN 1 ELSE 0
    END), 0)::int AS offline_count,
    -- Sleeping
    COALESCE(SUM(CASE
        WHEN effective_status.status IN ('MAINTENANCE', 'INACTIVE')
             AND dp.pairing_status NOT IN ('AUTHENTICATION_NEEDED')
        THEN 1 ELSE 0
    END), 0)::int AS sleeping_count,
    -- Broken
    COALESCE(SUM(CASE
        WHEN effective_status.status IS DISTINCT FROM 'OFFLINE'
             AND NOT (effective_status.status IS NULL AND dp.pairing_status NOT IN ('AUTHENTICATION_NEEDED'))
             AND NOT (effective_status.status IN ('MAINTENANCE', 'INACTIVE') AND dp.pairing_status NOT IN ('AUTHENTICATION_NEEDED'))
             AND (effective_status.status IN ('ERROR', 'NEEDS_MINING_POOL', 'UPDATING', 'REBOOT_REQUIRED')
                  OR dp.pairing_status IN ('AUTHENTICATION_NEEDED')
                  OR open_errors.device_id IS NOT NULL)
        THEN 1 ELSE 0
    END), 0)::int AS broken_count,
    -- Hashing
    COALESCE(SUM(CASE
        WHEN effective_status.status = 'ACTIVE'
             AND dp.pairing_status NOT IN ('AUTHENTICATION_NEEDED')
             AND open_errors.device_id IS NULL
        THEN 1 ELSE 0
    END), 0)::int AS hashing_count
FROM device_set_membership dcm
JOIN device_set dc ON dcm.device_set_id = dc.id
JOIN device d ON dcm.device_id = d.id
JOIN discovered_device dd ON d.discovered_device_id = dd.id
JOIN device_pairing dp ON d.id = dp.device_id
LEFT JOIN device_status ON d.id = device_status.device_id
LEFT JOIN fleet_node_device fleet_node_assignment ON fleet_node_assignment.device_id = d.id
    AND fleet_node_assignment.org_id = d.org_id
LEFT JOIN fleet_node_live assigned_fleet_node ON assigned_fleet_node.id = fleet_node_assignment.fleet_node_id
    AND assigned_fleet_node.org_id = fleet_node_assignment.org_id
LEFT JOIN LATERAL (SELECT `+effectiveDeviceStatusExpr+` AS status) effective_status ON TRUE
-- Open actionable errors (severity 1-4; excludes UNSPECIFIED=0)
LEFT JOIN (
    SELECT DISTINCT device_id
    FROM errors
    WHERE errors.org_id = $1
      AND errors.closed_at IS NULL
      AND %s
) open_errors ON d.id = open_errors.device_id
WHERE dcm.device_set_id = ANY($2::bigint[])
  AND dcm.org_id = $1
  AND dc.deleted_at IS NULL
  AND d.deleted_at IS NULL
  AND dd.deleted_at IS NULL
  AND dd.is_active = TRUE
  AND `+actionablePairingStatusesExpr("dp")+`
GROUP BY dcm.device_set_id`, actionableErrorSeveritiesExpr("errors"))

	rows, err := s.conn.QueryContext(ctx, query, orgID, pq.Array(collectionIDs))
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to count miner states by collections: %v", err)
	}
	defer rows.Close()

	result := make(map[int64]stores.MinerStateCounts)
	for rows.Next() {
		var collectionID int64
		var counts stores.MinerStateCounts
		if err := rows.Scan(&collectionID, &counts.OfflineCount, &counts.SleepingCount, &counts.BrokenCount, &counts.HashingCount); err != nil {
			return nil, fleeterror.NewInternalErrorf("failed to scan miner state counts: %v", err)
		}
		result[collectionID] = counts
	}
	if err := rows.Err(); err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to iterate miner state counts: %v", err)
	}

	return result, nil
}

// GetMinerStateCountsByDeviceIDs sums fleet-health buckets across a
// flat device-identifier list. Same bucket priority rules as
// GetMinerStateCountsByCollections, but with no device_set_membership
// join so site-direct (un-racked) devices are included. Implemented as
// a sqlc query (see device.sql) so DB access stays on the prepared-
// statement path required by AGENTS.md §7.
func (s *SQLDeviceStore) GetMinerStateCountsByDeviceIDs(ctx context.Context, orgID int64, deviceIdentifiers []string) (stores.MinerStateCounts, error) {
	if len(deviceIdentifiers) == 0 {
		return stores.MinerStateCounts{}, nil
	}
	row, err := s.getQueries(ctx).GetMinerStateCountsByDeviceIDs(ctx, sqlc.GetMinerStateCountsByDeviceIDsParams{
		OrgID:             orgID,
		DeviceIdentifiers: deviceIdentifiers,
	})
	if err != nil {
		return stores.MinerStateCounts{}, fleeterror.NewInternalErrorf("failed to get miner state counts by device ids: %v", err)
	}
	return stores.MinerStateCounts{
		OfflineCount:  row.OfflineCount,
		SleepingCount: row.SleepingCount,
		BrokenCount:   row.BrokenCount,
		HashingCount:  row.HashingCount,
	}, nil
}

func (s *SQLDeviceStore) GetComponentErrorCounts(ctx context.Context, orgID int64, scope stores.ComponentErrorScope) ([]stores.ComponentErrorCount, error) {
	if len(scope.IDs) == 0 {
		return nil, nil
	}

	var sourceSQL string
	switch scope.Kind {
	case stores.ComponentErrorScopeCollections:
		sourceSQL = `SELECT dcm.device_set_id AS scope_id, d.id AS device_id, d.discovered_device_id
FROM device_set_membership dcm
JOIN device_set dc ON dcm.device_set_id = dc.id AND dc.deleted_at IS NULL
JOIN device d ON dcm.device_id = d.id AND d.deleted_at IS NULL
WHERE dcm.device_set_id = ANY($2::bigint[]) AND dcm.org_id = $1`
	case stores.ComponentErrorScopeSites:
		sourceSQL = `SELECT d.site_id AS scope_id, d.id AS device_id, d.discovered_device_id
FROM device d
WHERE d.site_id = ANY($2::bigint[]) AND d.org_id = $1 AND d.deleted_at IS NULL`
	case stores.ComponentErrorScopeBuildings:
		sourceSQL = `SELECT d.building_id AS scope_id, d.id AS device_id, d.discovered_device_id
FROM device d
WHERE d.building_id = ANY($2::bigint[]) AND d.org_id = $1 AND d.deleted_at IS NULL
UNION
SELECT dsr.building_id AS scope_id, d.id AS device_id, d.discovered_device_id
FROM device_set_membership dcm
JOIN device_set ds ON dcm.device_set_id = ds.id AND ds.deleted_at IS NULL
JOIN device_set_rack dsr ON dcm.device_set_id = dsr.device_set_id AND dsr.org_id = $1 AND dsr.building_id = ANY($2::bigint[])
JOIN device d ON dcm.device_id = d.id AND d.deleted_at IS NULL
WHERE dcm.org_id = $1`
	default:
		return nil, fleeterror.NewInternalErrorf("unknown component error scope kind: %d", scope.Kind)
	}

	query := fmt.Sprintf(`WITH scoped_devices AS (
%s
)
SELECT sd.scope_id, e.component_type, COUNT(DISTINCT e.device_id)::int AS device_count
FROM scoped_devices sd
JOIN discovered_device dd ON sd.discovered_device_id = dd.id AND dd.is_active = TRUE
JOIN device_pairing dp ON sd.device_id = dp.device_id
    AND %s
JOIN errors e ON sd.device_id = e.device_id
    AND e.org_id = $1
    AND e.closed_at IS NULL
    AND %s
    AND %s
GROUP BY sd.scope_id, e.component_type`,
		sourceSQL,
		actionablePairingStatusesExpr("dp"),
		actionableErrorSeveritiesExpr("e"),
		actionableErrorComponentTypesExpr("e"),
	)

	rows, err := s.conn.QueryContext(ctx, query, orgID, pq.Array(scope.IDs))
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get component error counts: %v", err)
	}
	defer rows.Close()

	var results []stores.ComponentErrorCount
	for rows.Next() {
		var r stores.ComponentErrorCount
		if err := rows.Scan(&r.ScopeID, &r.ComponentType, &r.DeviceCount); err != nil {
			return nil, fleeterror.NewInternalErrorf("failed to scan component error count: %v", err)
		}
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to iterate component error counts: %v", err)
	}
	return results, nil
}

// UpdateFirmwareVersion writes the firmware version for the device when it
// differs from the stored value.
func (s *SQLDeviceStore) UpdateFirmwareVersion(ctx context.Context, deviceIdentifier models.DeviceIdentifier, firmwareVersion string) error {
	err := s.getQueries(ctx).UpdateDiscoveredDeviceFirmwareVersion(ctx, sqlc.UpdateDiscoveredDeviceFirmwareVersionParams{
		DeviceIdentifier: string(deviceIdentifier),
		FirmwareVersion:  sql.NullString{String: firmwareVersion, Valid: firmwareVersion != ""},
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to update firmware version for device %s: %v", deviceIdentifier, err)
	}
	return nil
}

// InitializeWorkerName preserves saved names even if pairing or import races a rename.
func (s *SQLDeviceStore) InitializeWorkerName(ctx context.Context, orgID int64, deviceIdentifier models.DeviceIdentifier, workerName string) (bool, error) {
	affected, err := s.getQueries(ctx).InitializeDeviceWorkerName(ctx, sqlc.InitializeDeviceWorkerNameParams{
		OrgID:            orgID,
		DeviceIdentifier: string(deviceIdentifier),
		WorkerName:       workerName,
	})
	if err != nil {
		return false, fleeterror.NewInternalErrorf("failed to initialize worker name for device %s: %v", deviceIdentifier, err)
	}
	return affected > 0, nil
}

func (s *SQLDeviceStore) UpdateWorkerName(ctx context.Context, deviceIdentifier models.DeviceIdentifier, workerName string) error {
	affected, err := s.getQueries(ctx).UpdateDeviceWorkerName(ctx, sqlc.UpdateDeviceWorkerNameParams{
		DeviceIdentifier: string(deviceIdentifier),
		WorkerName:       sql.NullString{String: workerName, Valid: workerName != ""},
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to update worker name for device %s: %v", deviceIdentifier, err)
	}
	if affected == 0 {
		return fleeterror.NewNotFoundErrorf("device not found for worker name update with identifier=%s", deviceIdentifier)
	}
	return nil
}

// GetDevicePropertiesForRename fetches device attributes needed for name generation.
func (s *SQLDeviceStore) GetDevicePropertiesForRename(
	ctx context.Context,
	orgID int64,
	deviceIdentifiers []string,
	includeTelemetry bool,
) ([]stores.DeviceRenameProperties, error) {
	if len(deviceIdentifiers) == 0 {
		return nil, nil
	}

	if includeTelemetry {
		rows, err := s.getQueries(ctx).GetDevicePropertiesForRename(ctx, sqlc.GetDevicePropertiesForRenameParams{
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		})
		if err != nil {
			return nil, fleeterror.NewInternalErrorf("failed to get device properties for rename: %v", err)
		}

		result := make([]stores.DeviceRenameProperties, 0, len(rows))
		for _, row := range rows {
			props := stores.DeviceRenameProperties{
				DeviceIdentifier:   row.DeviceIdentifier,
				DiscoveredDeviceID: row.DiscoveredDeviceID,
				CustomName:         row.CustomName,
				MacAddress:         row.MacAddress,
				IPAddress:          row.IpAddress,
			}
			if row.SerialNumber.Valid {
				props.SerialNumber = row.SerialNumber.String
			}
			if row.Model.Valid {
				props.Model = row.Model.String
				props.ModelSortValue = &props.Model
			}
			if row.Manufacturer.Valid {
				props.Manufacturer = row.Manufacturer.String
			}
			if row.FirmwareVersion.Valid {
				props.FirmwareVersion = row.FirmwareVersion.String
				props.FirmwareSortValue = &props.FirmwareVersion
			}
			if row.WorkerName.Valid {
				props.WorkerName = row.WorkerName.String
			}
			if row.WorkerNamePoolSyncStatus.Valid {
				props.WorkerNamePoolSyncStatus = string(row.WorkerNamePoolSyncStatus.WorkerNamePoolSyncStatusEnum)
			}
			if row.HashRateHs.Valid {
				hashrate := row.HashRateHs.Float64
				props.Hashrate = &hashrate
			}
			if row.TempC.Valid {
				temperature := row.TempC.Float64
				props.Temperature = &temperature
			}
			if row.PowerW.Valid {
				power := row.PowerW.Float64
				props.Power = &power
			}
			if row.EfficiencyJh.Valid {
				efficiency := row.EfficiencyJh.Float64
				props.Efficiency = &efficiency
			}
			result = append(result, props)
		}

		return result, nil
	}

	rows, err := s.getQueries(ctx).GetDevicePropertiesForRenameWithoutTelemetry(
		ctx,
		sqlc.GetDevicePropertiesForRenameWithoutTelemetryParams{
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		},
	)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to get device properties for rename: %v", err)
	}

	result := make([]stores.DeviceRenameProperties, 0, len(rows))
	for _, row := range rows {
		props := stores.DeviceRenameProperties{
			DeviceIdentifier:   row.DeviceIdentifier,
			DiscoveredDeviceID: row.DiscoveredDeviceID,
			CustomName:         row.CustomName,
			MacAddress:         row.MacAddress,
			IPAddress:          row.IpAddress,
		}
		if row.SerialNumber.Valid {
			props.SerialNumber = row.SerialNumber.String
		}
		if row.Model.Valid {
			props.Model = row.Model.String
			props.ModelSortValue = &props.Model
		}
		if row.Manufacturer.Valid {
			props.Manufacturer = row.Manufacturer.String
		}
		if row.FirmwareVersion.Valid {
			props.FirmwareVersion = row.FirmwareVersion.String
			props.FirmwareSortValue = &props.FirmwareVersion
		}
		if row.WorkerName.Valid {
			props.WorkerName = row.WorkerName.String
		}
		if row.WorkerNamePoolSyncStatus.Valid {
			props.WorkerNamePoolSyncStatus = string(row.WorkerNamePoolSyncStatus.WorkerNamePoolSyncStatusEnum)
		}
		result = append(result, props)
	}

	return result, nil
}

// UpdateDeviceCustomNames sets the custom_name column on multiple devices atomically.
// The names map is keyed by device_identifier. Device ownership is validated by the
// caller (RenameMiners) before this method is invoked.
//
// The UPDATE reuses any transaction carried by ctx. Without an existing
// transaction, the store opens one so the row-count check can roll back short
// writes (e.g. a concurrent soft-delete between selection and write).
func (s *SQLDeviceStore) UpdateDeviceCustomNames(ctx context.Context, orgID int64, names map[string]string) error {
	if len(names) == 0 {
		return nil
	}

	if txQueries := s.GetTxQueries(ctx); txQueries != nil {
		return updateDeviceCustomNamesWithQueries(ctx, txQueries, orgID, names)
	}
	return db.WithTransactionNoResult(ctx, s.conn.DB, func(q sqlc.Querier) error {
		return updateDeviceCustomNamesWithQueries(ctx, q, orgID, names)
	})
}

func updateDeviceCustomNamesWithQueries(ctx context.Context, q sqlc.Querier, orgID int64, names map[string]string) error {
	identifiers := make([]string, 0, len(names))
	customNames := make([]string, 0, len(names))
	for id, name := range names {
		identifiers = append(identifiers, id)
		customNames = append(customNames, name)
	}

	affected, err := q.UpdateDeviceCustomNames(ctx, sqlc.UpdateDeviceCustomNamesParams{
		OrgID:             orgID,
		DeviceIdentifiers: identifiers,
		CustomNames:       customNames,
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to update device custom names: %v", err)
	}
	if int(affected) != len(names) {
		return fleeterror.NewNotFoundErrorf("one or more devices not found during rename: expected %d updates, got %d", len(names), affected)
	}

	return nil
}

func (s *SQLDeviceStore) GetPairedDeviceByMACAddress(ctx context.Context, macAddress string, orgID int64, excludeDeviceIdentifier string) (*stores.PairedDeviceInfo, error) {
	normalizedMAC := networking.NormalizeMAC(macAddress)
	if len(normalizedMAC) != 17 { // AA:BB:CC:DD:EE:FF
		return nil, fleeterror.NewNotFoundError(fmt.Sprintf("no paired device found with mac_address=%s org_id=%d", macAddress, orgID))
	}

	rows, err := s.getQueries(ctx).GetPairedDeviceByMACAddress(ctx, sqlc.GetPairedDeviceByMACAddressParams{
		NormalizedMac:           normalizedMAC,
		OrgID:                   orgID,
		ExcludeDeviceIdentifier: excludeDeviceIdentifier,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("no paired device found with mac_address=%s org_id=%d", normalizedMAC, orgID),
			fmt.Sprintf("failed to query paired device by MAC address=%s org_id=%d", normalizedMAC, orgID))
	}
	if len(rows) == 0 {
		return nil, fleeterror.NewNotFoundError(fmt.Sprintf("no paired device found with mac_address=%s org_id=%d", normalizedMAC, orgID))
	}
	if len(rows) > 1 {
		return nil, fleeterror.NewInternalErrorf("multiple paired devices found with mac_address=%s org_id=%d", normalizedMAC, orgID)
	}
	row := rows[0]

	return &stores.PairedDeviceInfo{
		DeviceIdentifier:           row.DeviceIdentifier,
		MacAddress:                 row.MacAddress,
		SerialNumber:               row.SerialNumber.String,
		DiscoveredDeviceIdentifier: row.DiscoveredDeviceIdentifier,
		DiscoveredDeviceID:         row.DiscoveredDeviceID,
	}, nil
}

func (s *SQLDeviceStore) GetPairedDevicesByMACAddresses(ctx context.Context, macAddresses []string, orgID int64) (map[string]*stores.PairedDeviceInfo, error) {
	if len(macAddresses) == 0 {
		return nil, nil
	}

	// Normalize all MACs before querying
	normalized := make([]string, 0, len(macAddresses))
	for _, mac := range macAddresses {
		n := networking.NormalizeMAC(mac)
		if len(n) == 17 { // AA:BB:CC:DD:EE:FF
			normalized = append(normalized, n)
		}
	}
	if len(normalized) == 0 {
		return nil, nil
	}

	rows, err := s.getQueries(ctx).GetPairedDevicesByMACAddresses(ctx, sqlc.GetPairedDevicesByMACAddressesParams{
		MacAddresses: normalized,
		OrgID:        orgID,
	})
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to batch query paired devices by MAC addresses: %v", err)
	}

	result := make(map[string]*stores.PairedDeviceInfo, len(rows))
	for _, row := range rows {
		result[row.MacAddress] = &stores.PairedDeviceInfo{
			DeviceID:                   row.DeviceID,
			DeviceIdentifier:           row.DeviceIdentifier,
			MacAddress:                 row.MacAddress,
			SerialNumber:               row.SerialNumber.String,
			DiscoveredDeviceIdentifier: row.DiscoveredDeviceIdentifier,
			DiscoveredDeviceID:         row.DiscoveredDeviceID,
		}
	}
	return result, nil
}

func (s *SQLDeviceStore) GetPairedDeviceBySerialNumber(ctx context.Context, serialNumber string, orgID int64) (*stores.PairedDeviceInfo, error) {
	row, err := s.getQueries(ctx).GetPairedDeviceBySerialNumber(ctx, sqlc.GetPairedDeviceBySerialNumberParams{
		SerialNumber: sql.NullString{String: serialNumber, Valid: serialNumber != ""},
		OrgID:        orgID,
	})
	if err != nil {
		return nil, handleQueryError(err,
			fmt.Sprintf("no paired device found with serial_number=%s org_id=%d", serialNumber, orgID),
			fmt.Sprintf("failed to query paired device by serial number=%s org_id=%d", serialNumber, orgID))
	}

	return &stores.PairedDeviceInfo{
		DeviceIdentifier:           row.DeviceIdentifier,
		MacAddress:                 row.MacAddress,
		SerialNumber:               row.SerialNumber.String,
		DiscoveredDeviceIdentifier: row.DiscoveredDeviceIdentifier,
		DiscoveredDeviceID:         row.DiscoveredDeviceID,
	}, nil
}
