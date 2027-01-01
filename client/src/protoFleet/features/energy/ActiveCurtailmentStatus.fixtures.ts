import type { ActiveCurtailmentEvent, CurtailmentFailures } from "@/protoFleet/api/curtailmentTypes";

export const curtailingCurtailmentEvent: ActiveCurtailmentEvent = {
  reason: "ERCOT ERS obligation",
  state: "active",
  scopeLabel: "Rockdale, TX",
  sourceLabel: "Manual",
  isAutomationOwned: false,
  selectedMiners: 18,
  estimatedReductionKw: 60.2,
  targetKw: 60,
  observedReductionKw: 59.4,
  remainingPowerKw: 132.5,
  restoreBatchSize: 10,
  restoreBatchIntervalSec: 120,
  rollups: [
    { state: "confirmed", count: 16 },
    { state: "dispatched", count: 1 },
    { state: "drifted", count: 1 },
    { state: "resolved", count: 0 },
    { state: "restoreFailed", count: 0 },
  ],
};

export const curtailedCurtailmentEvent: ActiveCurtailmentEvent = {
  ...curtailingCurtailmentEvent,
  observedReductionKw: curtailingCurtailmentEvent.targetKw ?? curtailingCurtailmentEvent.estimatedReductionKw,
  remainingPowerKw: 131.9,
  rollups: [{ state: "confirmed", count: curtailingCurtailmentEvent.selectedMiners }],
};

export const restoringCurtailmentEvent: ActiveCurtailmentEvent = {
  ...curtailingCurtailmentEvent,
  state: "restoring",
  rollups: [
    { state: "resolved", count: 8 },
    { state: "confirmed", count: 9 },
    { state: "restoreFailed", count: 1 },
  ],
};

export const restoredCurtailmentEvent: ActiveCurtailmentEvent = {
  ...curtailingCurtailmentEvent,
  state: "completed",
  observedReductionKw: 0,
  remainingPowerKw: 191.9,
  endedAt: "2026-04-30T14:08:00-04:00",
  rollups: [{ state: "resolved", count: curtailingCurtailmentEvent.selectedMiners }],
};

export const restoreIncompleteCurtailmentEvent: ActiveCurtailmentEvent = {
  ...restoredCurtailmentEvent,
  state: "completedWithFailures",
  rollups: [
    { state: "resolved", count: 17 },
    { state: "restoreFailed", count: 1 },
  ],
  failures: {
    count: 1,
    reasons: [{ phase: "restore", reason: "no confirmation from telemetry", count: 1, deviceNames: ["Rig B-12-04"] }],
  },
};

export const curtailmentFailures: CurtailmentFailures = {
  count: 5,
  reasons: [
    {
      phase: "curtail",
      reason: "the Fleet Node needs an update before the next event",
      count: 4,
      deviceNames: ["CT1 East", "CT1 North", "CT1 South"],
    },
    {
      phase: "curtail",
      reason: "the container stopped, but isolated boards still mine",
      count: 1,
      deviceNames: ["CT1 West"],
    },
  ],
};
