import { Profiler } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import PlantHistory from "./PlantHistory";
import { PlantHistoryHttpError } from "@/protoOS/api/adapters/mdkV2/plantHistoryErrors";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import { PLANT_OBSERVATION_STALE_MS } from "@/protoOS/features/containerHome/utils/plantAlarms";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";

const { adapter, plant } = vi.hoisted(() => ({
  adapter: {
    getPlantHistory: vi.fn<NonNullable<MinerAdapter["getPlantHistory"]>>(),
    telemetryNow: vi.fn<() => number>(),
  },
  plant: {
    observedAtMs: Date.parse("2026-11-20T12:00:00Z"),
    faults: [{ componentId: "fan-2", code: 7 }],
    setpoints: [{ name: "dry_cooler_auto_temp_c", value: 32, unit: "°C" }],
    operatingParameters: [{ name: "temperature", boundary: "maximum", value: 40, unit: "C" }],
  },
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ adapter, isFleetHosted: true }),
}));
vi.mock("@/protoOS/features/containerHome/hooks/usePlantAlarmOutcome", () => ({
  usePlant: () => plant,
}));

const BROWSER_TIME = Date.parse("2026-11-21T12:00:00Z");
const observedTime = formatActivityTimestamp(plant.observedAtMs / 1000);
const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

async function openHistory() {
  fireEvent.click(screen.getByText("Plant history"));
  await advance(0);
}

beforeEach(() => {
  useMinerStore.getState().resetDeviceData();
  vi.useFakeTimers();
  vi.setSystemTime(BROWSER_TIME);
  adapter.getPlantHistory.mockReset().mockImplementation(async ({ view }) =>
    view === "alarms"
      ? {
          episodes: [
            {
              openingEventId: "1",
              name: "Valve interlock",
              severity: "warning",
              active: true,
              firstSeenTruncated: false,
            },
          ],
        }
      : { events: [] },
  );
  adapter.telemetryNow.mockReset().mockReturnValue(NaN);
});

afterEach(() => vi.useRealTimers());

test("uses the controller time at each successful alarm read", async () => {
  render(<PlantHistory />);
  await openHistory();
  expect(screen.getByText("Last check time unknown.")).toBeInTheDocument();

  adapter.telemetryNow.mockReturnValue(plant.observedAtMs);
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await advance(0);
  expect(screen.getByText(`Last checked ${observedTime}`)).toBeInTheDocument();
});

test("shows the check time once and distinguishes a missing start time from an earlier start", async () => {
  const first = { name: "Pressure alarm", active: true, firstSeenTruncated: true, severity: "warning" as const };
  adapter.getPlantHistory.mockResolvedValue({
    episodes: [first, { ...first, name: "Pump alarm", firstSeenTruncated: false }],
  });
  adapter.telemetryNow.mockReturnValue(plant.observedAtMs);
  render(<PlantHistory />);
  await openHistory();
  expect(screen.getByText(`Last checked ${observedTime}`)).toBeInTheDocument();
  expect(screen.getAllByText("Active at last check")).toHaveLength(2);
  expect(screen.getByText("Already active when records began")).toBeInTheDocument();
  expect(screen.getByText("Start time unknown")).toBeInTheDocument();
});

test("pages fault events using the boundary returned by the controller", async () => {
  const before = "2026-11-20T12:00:01.000123Z";
  adapter.getPlantHistory.mockImplementation(async (request) => {
    if (request.view !== "faults") return { episodes: [] };
    if (request.before === before) return { events: [{ id: "1", name: "Older fault" }] };
    return { events: [{ id: "2", name: "Newer fault" }], nextBefore: before };
  });
  render(<PlantHistory />);
  await openHistory();
  fireEvent.mouseDown(screen.getByRole("button", { name: "Faults" }));
  await advance(0);
  expect(screen.getByText("Newer fault · Component unknown")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Older faults" }));
  await advance(0);
  expect(screen.getByText("Older fault · Component unknown")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Older faults" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Newer faults" }));
  await advance(0);
  expect(screen.getByText("Newer fault · Component unknown")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Newer faults" })).not.toBeInTheDocument();
});

test("uses the selected temperature unit for targets, limits, and both values of a change", async () => {
  adapter.getPlantHistory.mockResolvedValue({ events: [{ name: "Temperature", unit: "°C", previous: 0, value: 32 }] });
  const ui = useMinerStore.getState().ui;
  const original = ui.temperatureUnit;
  try {
    ui.setTemperatureUnit("F");
    render(<PlantHistory />);
    await openHistory();
    fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
    await advance(0);
    fireEvent.click(screen.getByText("Operating settings"));
    expect(screen.getByText("89.6 °F")).toBeVisible();
    expect(screen.getByText("104 °F")).toBeVisible();
    expect(screen.getByText("Changed from 32 °F to 89.6 °F")).toBeVisible();
    act(() => ui.setTemperatureUnit("C"));
    expect(screen.getByText("32 °C")).toBeVisible();
    expect(screen.getByText("40 °C")).toBeVisible();
    expect(screen.getByText("Changed from 0 °C to 32 °C")).toBeVisible();
  } finally {
    act(() => ui.setTemperatureUnit(original));
  }
});

test("keeps undated events visible when the controller cannot supply the next page", async () => {
  adapter.getPlantHistory.mockResolvedValueOnce({ episodes: [] }).mockResolvedValue({
    events: [{ name: "Pump stopped" }],
    eventPagingUnavailable: true,
  });
  render(<PlantHistory />);
  await openHistory();
  fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
  await advance(0);
  expect(screen.getByText("Pump stopped · Component unknown")).toBeInTheDocument();
  expect(screen.getByText("Event time unknown")).toBeInTheDocument();
  expect(screen.getByText("Could not check for older events.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Older events" })).not.toBeInTheDocument();
});

test("keeps undated faults separate and summarizes mixed readings without claiming the fault cleared", async () => {
  const code = { component: "fan-2", name: "fault_code", previous: 7, value: 0 };
  const observedAt = "2026-11-20T12:00:00Z";
  adapter.getPlantHistory.mockResolvedValue({
    events: [code, code, { ...code, observedAt }, { ...code, observedAt, name: "error_bitmap", previous: 0, value: 8 }],
  });
  render(<PlantHistory />);
  await openHistory();
  fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
  await advance(0);
  expect(screen.getAllByText("Fan 2 · Fault cleared")).toHaveLength(2);
  expect(screen.getByText("Fan 2 · Fault readings changed")).toBeInTheDocument();
});

test("shows every event when older firmware repeats or omits identifiers", async () => {
  const errors = vi.spyOn(console, "error");
  try {
    const sameSource = { id: "4", name: "Fault", component: "pump", category: "fault" };
    adapter.getPlantHistory.mockResolvedValue({
      events: [sameSource, { ...sameSource, value: 1 }, { name: "Other" }, { name: "Other" }],
    });
    render(<PlantHistory />);
    await openHistory();
    fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
    await advance(0);
    expect(screen.getAllByText("Fault · pump")).toHaveLength(2);
    expect(screen.getAllByText("Other · Component unknown")).toHaveLength(2);
    adapter.getPlantHistory.mockResolvedValue({ events: [{ ...sameSource, value: 7 }, { name: "Other" }] });
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await advance(0);
    expect(screen.getAllByText("Fault · pump")).toHaveLength(1);
    expect(screen.getAllByText("Other · Component unknown")).toHaveLength(1);
    expect(screen.getByText("7")).toBeInTheDocument();
    expect(errors.mock.calls.flat().join(" ")).not.toMatch(/unique.*key|same key/i);
  } finally {
    errors.mockRestore();
  }
});

const fleetError = "Fleet route temporarily unavailable";
test.each([404, 405, 501])("keeps HTTP %s error detail and retries the read", async (status) => {
  adapter.getPlantHistory.mockRejectedValueOnce(Object.assign(new Error(fleetError), { status }));
  render(<PlantHistory />);
  await openHistory();
  expect(screen.getByRole("alert")).toHaveTextContent(fleetError);

  fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
  await advance(0);
  fireEvent.mouseDown(screen.getByRole("button", { name: "Alarms" }));
  await advance(0);
  expect(screen.getByText("Valve interlock")).toBeInTheDocument();
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(3);
});

test("shares an unsupported event read across views and keeps live readings and manual retry", async () => {
  render(<PlantHistory />);
  await openHistory();
  adapter.getPlantHistory.mockRejectedValueOnce(
    new PlantHistoryHttpError(501, "rest", "unimplemented", "No transition journal."),
  );
  fireEvent.mouseDown(screen.getByRole("button", { name: "Faults" }));
  await advance(0);
  expect(screen.getByRole("alert")).toHaveTextContent(
    "This connection does not provide event history. No transition journal.",
  );
  expect(screen.getByRole("heading", { name: "Latest fault readings" })).toBeInTheDocument();

  fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
  await advance(0);
  expect(screen.getByText("Operating settings")).toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("No transition journal.");
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(2);

  fireEvent.mouseDown(screen.getByRole("button", { name: "Alarms" }));
  await advance(0);
  expect(screen.getByText("Valve interlock")).toBeInTheDocument();
  fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
  await advance(0);
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(3);

  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  await advance(0);
  expect(screen.getByText("No recorded events.")).toBeInTheDocument();
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(4);
});

test("shows one notice and both live sections when neither history method is supported", async () => {
  const unavailable = new PlantHistoryHttpError(404, "connect", "missing-route", "404 page not found");
  adapter.getPlantHistory.mockRejectedValueOnce(unavailable).mockRejectedValueOnce(unavailable);
  render(<PlantHistory />);
  expect(adapter.getPlantHistory).not.toHaveBeenCalled();
  await openHistory();
  expect(screen.getByRole("alert")).toHaveTextContent("This connection does not provide alarm history.");
  fireEvent.mouseDown(screen.getByRole("button", { name: "Events" }));
  await advance(0);

  expect(screen.queryByRole("button", { name: "Alarms" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Faults" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Events" })).not.toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("This connection does not provide plant history.");
  expect(screen.getByRole("heading", { name: "Latest fault readings" })).toBeInTheDocument();
  expect(screen.getByText("Operating settings")).toBeInTheDocument();
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(2);

  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  await advance(0);
  expect(screen.getByText("No recorded events.")).toBeInTheDocument();
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(3);
});

test("checks history again after a device reset and ignores a failure from the old connection", async () => {
  const oldGeneration = useMinerStore.getState().connectionGeneration;
  const unavailable = new PlantHistoryHttpError(404, "connect", "missing-route", "404 page not found");
  adapter.getPlantHistory.mockRejectedValueOnce(unavailable);
  render(<PlantHistory />);
  await openHistory();
  expect(screen.getByRole("alert")).toHaveTextContent("This connection does not provide alarm history");
  act(() => {
    useMinerStore.getState().resetDeviceData();
    useMinerStore.getState().systemInfo.setPlantHistoryFailures(oldGeneration, { alarms: "Old failure" });
  });
  await advance(0);
  expect(screen.getByText("Valve interlock")).toBeInTheDocument();
  expect(useMinerStore.getState().systemInfo.plantHistoryFailures).toEqual({});
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(2);
});

test("updates the observation when freshness changes and keeps it steady between changes", async () => {
  const onRender = vi.fn();
  render(
    <Profiler id="plant-history" onRender={onRender}>
      <PlantHistory />
    </Profiler>,
  );
  await openHistory();
  fireEvent.mouseDown(screen.getByRole("button", { name: "Faults" }));
  await advance(0);
  expect(screen.getByText(`Last reading ${observedTime}. The age of this reading is unknown.`)).toBeInTheDocument();

  adapter.telemetryNow.mockImplementation(() => plant.observedAtMs + (Date.now() - BROWSER_TIME));
  await advance(1_000);
  expect(screen.getByText(`Last reading ${observedTime}`)).toBeInTheDocument();

  onRender.mockClear();
  await advance(PLANT_OBSERVATION_STALE_MS - 1_000);
  expect(onRender).not.toHaveBeenCalled();
  await advance(1_000);
  expect(screen.getByText(`Last reading ${observedTime}. This reading is out of date.`)).toBeInTheDocument();

  adapter.telemetryNow.mockReturnValue(NaN);
  fireEvent(window, new Event("pageshow"));
  expect(screen.getByText(`Last reading ${observedTime}. The age of this reading is unknown.`)).toBeInTheDocument();
});
