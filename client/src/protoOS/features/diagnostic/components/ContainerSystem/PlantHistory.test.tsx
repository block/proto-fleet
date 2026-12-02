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
  plant: { observedAtMs: Date.parse("2026-11-20T12:00:00Z") },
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
  fireEvent.click(screen.getByText("Plant diagnostics history"));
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
  expect(screen.getByText("Active at last read · Controller time unavailable")).toBeInTheDocument();

  adapter.telemetryNow.mockReturnValue(plant.observedAtMs);
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await advance(0);
  expect(screen.getByText(`Active at last read · ${observedTime}`)).toBeInTheDocument();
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
  fireEvent.mouseDown(screen.getByRole("button", { name: "Component faults" }));
  await advance(0);
  expect(screen.getByText("Newer fault · Component unknown")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Older events" }));
  await advance(0);
  expect(screen.getByText("Older fault · Component unknown")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Older events" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Newer events" }));
  await advance(0);
  expect(screen.getByText("Newer fault · Component unknown")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Newer events" })).not.toBeInTheDocument();
});

test("keeps undated events visible when the controller cannot supply the next page", async () => {
  adapter.getPlantHistory.mockResolvedValueOnce({ episodes: [] }).mockResolvedValue({
    events: [{ name: "Pump stopped" }],
    eventPagingUnavailable: true,
  });
  render(<PlantHistory />);
  await openHistory();
  fireEvent.mouseDown(screen.getByRole("button", { name: "Plant events" }));
  await advance(0);
  expect(screen.getByText("Pump stopped · Component unknown")).toBeInTheDocument();
  expect(screen.getByText("Time unknown")).toBeInTheDocument();
  expect(screen.getByText("Could not confirm whether older events are available.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Older events" })).not.toBeInTheDocument();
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
    fireEvent.mouseDown(screen.getByRole("button", { name: "Plant events" }));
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

  fireEvent.mouseDown(screen.getByRole("button", { name: "Plant events" }));
  await advance(0);
  fireEvent.mouseDown(screen.getByRole("button", { name: "Alarm history" }));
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
  fireEvent.mouseDown(screen.getByRole("button", { name: "Component faults" }));
  await advance(0);
  expect(screen.getByRole("alert")).toHaveTextContent(
    "Plant event history is unavailable on this connection. No transition journal.",
  );
  expect(screen.getByRole("heading", { name: "Latest component fault readings" })).toBeInTheDocument();

  fireEvent.mouseDown(screen.getByRole("button", { name: "Plant events" }));
  await advance(0);
  expect(screen.getByText("Plant operating context")).toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("No transition journal.");
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(2);

  fireEvent.mouseDown(screen.getByRole("button", { name: "Alarm history" }));
  await advance(0);
  expect(screen.getByText("Valve interlock")).toBeInTheDocument();
  fireEvent.mouseDown(screen.getByRole("button", { name: "Plant events" }));
  await advance(0);
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(3);

  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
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
  expect(screen.getByRole("alert")).toHaveTextContent("Alarm history is unavailable on this connection.");
  fireEvent.mouseDown(screen.getByRole("button", { name: "Plant events" }));
  await advance(0);

  expect(screen.queryByRole("button", { name: "Alarm history" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Component faults" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Plant events" })).not.toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("Plant history is unavailable on this connection.");
  expect(screen.getByRole("heading", { name: "Latest component fault readings" })).toBeInTheDocument();
  expect(screen.getByText("Plant operating context")).toBeInTheDocument();
  expect(adapter.getPlantHistory).toHaveBeenCalledTimes(2);

  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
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
  expect(screen.getByRole("alert")).toHaveTextContent("Alarm history is unavailable");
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
  fireEvent.mouseDown(screen.getByRole("button", { name: "Component faults" }));
  await advance(0);
  expect(screen.getByText(`Observed ${observedTime} · Freshness unknown`)).toBeInTheDocument();

  adapter.telemetryNow.mockImplementation(() => plant.observedAtMs + (Date.now() - BROWSER_TIME));
  await advance(1_000);
  expect(screen.getByText(`Observed ${observedTime}`)).toBeInTheDocument();

  onRender.mockClear();
  await advance(PLANT_OBSERVATION_STALE_MS - 1_000);
  expect(onRender).not.toHaveBeenCalled();
  await advance(1_000);
  expect(screen.getByText(`Observed ${observedTime} · Stale`)).toBeInTheDocument();

  adapter.telemetryNow.mockReturnValue(NaN);
  fireEvent(window, new Event("pageshow"));
  expect(screen.getByText(`Observed ${observedTime} · Freshness unknown`)).toBeInTheDocument();
});
