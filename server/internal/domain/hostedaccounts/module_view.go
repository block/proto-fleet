package hostedaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// MDK v2 board payload keys. Each board repeats the module-owned PSU sample.
type modulePsuIdentity struct {
	Serial          string `json:"serial"`
	Vendor          string `json:"vendor"`
	Model           string `json:"model"`
	FirmwareVersion string `json:"firmwareVersion"`
}
type modulePsuElectrical struct {
	InputVoltage  *float64 `json:"inputVoltage"`
	InputPower    *float64 `json:"inputPower"`
	OutputVoltage *float64 `json:"outputVoltage"`
	OutputPower   *float64 `json:"outputPower"`
	SampleAgeMs   *float64 `json:"sampleAgeMs"`
}
type modulePsuThermal struct {
	InletTemperature       *float64 `json:"inletTemperature"`
	SrHeatsinkTemperature  *float64 `json:"srHeatsinkTemperature"`
	PfcHeatsinkTemperature *float64 `json:"pfcHeatsinkTemperature"`
	TemperaturesAgeMs      *float64 `json:"temperaturesAgeMs"`
}
type moduleBoardHealth struct {
	PsuElectrical *modulePsuElectrical `json:"psuElectrical"`
	PsuThermal    *modulePsuThermal    `json:"psuThermal"`
}
type moduleIssueJSON struct {
	Component  string    `json:"component"`
	Cause      string    `json:"cause"`
	Severity   string    `json:"severity"`
	ObservedAt time.Time `json:"observed_at"`
}

// ModuleView returns the hardware of one module that the selected account holds.
// Admission is the module row of ListAssets: a partly held module is not found.
func (s *Service) ModuleView(ctx context.Context, actorID, orgID int64, request *pb.GetAccountModuleViewRequest) (*pb.GetAccountModuleViewResponse, error) {
	if request == nil || request.ModuleId <= 0 {
		return nil, fleeterror.NewInvalidArgumentError("module required")
	}
	selection, err := json.Marshal([]*pb.MiningAssetReference{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_MODULE, Id: request.ModuleId}})
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("encode module lookup: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, miningTransactionTimeout)
	defer cancel()
	return db.WithTransactionTimeout(ctx, s.conn, miningTransactionTimeout, func(q sqlc.Querier) (*pb.GetAccountModuleViewResponse, error) {
		e, err := loadMiningEstate(ctx, q, actorID, orgID, request.AccountId, false, miningRead)
		if err != nil {
			return nil, err
		}
		isRoot := e.account.Depth == 0
		rows, err := q.ListHostedAccountMiningAssets(ctx, sqlc.ListHostedAccountMiningAssetsParams{OrganizationID: orgID, AccountInternalID: e.account.ID, IsRoot: isRoot, SelectedAssets: selection})
		if err != nil {
			return nil, err
		}
		if len(rows) != 1 || !e.physicalRead(rows[0]) {
			return nil, moduleUnavailable()
		}
		asset := e.asset(rows[0])
		if !asset.Available || asset.OutsidePolicy {
			return nil, moduleUnavailable()
		}
		boards, err := q.ListHostedAccountModuleBoards(ctx, sqlc.ListHostedAccountModuleBoardsParams{OrganizationID: orgID, ModuleID: request.ModuleId, AccountInternalID: e.account.ID, IsRoot: isRoot})
		if err != nil {
			return nil, err
		}
		if len(boards) == 0 {
			return nil, moduleUnavailable()
		}
		view := &pb.AccountModuleView{Asset: asset, TankPosition: boards[0].TankPosition, ModulePosition: boards[0].ModulePosition}
		var psu modulePsu
		owner := rows[0]
		authorizeSample := func(at time.Time) (bool, error) {
			if isRoot {
				return true, nil
			}
			return q.IsHostedAccountModuleSampleAuthorized(ctx, sqlc.IsHostedAccountModuleSampleAuthorizedParams{
				OrganizationID: orgID, ModuleID: request.ModuleId, ClientID: owner.ClientID,
				SubclientID: owner.SubclientID, SampleAt: at,
			})
		}
		now := time.Now()
		for _, row := range boards {
			slot := &pb.AccountModuleSlot{Position: row.Position, Occupancy: row.Occupancy}
			if row.HashboardID > 0 {
				slot.Board = moduleBoard(row)
				if err := psu.add(row, now, authorizeSample); err != nil {
					return nil, err
				}
			}
			view.Slots = append(view.Slots, slot)
		}
		view.Psu = psu.view()
		// Module evidence needs an owner; the host root reads without one.
		if isRoot || owner.ClientID > 0 {
			issues, err := q.ListHostedAccountModuleIssues(ctx, sqlc.ListHostedAccountModuleIssuesParams{ModuleID: request.ModuleId, OrganizationID: orgID, IsRoot: isRoot, ClientID: owner.ClientID, SubclientID: sql.NullInt64{Int64: owner.SubclientID, Valid: true}})
			if err != nil {
				return nil, err
			}
			for _, issue := range issues {
				view.Issues = append(view.Issues, &pb.AccountModuleIssue{Component: issue.Component, Cause: issue.Cause, Severity: issue.Severity, ObservedAt: timestamppb.New(issue.ObservedAt)})
			}
		}
		return &pb.GetAccountModuleViewResponse{Module: view}, nil
	})
}

func moduleUnavailable() error {
	return fleeterror.NewNotFoundError("module unavailable in selected account")
}

func finiteReading(ok bool, value float64) *float64 {
	if !ok || math.IsInf(value, 0) || math.IsNaN(value) {
		return nil
	}
	return &value
}

func moduleBoard(row sqlc.ListHostedAccountModuleBoardsRow) *pb.AccountModuleBoard {
	board := &pb.AccountModuleBoard{
		HashboardId:     row.HashboardID,
		InstallationId:  row.InstallationID,
		MacAddress:      row.MacAddress,
		Serial:          row.Serial,
		State:           row.State,
		FirmwareVersion: row.FirmwareVersion,
		HashrateHs:      finiteReading(row.HasHashrate && row.HashrateHs >= 0, row.HashrateHs),
		TemperatureC:    finiteReading(row.HasTemperature, row.TemperatureC),
		PowerW:          finiteReading(row.HasPower && row.PowerW >= 0, row.PowerW),
	}
	if !row.ObservedAt.IsZero() {
		board.ObservedAt = timestamppb.New(row.ObservedAt)
	}
	var issues []moduleIssueJSON
	_ = json.Unmarshal(row.Issues, &issues)
	for _, issue := range issues {
		board.Issues = append(board.Issues, &pb.AccountModuleIssue{Component: issue.Component, Cause: issue.Cause, Severity: issue.Severity, ObservedAt: timestamppb.New(issue.ObservedAt)})
	}
	return board
}

// modulePsu keeps the freshest current electrical and thermal samples. Boards
// repeat one PSU sample, so the readings are never added together.
type modulePsu struct {
	identity                *modulePsuIdentity
	electrical              *modulePsuElectrical
	thermal                 *modulePsuThermal
	electricalAt, thermalAt time.Time
}

func (p *modulePsu) add(row sqlc.ListHostedAccountModuleBoardsRow, now time.Time, authorize func(time.Time) (bool, error)) error {
	if p.identity == nil {
		var identity modulePsuIdentity
		if json.Unmarshal(row.PsuIdentity, &identity) == nil && identity != (modulePsuIdentity{}) {
			p.identity = &identity
		}
	}
	var health moduleBoardHealth
	hasHealth := json.Unmarshal(row.Health, &health) == nil
	if row.ObservedAt.IsZero() || !hasHealth {
		return nil
	}
	sampleAt := func(age *float64) (time.Time, bool) {
		if age == nil || *age < 0 || math.IsInf(*age, 0) || math.IsNaN(*age) || *age > float64(math.MaxInt64/int64(time.Millisecond)) {
			return time.Time{}, false
		}
		at := row.ObservedAt.Add(-time.Duration(*age * float64(time.Millisecond)))
		return at, now.Sub(at) < sdk.ContainerReadingMaxAge && at.Sub(now) <= sdk.ContainerClockSkewAllowance
	}
	if electrical := health.PsuElectrical; electrical != nil {
		if at, ok := sampleAt(electrical.SampleAgeMs); ok && (at.After(p.electricalAt) || (at.Equal(p.electricalAt) && nonnegativePower(electrical.InputPower) == nil)) {
			allowed, err := authorize(at)
			if err != nil {
				return err
			}
			if allowed {
				p.electrical, p.electricalAt = electrical, at
			}
		}
	}
	if thermal := health.PsuThermal; thermal != nil {
		if at, ok := sampleAt(thermal.TemperaturesAgeMs); ok && at.After(p.thermalAt) {
			allowed, err := authorize(at)
			if err != nil {
				return err
			}
			if allowed {
				p.thermal, p.thermalAt = thermal, at
			}
		}
	}
	return nil
}

func nonnegativePower(value *float64) *float64 {
	if value == nil || *value < 0 {
		return nil
	}
	return finitePtr(value)
}

func finitePtr(value *float64) *float64 {
	if value == nil {
		return nil
	}
	return finiteReading(true, *value)
}

func (p *modulePsu) view() *pb.AccountModulePsu {
	if p.identity == nil && p.electrical == nil && p.thermal == nil {
		return nil
	}
	view := &pb.AccountModulePsu{}
	if identity := p.identity; identity != nil {
		view.Serial, view.Vendor, view.Model, view.FirmwareVersion = identity.Serial, identity.Vendor, identity.Model, identity.FirmwareVersion
	}
	if electrical := p.electrical; electrical != nil {
		view.InputVoltageV = finitePtr(electrical.InputVoltage)
		view.InputPowerW = nonnegativePower(electrical.InputPower)
		view.OutputVoltageV = finitePtr(electrical.OutputVoltage)
		view.OutputPowerW = finitePtr(electrical.OutputPower)
		view.ElectricalObservedAt = timestamppb.New(p.electricalAt)
	}
	if thermal := p.thermal; thermal != nil {
		view.InletTemperatureC = finitePtr(thermal.InletTemperature)
		view.SrHeatsinkTemperatureC = finitePtr(thermal.SrHeatsinkTemperature)
		view.PfcHeatsinkTemperatureC = finitePtr(thermal.PfcHeatsinkTemperature)
		view.ThermalObservedAt = timestamppb.New(p.thermalAt)
	}
	return view
}
