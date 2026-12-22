import { render, screen } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";

import Efficiency from "./Efficiency";
import Hashrate from "./Hashrate";
import KpiLineChart from "./KpiLineChart/KpiLineChart";
import PowerUsage from "./PowerUsage";
import Temperature from "./Temperature";
import { getHashboardId, useMinerStore } from "@/protoOS/store";
import { type MetricUnit, ROOT_MODULE_KEY } from "@/protoOS/store/contract";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { seedHashboards } from "@/protoOS/tests/seedMinerStore";

vi.mock("./KpiLineChart/KpiLineChart", () => ({ default: vi.fn(() => null) }));

const history = (units: MetricUnit, avg: number, max: number) => ({
  timeSeries: {
    points: [{ timestampMs: 0, value: avg }],
    aggregates: { avg: { value: avg, units }, max: { value: max, units }, min: { value: 0, units } },
  },
});

beforeEach(() => {
  useMinerStore.setState(useMinerStore.getInitialState(), true);
  useMinerStore.getState().ui.setTemperatureUnit("F");
  seedHashboards([
    { serial: "A", slot: 1 },
    { serial: "B", slot: 2 },
  ]);
  const telemetry = createEmptyTelemetryState();
  telemetry.rollupsByEntity.set(ROOT_MODULE_KEY, {
    hashrate: history("TH/s", 30, 50),
    efficiency: history("J/TH", 15, 25),
    temperature: history("°C", 20, 40),
    power: history("W", 1500, 2500),
  });
  useMinerStore.getState().telemetry.mergeTelemetry(telemetry);
});

test.each([
  { Tab: Hashrate, average: "30.0 TH/s", chart: "TH/s", performer: ["Lowest Performer", "Hashboard 1"] },
  { Tab: Efficiency, average: "15.0 J/TH", chart: "J/TH", performer: ["Lowest Performer", "Hashboard 2"] },
  { Tab: Temperature, average: "68.0 °F", chart: "°F", performer: ["Hottest Hashboard", "Hashboard 1"] },
  { Tab: PowerUsage, average: "1.5 kW", chart: "W", performer: undefined },
])("shows the $chart chart with its summary and performer", ({ Tab, average, chart, performer }) => {
  const telemetry = createEmptyTelemetryState();
  for (const [serial, avg, max] of [
    ["A", 10, 40],
    ["B", 20, 30],
  ] as const) {
    const hashboardId = getHashboardId(serial);
    telemetry.hashboards.set(hashboardId, {
      hashboardId,
      hashrate: history("TH/s", avg, max),
      efficiency: history("J/TH", avg, max),
      temperature: history("°C", avg, max),
    });
  }
  useMinerStore.getState().telemetry.mergeTelemetry(telemetry);

  render(<Tab />);
  const stats = screen.getAllByTestId("stats-item");
  expect(stats[0]).toHaveTextContent("Average");
  expect(stats[0]).toHaveTextContent(average);
  expect(stats).toHaveLength(performer ? 4 : 3);
  performer?.forEach((text) => expect(stats[3]).toHaveTextContent(text));
  expect(vi.mocked(KpiLineChart).mock.lastCall?.[0].units).toBe(chart);
});

test("keeps the lowest performer field but omits the hottest field without board history", () => {
  const { rerender } = render(<Hashrate />);
  expect(screen.getByText("Lowest Performer")).toBeInTheDocument();
  rerender(<Efficiency />);
  expect(screen.getByText("Lowest Performer")).toBeInTheDocument();
  rerender(<Temperature />);
  expect(screen.getAllByTestId("stats-item")).toHaveLength(3);
});
