package main

import (
	"os"
	"slices"
	"strings"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
)

// plantWriteReadback is the confirmation state a write to the named control or
// setpoint reports. CT1_PLANT_WRITE_SCENARIO selects a failure: "readback-mismatch"
// or "readback-unavailable", optionally followed by ":" and the comma-separated
// names it applies to. Unset, every write is confirmed.
func plantWriteReadback(name string) mdk.PlantWriteConfirmationState {
	scenario, names, scoped := strings.Cut(os.Getenv("CT1_PLANT_WRITE_SCENARIO"), ":")
	if scoped && !slices.Contains(strings.Split(names, ","), name) {
		return mdk.PlantWriteConfirmationState_PLANT_WRITE_CONFIRMATION_STATE_CONFIRMED
	}
	switch scenario {
	case "readback-mismatch":
		return mdk.PlantWriteConfirmationState_PLANT_WRITE_CONFIRMATION_STATE_MISMATCH
	case "readback-unavailable":
		return mdk.PlantWriteConfirmationState_PLANT_WRITE_CONFIRMATION_STATE_UNAVAILABLE
	default:
		return mdk.PlantWriteConfirmationState_PLANT_WRITE_CONFIRMATION_STATE_CONFIRMED
	}
}
