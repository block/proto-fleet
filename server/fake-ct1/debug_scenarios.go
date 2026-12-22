package main

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
)

// Debug scenario endpoint
//
// A dev-only hook for driving a specific board into a reconciliation state that
// survives polling, so the Fleet hosted-hashboard discrepancy flow can be
// exercised end to end through real ingestion rather than by editing the
// database. It mutates the in-memory container tree the same way every
// transport reads it, so the next GetContainerMap poll reports the new
// topology. State still resets when the simulator restarts.
//
// Gated behind CT1_DEBUG_SCENARIOS=true; absent that, the route 404s like any
// unimplemented path, so production-shaped fixtures never expose it.
//
//	POST /api/v2/debug/boards/{tank}/{module}/{position}
//	{ "op": "remove" | "replace" | "unlocate" | "relocate" | "swap" | "restore",
//	  "toTank": N, "toModule": N, "toPosition": N }   // relocate and swap only
//
// Coordinates are 1-based and match a board's ConfiguredLocation in the map
// (position is the 1-based slot, i.e. slot index + 1).
//
// Operations and the discrepancy each reproduces once the source board is an
// allocated client board:
//
//	remove    vacate the slot                      -> missing / replacement_suggested
//	replace   vacate, then seat a fresh-identity    -> replacement_suggested
//	          unallocated board in the same slot       (a new board occupies the slot)
//	unlocate  report the board present but in the    -> location_unknown
//	          map's inventory group (no slot)
//	relocate  move the board to another empty slot,  -> moved (no discrepancy): the board
//	          keeping its identity                      is observed and located elsewhere
//	swap      exchange two occupied slots' boards,   -> moved (no discrepancy): each
//	          keeping both identities                   allocation follows its own board
//	restore   rebuild the slot's original board       -> clears the state
const debugScenariosEnv = "CT1_DEBUG_SCENARIOS"

type debugBoardScenarioRequest struct {
	Op         string `json:"op"`
	ToTank     int    `json:"toTank,omitempty"`
	ToModule   int    `json:"toModule,omitempty"`
	ToPosition int    `json:"toPosition,omitempty"`
}

type debugBoardScenarioResponse struct {
	Op       string `json:"op"`
	Tank     int    `json:"tank"`
	Module   int    `json:"module"`
	Position int    `json:"position"`
	Occupied bool   `json:"occupied"`
	MAC      string `json:"mac,omitempty"`
	Serial   string `json:"serial,omitempty"`
}

func debugScenariosEnabled() bool { return os.Getenv(debugScenariosEnv) == "true" }

// slotAt resolves a 1-based tank/module/position to its module and slot.
// Caller must hold s.mu.
func (s *ContainerState) slotAt(tank, module, position int) (*Module, *Slot, error) {
	if tank < 1 || tank > len(s.Tanks) {
		return nil, nil, fmt.Errorf("tank %d out of range 1..%d", tank, len(s.Tanks))
	}
	modules := s.Tanks[tank-1].Modules
	if module < 1 || module > len(modules) {
		return nil, nil, fmt.Errorf("module %d out of range 1..%d", module, len(modules))
	}
	m := modules[module-1]
	if position < 1 || position > len(m.Slots) {
		return nil, nil, fmt.Errorf("position %d out of range 1..%d", position, len(m.Slots))
	}
	return m, m.Slots[position-1], nil
}

// vacate empties a slot and drops its board from the identity indexes. The
// board's recovery snapshots stay on the controller. Caller must hold s.mu.
func (s *ContainerState) vacate(slot *Slot) {
	if slot.Board != nil {
		s.keptEvidence[slot.Board.MAC] = s.boardEvidence(slot.Board)
		delete(s.boardsByMAC, slot.Board.MAC)
		delete(s.boardsBySerial, slot.Board.Serial)
	}
	slot.Board = nil
	slot.Occupied = false
}

// seat places board into slot, binding the board's location to the slot and
// indexing it for lookup. Caller must hold s.mu.
func (s *ContainerState) seat(module *Module, slot *Slot, board *Hashboard) {
	board.TankID = module.TankID
	board.ModuleNum = module.ID
	board.ModuleID = module.ModuleID
	board.SlotIndex = slot.Index
	board.SeatedAt = s.now()
	board.BreakerID = slot.BreakerID
	board.PowerFeedID = slot.PowerFeedID
	slot.Board = board
	slot.Occupied = true
	s.boardsByMAC[board.MAC] = board
	s.boardsBySerial[board.Serial] = board
	// Mirror topology construction: a board seated in a disconnected state
	// retains a frozen last sample so telemetry reads stay consistent.
	if board.State == miningStateDisconnected && board.DisconnectedSample == nil {
		sample := s.boardSample(board)
		board.DisconnectedSample = &sample
	}
}

// originalBoardFor rebuilds the board that the default topology seats in a
// given coordinate, reproducing its stable MAC and serial from the identity
// namespace. Caller must hold s.mu.
func (s *ContainerState) originalBoardFor(module *Module, slot *Slot) *Hashboard {
	global := ((module.TankID-1)*s.Config.ModulesPerTank+(module.ID-1))*s.Config.SlotsPerModule + slot.Index + 1
	return newHashboard(s.Config, module.TankID, module.ID, module.ModuleID, slot.Index, global, s.sampleTime)
}

// syntheticBoard mints a brand-new board whose identity collides with nothing
// in the default topology, standing in for hardware swapped into a slot.
// Caller must hold s.mu.
func (s *ContainerState) syntheticBoard(module *Module, slot *Slot) *Hashboard {
	capacity := s.Config.Tanks * s.Config.ModulesPerTank * s.Config.SlotsPerModule
	s.debugBoardSeq++
	return newHashboard(s.Config, module.TankID, module.ID, module.ModuleID, slot.Index, capacity+s.debugBoardSeq, s.sampleTime)
}

// applyBoardScenario mutates one slot per the requested op. Caller must hold s.mu.
func (s *ContainerState) applyBoardScenario(tank, module, position int, req debugBoardScenarioRequest) error {
	mod, slot, err := s.slotAt(tank, module, position)
	if err != nil {
		return err
	}
	switch req.Op {
	case "remove":
		s.vacate(slot)
	case "replace":
		s.vacate(slot)
		s.seat(mod, slot, s.syntheticBoard(mod, slot))
	case "unlocate":
		if slot.Board == nil {
			return fmt.Errorf("position %d/%d/%d is empty; nothing to unlocate", tank, module, position)
		}
		slot.Board.ForcedUnlocated = true
	case "relocate":
		if slot.Board == nil {
			return fmt.Errorf("position %d/%d/%d is empty; nothing to relocate", tank, module, position)
		}
		destMod, destSlot, derr := s.slotAt(req.ToTank, req.ToModule, req.ToPosition)
		if derr != nil {
			return fmt.Errorf("destination: %w", derr)
		}
		if destSlot.Occupied {
			return fmt.Errorf("destination %d/%d/%d is occupied", req.ToTank, req.ToModule, req.ToPosition)
		}
		board := slot.Board
		board.ForcedUnlocated = false
		s.vacate(slot)
		s.seat(destMod, destSlot, board)
	case "swap":
		destMod, destSlot, derr := s.slotAt(req.ToTank, req.ToModule, req.ToPosition)
		if derr != nil {
			return fmt.Errorf("destination: %w", derr)
		}
		if slot == destSlot {
			return fmt.Errorf("swap source and destination are the same slot")
		}
		if slot.Board == nil || destSlot.Board == nil {
			return fmt.Errorf("swap requires both slots occupied")
		}
		a, b := slot.Board, destSlot.Board
		a.ForcedUnlocated, b.ForcedUnlocated = false, false
		s.vacate(slot)
		s.vacate(destSlot)
		s.seat(mod, slot, b)
		s.seat(destMod, destSlot, a)
	case "restore":
		s.vacate(slot)
		s.seat(mod, slot, s.originalBoardFor(mod, slot))
	default:
		return fmt.Errorf("unknown op %q (want remove, replace, unlocate, relocate, swap, restore)", req.Op)
	}
	return nil
}

func (h *RESTApiHandler) handleDebugBoardScenario(w http.ResponseWriter, r *http.Request) {
	if !debugScenariosEnabled() {
		writeError(w, http.StatusNotFound, "debug scenarios disabled; set "+debugScenariosEnv+"=true")
		return
	}
	tank, module, position, ok := debugCoords(w, r)
	if !ok {
		return
	}
	request := debugBoardScenarioRequest{}
	if !decodeJSON(w, r, &request) {
		return
	}

	h.state.mu.Lock()
	err := h.state.applyBoardScenario(tank, module, position, request)
	var resp debugBoardScenarioResponse
	if err == nil {
		_, slot, _ := h.state.slotAt(tank, module, position)
		resp = debugBoardScenarioResponse{Op: request.Op, Tank: tank, Module: module, Position: position, Occupied: slot.Occupied}
		if slot.Board != nil {
			resp.MAC, resp.Serial = slot.Board.MAC, slot.Board.Serial
		}
	}
	h.state.mu.Unlock()

	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// debugCoords parses the 1-based tank/module/position path parameters.
func debugCoords(w http.ResponseWriter, r *http.Request) (tank, module, position int, ok bool) {
	for _, p := range []struct {
		name string
		dst  *int
	}{{"tank", &tank}, {"module", &module}, {"position", &position}} {
		v, err := strconv.Atoi(r.PathValue(p.name))
		if err != nil || v < 1 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid %s: expected a positive integer", p.name))
			return 0, 0, 0, false
		}
		*p.dst = v
	}
	return tank, module, position, true
}
