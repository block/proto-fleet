import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, within } from "storybook/test";
import PerformanceTestsPanel from "./PerformanceTestsPanel";
import type { PerformanceTest, PerformanceTests } from "@/protoOS/api/adapters/performanceTests";

const run: PerformanceTest = {
  id: "test-1",
  definitionId: "settings-1",
  name: "Two power targets",
  requestedAt: new Date("2026-11-16T14:00:00Z"),
  state: "Complete",
  active: false,
  cancelRequested: false,
  progress: "",
  watts: [1000, 1200],
  temperatures: [30],
};
const service: PerformanceTests = {
  list: async () => ({ runs: [run], prepared: [] }),
  getRun: async () => run,
  prepare: async () => {
    throw new Error("Connect to a controller to start a test.");
  },
  start: async () => run,
  discard: async () => {},
  cancel: async () => {},
  points: async () =>
    run.watts.map((targetWatts, index) => ({
      taskId: String(index),
      serverId: "ct1-a",
      ready: true,
      size: 180,
      databaseSize: 8192,
      digest: "",
      state: "",
      targetWatts,
      targetC: 30,
    })),
  read: async ({ targetWatts }) =>
    targetWatts === 1000
      ? { power: 980, hashrate: 40, efficiency: 24.5 }
      : { power: 1190, hashrate: 46, efficiency: 1190 / 46 },
};

const meta = {
  title: "Proto OS/Diagnostic/Hashboard Performance Tests",
  component: PerformanceTestsPanel,
  args: { mac: "02:00:00:00:00:01", serial: "CU1-HB-1", service },
} satisfies Meta<typeof PerformanceTestsPanel>;
export default meta;

export const CompareMeasurements: StoryObj<typeof meta> = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(canvas.getByText("Performance tests"));
    await userEvent.click(await canvas.findByRole("button", { name: "Compare measurements" }));
    await expect(await canvas.findByRole("table", { name: "Measured operating points" })).toBeVisible();
  },
};
