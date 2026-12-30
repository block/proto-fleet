package hostedaccounts_test

import (
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
)

// observeModuleBoards gives each board an identity, a PSU and a current sample
// that the board's allocation window covers.
func (f fixture) observeModuleBoards(t *testing.T, module int64) {
	t.Helper()
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object(
	  'macAddress','aa:bb:cc:00:00:0'||position,'serial','HB-'||position,'firmwareVersion','1.2.'||position,
	  'psuIdentity',jsonb_build_object('serial','PSU-1','vendor','Acme','model','P3000','firmwareVersion','4.5'))
	 WHERE module_id=$1 AND removed_at IS NULL`, module)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO hashboard_latest_metrics(hashboard_id,installation_id,time,collected_at,state,mining_state,hashrate_hs,temperature_c,power_w,health)
	 SELECT i.hashboard_id,i.id,statement_timestamp(),clock_timestamp(),'active','MINING_STATE_MINING',30e12+i.position,60+i.position,1000+i.position,
	  jsonb_build_object('psuElectrical',jsonb_build_object('inputVoltage',240,'inputPower',3100+i.position,'outputVoltage',12,'outputPower',3000,'sampleAgeMs',0),
	   'psuThermal',jsonb_build_object('inletTemperature',30,'srHeatsinkTemperature',40,'pfcHeatsinkTemperature',45,'temperaturesAgeMs',0))
	 FROM hashboard_installation i WHERE i.module_id=$1 AND i.removed_at IS NULL
	 ON CONFLICT (hashboard_id) DO UPDATE SET time=EXCLUDED.time,collected_at=EXCLUDED.collected_at,hashrate_hs=EXCLUDED.hashrate_hs,health=EXCLUDED.health`, module)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_slot s SET health_observed_at=m.time,state='active',state_observed_at=m.time
	 FROM hashboard_latest_metrics m WHERE s.module_id=$1 AND m.hashboard_id=s.hashboard_id`, module)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE container_module SET issues=jsonb_build_object('observed_at',clock_timestamp(),'complete',true,'items',jsonb_build_array(
	  jsonb_build_object('component','psu','component_id','psu','cause','PSU_OVER_TEMPERATURE','severity','warning','observed_at',clock_timestamp()),
	  jsonb_build_object('component','hashboard','component_id','aa:bb:cc:00:00:02','cause','BOARD_HASHRAIL','severity','fault','observed_at',clock_timestamp())))
	 WHERE id=$1`, module)
	require.NoError(t, err)
}

func TestAccountModuleViewShowsHeldModule(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, _ := f.miningModule(t)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, f.moduleSelection(t, module)))
	f.publishCurrentModule(t, module)
	f.observeModuleBoards(t, module)

	result, err := f.svc.ModuleView(t.Context(), f.user, f.org, &pb.GetAccountModuleViewRequest{AccountId: client.AccountID, ModuleId: module})
	require.NoError(t, err)
	view := result.Module
	require.Equal(t, module, view.Asset.Id)
	require.EqualValues(t, 1, view.TankPosition)
	require.EqualValues(t, 1, view.ModulePosition)
	require.Len(t, view.Slots, 3)
	for index, slot := range view.Slots {
		position := index + 1
		require.EqualValues(t, position, slot.Position)
		require.Equal(t, "occupied", slot.Occupancy)
		require.NotNil(t, slot.Board)
		require.Positive(t, slot.Board.InstallationId)
		require.Equal(t, fmt.Sprintf("aa:bb:cc:00:00:0%d", position), slot.Board.MacAddress)
		require.Equal(t, fmt.Sprintf("1.2.%d", position), slot.Board.FirmwareVersion)
		require.Equal(t, "active", slot.Board.State)
		require.InDelta(t, 30e12+float64(position), slot.Board.GetHashrateHs(), 1)
		require.InDelta(t, 1000+float64(position), slot.Board.GetPowerW(), 0.001)
	}
	require.Len(t, view.Slots[1].Board.Issues, 1)
	require.Equal(t, "BOARD_HASHRAIL", view.Slots[1].Board.Issues[0].Cause)
	require.Empty(t, view.Slots[0].Board.Issues)
	require.NotNil(t, view.Psu)
	require.Equal(t, "PSU-1", view.Psu.Serial)
	require.Equal(t, "4.5", view.Psu.FirmwareVersion)
	// Boards repeat one PSU sample at the same time: keep one, never a sum.
	require.InDelta(t, 3101, view.Psu.GetInputPowerW(), 0.001)
	require.InDelta(t, 30, view.Psu.GetInletTemperatureC(), 0.001)
	require.Len(t, view.Issues, 1)
	require.Equal(t, "psu", view.Issues[0].Component)
}

func TestAccountModuleViewHidesSamplesFromBeforeAllocation(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, _ := f.miningModule(t)
	f.observeModuleBoards(t, module)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, f.moduleSelection(t, module)))
	f.publishCurrentModule(t, module)

	result, err := f.svc.ModuleView(t.Context(), f.user, f.org, &pb.GetAccountModuleViewRequest{AccountId: client.AccountID, ModuleId: module})
	require.NoError(t, err)
	for _, slot := range result.Module.Slots {
		require.NotNil(t, slot.Board, "membership is current")
		require.Nil(t, slot.Board.HashrateHs, "the sample predates the allocation")
		require.Nil(t, slot.Board.PowerW)
		require.Equal(t, "unknown", slot.Board.State)
		require.Empty(t, slot.Board.Issues)
	}
	require.Nil(t, result.Module.GetPsu().InputPowerW, "the PSU sample predates the allocation")
	require.Empty(t, result.Module.Issues)
}

func TestAccountModuleViewRequiresTheWholeModule(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	other := f.client(t, "Other", f.user, hostedaccounts.AllCapabilities)
	module, _ := f.miningModule(t)
	snapshot := f.moduleSelection(t, module)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN,
		selected(pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, snapshot.Boards[0].Id, snapshot.Boards[0].ExpectedRevision),
		selected(pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, snapshot.Boards[1].Id, snapshot.Boards[1].ExpectedRevision)))
	f.publishCurrentModule(t, module)
	f.observeModuleBoards(t, module)

	for _, account := range []string{client.AccountID, other.AccountID} {
		_, err := f.svc.ModuleView(t.Context(), f.user, f.org, &pb.GetAccountModuleViewRequest{AccountId: account, ModuleId: module})
		require.Error(t, err)
		var fleetErr fleeterror.FleetError
		require.ErrorAs(t, err, &fleetErr)
		require.Equal(t, connect.CodeNotFound, fleetErr.GRPCCode)
	}
}

func TestAccountModuleViewAuthorizesNestedPsuSamples(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, _ := f.miningModule(t)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, f.moduleSelection(t, module)))
	f.publishCurrentModule(t, module)
	f.observeModuleBoards(t, module)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_latest_metrics mm SET health=jsonb_set(jsonb_set(health,
 '{psuElectrical,sampleAgeMs}', '60000'), '{psuThermal,temperaturesAgeMs}', '60000')
 FROM hashboard_installation i WHERE mm.installation_id=i.id AND i.module_id=$1`, module)
	require.NoError(t, err)
	result, err := f.svc.ModuleView(t.Context(), f.user, f.org, &pb.GetAccountModuleViewRequest{AccountId: client.AccountID, ModuleId: module})
	require.NoError(t, err)
	require.NotNil(t, result.Module.Slots[0].Board.HashrateHs, "the enclosing frame is authorized")
	require.NotNil(t, result.Module.Psu)
	require.Nil(t, result.Module.Psu.InputPowerW, "electrical sample predates allocation")
	require.Nil(t, result.Module.Psu.InletTemperatureC, "thermal sample predates allocation")
	// Host access does not depend on the client allocation window.
	host, err := f.svc.ModuleView(t.Context(), f.host, f.org, &pb.GetAccountModuleViewRequest{AccountId: f.root, ModuleId: module})
	require.NoError(t, err)
	require.NotNil(t, host.Module.Psu.InputPowerW)
	require.NotNil(t, host.Module.Psu.InletTemperatureC)
}

func TestAccountModuleViewParentReadsModuleAcrossSubclients(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	module, _ := f.miningModule(t)
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, f.moduleSelection(t, module)))
	for index, board := range f.moduleSelection(t, module).Boards {
		child, err := f.svc.CreateChild(t.Context(), f.user, f.org, client.AccountID, fmt.Sprintf("Child %d", index), f.host, hostedaccounts.AllCapabilities)
		require.NoError(t, err)
		require.NoError(t, f.allocate(t, f.user, client.AccountID, child.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN,
			selected(pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, board.Id, board.ExpectedRevision)))
	}
	f.publishCurrentModule(t, module)
	f.observeModuleBoards(t, module)
	result, err := f.svc.ModuleView(t.Context(), f.user, f.org, &pb.GetAccountModuleViewRequest{AccountId: client.AccountID, ModuleId: module})
	require.NoError(t, err)
	require.Len(t, result.Module.Issues, 1)
	require.Equal(t, "psu", result.Module.Issues[0].Component)
	require.NotNil(t, result.Module.Psu.InputPowerW)
	require.NotNil(t, result.Module.Psu.InletTemperatureC)
}
