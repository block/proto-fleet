package main

import (
	"net/http"
	"testing"
)

// boardAt returns the board currently seated at a 1-based coordinate, or nil.
func boardAt(t *testing.T, state *ContainerState, tank, module, position int) *Hashboard {
	t.Helper()
	state.mu.RLock()
	defer state.mu.RUnlock()
	_, slot, err := state.slotAt(tank, module, position)
	if err != nil {
		t.Fatalf("slotAt(%d,%d,%d): %v", tank, module, position, err)
	}
	return slot.Board
}

func TestDebugScenarioRequiresOptIn(t *testing.T) {
	srv, _ := newTestServer(t)
	// Env not set: the route must behave like any unimplemented path.
	if status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "remove"}, nil); status != http.StatusNotFound {
		t.Fatalf("disabled scenario status = %d, want 404", status)
	}
}

func TestDebugScenarioRemoveAndRestore(t *testing.T) {
	t.Setenv(debugScenariosEnv, "true")
	srv, state := newTestServer(t)
	original := boardAt(t, state, 1, 1, 1)
	if original == nil {
		t.Fatal("fixture board missing at 1/1/1")
	}
	originalMAC := original.MAC

	if status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "remove"}, nil); status != http.StatusOK {
		t.Fatalf("remove status = %d, want 200", status)
	}
	if b := boardAt(t, state, 1, 1, 1); b != nil {
		t.Fatalf("slot still occupied after remove: %+v", b)
	}
	state.mu.RLock()
	_, goneByMAC := state.boardsByMAC[originalMAC]
	state.mu.RUnlock()
	if goneByMAC {
		t.Error("removed board still indexed by MAC")
	}

	if status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "restore"}, nil); status != http.StatusOK {
		t.Fatalf("restore status = %d, want 200", status)
	}
	restored := boardAt(t, state, 1, 1, 1)
	if restored == nil {
		t.Fatal("slot empty after restore")
	}
	if restored.MAC != originalMAC {
		t.Errorf("restore MAC = %s, want original %s", restored.MAC, originalMAC)
	}
}

func TestDebugScenarioReplaceMintsDistinctIdentity(t *testing.T) {
	t.Setenv(debugScenariosEnv, "true")
	srv, state := newTestServer(t)
	originalMAC := boardAt(t, state, 1, 1, 1).MAC

	var resp debugBoardScenarioResponse
	if status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "replace"}, &resp); status != http.StatusOK {
		t.Fatalf("replace status = %d, want 200", status)
	}
	if !resp.Occupied {
		t.Fatal("slot reported empty after replace")
	}
	if resp.MAC == originalMAC {
		t.Error("replacement reused the original board's MAC")
	}
	placed := boardAt(t, state, 1, 1, 1)
	if placed == nil || placed.MAC != resp.MAC {
		t.Fatalf("slot board = %+v, want MAC %s", placed, resp.MAC)
	}
	state.mu.RLock()
	_, originalGone := state.boardsByMAC[originalMAC]
	_, newIndexed := state.boardsByMAC[resp.MAC]
	state.mu.RUnlock()
	if originalGone {
		t.Error("original board still indexed after replace")
	}
	if !newIndexed {
		t.Error("replacement board not indexed by MAC")
	}
}

func TestDebugScenarioUnlocateReportsInventoryGroup(t *testing.T) {
	t.Setenv(debugScenariosEnv, "true")
	srv, state := newTestServer(t)

	if status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "unlocate"}, nil); status != http.StatusOK {
		t.Fatalf("unlocate status = %d, want 200", status)
	}
	if b := boardAt(t, state, 1, 1, 1); b == nil || !b.ForcedUnlocated {
		t.Fatalf("board at 1/1/1 not marked unlocated: %+v", b)
	}
	state.mu.RLock()
	cm := state.containerMapDTO().ContainerMap
	state.mu.RUnlock()
	if len(cm.Tanks) == 0 || cm.Tanks[0].ID != 0 {
		t.Fatalf("expected a leading inventory group (tank 0), got tanks %+v", cm.Tanks)
	}
}

func TestDebugScenarioRelocatePreservesIdentity(t *testing.T) {
	t.Setenv(debugScenariosEnv, "true")
	srv, state := newTestServer(t)
	moving := boardAt(t, state, 1, 1, 1)
	movingMAC := moving.MAC

	// 1/1/3 -> leave; move 1/1/1 into an empty slot we first vacate at 2/3/3.
	if status := postJSON(t, srv, "/api/v2/debug/boards/2/3/3", debugBoardScenarioRequest{Op: "remove"}, nil); status != http.StatusOK {
		t.Fatalf("vacate dest status = %d, want 200", status)
	}
	status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1",
		debugBoardScenarioRequest{Op: "relocate", ToTank: 2, ToModule: 3, ToPosition: 3}, nil)
	if status != http.StatusOK {
		t.Fatalf("relocate status = %d, want 200", status)
	}
	if b := boardAt(t, state, 1, 1, 1); b != nil {
		t.Fatalf("source slot still occupied after relocate: %+v", b)
	}
	moved := boardAt(t, state, 2, 3, 3)
	if moved == nil {
		t.Fatal("destination empty after relocate")
	}
	if moved.MAC != movingMAC {
		t.Errorf("relocated board MAC = %s, want preserved %s", moved.MAC, movingMAC)
	}
	if moved.TankID != 2 || moved.ModuleNum != 3 || moved.SlotIndex != 2 {
		t.Errorf("relocated location = tank %d module %d slot %d, want 2/3/2", moved.TankID, moved.ModuleNum, moved.SlotIndex)
	}
}

func TestDebugScenarioSwapExchangesIdentities(t *testing.T) {
	t.Setenv(debugScenariosEnv, "true")
	srv, state := newTestServer(t)
	macA := boardAt(t, state, 1, 1, 1).MAC
	macB := boardAt(t, state, 2, 3, 3).MAC
	if macA == macB {
		t.Fatal("fixture boards share a MAC")
	}

	status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1",
		debugBoardScenarioRequest{Op: "swap", ToTank: 2, ToModule: 3, ToPosition: 3}, nil)
	if status != http.StatusOK {
		t.Fatalf("swap status = %d, want 200", status)
	}
	if got := boardAt(t, state, 1, 1, 1); got == nil || got.MAC != macB {
		t.Fatalf("slot 1/1/1 MAC = %v, want %s", got, macB)
	}
	if got := boardAt(t, state, 2, 3, 3); got == nil || got.MAC != macA {
		t.Fatalf("slot 2/3/3 MAC = %v, want %s", got, macA)
	}
	// Both boards stay located (moved, not missing): neither falls out of the index.
	state.mu.RLock()
	_, aIndexed := state.boardsByMAC[macA]
	_, bIndexed := state.boardsByMAC[macB]
	state.mu.RUnlock()
	if !aIndexed || !bIndexed {
		t.Error("a swapped board dropped out of the MAC index")
	}
}

func TestDebugScenarioErrors(t *testing.T) {
	t.Setenv(debugScenariosEnv, "true")
	srv, _ := newTestServer(t)
	cases := []struct {
		name string
		path string
		body debugBoardScenarioRequest
	}{
		{"unknown op", "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "frobnicate"}},
		{"tank out of range", "/api/v2/debug/boards/9/1/1", debugBoardScenarioRequest{Op: "remove"}},
		{"position out of range", "/api/v2/debug/boards/1/1/9", debugBoardScenarioRequest{Op: "remove"}},
		{"relocate onto occupied", "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "relocate", ToTank: 1, ToModule: 1, ToPosition: 2}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if status := postJSON(t, srv, c.path, c.body, nil); status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", status)
			}
		})
	}

	// Unlocate on an already-empty slot is a 400, not a silent no-op.
	_ = postJSON(t, srv, "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "remove"}, nil)
	if status := postJSON(t, srv, "/api/v2/debug/boards/1/1/1", debugBoardScenarioRequest{Op: "unlocate"}, nil); status != http.StatusBadRequest {
		t.Fatalf("unlocate empty slot status = %d, want 400", status)
	}
	// Swapping with a now-empty slot is a 400 (both ends must be occupied).
	if status := postJSON(t, srv, "/api/v2/debug/boards/2/3/3",
		debugBoardScenarioRequest{Op: "swap", ToTank: 1, ToModule: 1, ToPosition: 1}, nil); status != http.StatusBadRequest {
		t.Fatalf("swap with empty slot status = %d, want 400", status)
	}
}
