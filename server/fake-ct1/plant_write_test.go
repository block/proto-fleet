package main

import (
	"context"
	"net/http"
	"testing"

	"connectrpc.com/connect"
	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2/mdkv2connect"
)

const (
	plantWriteConfirmed   = mdk.PlantWriteConfirmationState_PLANT_WRITE_CONFIRMATION_STATE_CONFIRMED
	plantWriteMismatch    = mdk.PlantWriteConfirmationState_PLANT_WRITE_CONFIRMATION_STATE_MISMATCH
	plantWriteUnavailable = mdk.PlantWriteConfirmationState_PLANT_WRITE_CONFIRMATION_STATE_UNAVAILABLE
)

// The browser writes over Connect, so the scenarios are checked on that surface.
func TestPlantWriteScenarioReadback(t *testing.T) {
	const speed, mode = "dry_cooler_manual_speed_percent", "dry_cooler_auto"
	cases := []struct {
		scenario             string
		setpoint, control    mdk.PlantWriteConfirmationState
		setpointApplied      bool
		controlApplied       bool
		setpointObserved     bool
		controlObservedKnown bool
	}{
		{"", plantWriteConfirmed, plantWriteConfirmed, true, true, true, true},
		{"readback-mismatch", plantWriteMismatch, plantWriteMismatch, false, false, true, true},
		{"readback-unavailable", plantWriteUnavailable, plantWriteUnavailable, true, true, false, false},
		// Scoped to the setpoint, as when the PLC refuses a manual speed while in Auto.
		{"readback-mismatch:" + speed, plantWriteMismatch, plantWriteConfirmed, false, true, true, true},
		{"readback-mismatch:other", plantWriteConfirmed, plantWriteConfirmed, true, true, true, true},
		{"unknown", plantWriteConfirmed, plantWriteConfirmed, true, true, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("CT1_PLANT_WRITE_SCENARIO", tc.scenario)
			srv, state := newConnectTestServer(t)
			power := mdkv2connect.NewPowerServiceClient(http.DefaultClient, srv.URL)
			ctx := context.Background()
			state.mu.RLock()
			previousSpeed, previousAuto := state.ContainerSetpoints[speed], state.ContainerControls[mode]
			state.mu.RUnlock()
			wantSpeed, wantAuto := previousSpeed+7, !previousAuto

			setpoint, err := power.SetContainerSetpoint(ctx, connect.NewRequest(&mdk.SetContainerSetpointRequest{Name: speed, Value: wantSpeed}))
			if err != nil {
				t.Fatal(err)
			}
			confirmation := setpoint.Msg.GetConfirmation()
			if confirmation.GetState() != tc.setpoint || confirmation.GetRequestedValue() != wantSpeed {
				t.Fatalf("setpoint confirmation = %v, want state %v", confirmation, tc.setpoint)
			}
			if (confirmation.ObservedValue != nil) != tc.setpointObserved || (confirmation.GetObservedAt() != nil) != tc.setpointObserved {
				t.Fatalf("setpoint observation = %v, want observed %t", confirmation, tc.setpointObserved)
			}
			control, err := power.SetContainerControl(ctx, connect.NewRequest(&mdk.SetContainerControlRequest{Name: mode, Enabled: wantAuto}))
			if err != nil {
				t.Fatal(err)
			}
			controlConfirmation := control.Msg.GetConfirmation()
			if controlConfirmation.GetState() != tc.control || controlConfirmation.GetRequestedEnabled() != wantAuto {
				t.Fatalf("control confirmation = %v, want state %v", controlConfirmation, tc.control)
			}
			if (controlConfirmation.ObservedEnabled != nil) != tc.controlObservedKnown {
				t.Fatalf("control observation = %v, want observed %t", controlConfirmation, tc.controlObservedKnown)
			}

			// A later read is what the client trusts, so it must agree with the readback.
			read, err := power.GetContainerControls(ctx, connect.NewRequest(&mdk.GetContainerControlsRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			expectedSpeed, expectedAuto := previousSpeed, previousAuto
			if tc.setpointApplied {
				expectedSpeed = wantSpeed
			}
			if tc.controlApplied {
				expectedAuto = wantAuto
			}
			for _, point := range read.Msg.GetSetpoints() {
				if point.GetName() == speed && point.GetValue() != expectedSpeed {
					t.Fatalf("read speed = %v, want %v", point.GetValue(), expectedSpeed)
				}
			}
			for _, item := range read.Msg.GetControls() {
				if item.GetName() == mode && item.GetEnabled() != expectedAuto {
					t.Fatalf("read mode = %v, want %v", item.GetEnabled(), expectedAuto)
				}
			}
			if tc.setpointObserved && confirmation.GetObservedValue() != expectedSpeed {
				t.Fatalf("observed speed = %v, want %v", confirmation.GetObservedValue(), expectedSpeed)
			}
			if tc.controlObservedKnown && controlConfirmation.GetObservedEnabled() != expectedAuto {
				t.Fatalf("observed mode = %v, want %v", controlConfirmation.GetObservedEnabled(), expectedAuto)
			}
		})
	}
}
