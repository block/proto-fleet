import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import ContainerDiagnosticView from "./ContainerDiagnosticView";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

const mocks = vi.hoisted(() => ({ getCurrentTelemetry: vi.fn() }));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ adapter: mocks, isFleetHosted: true }),
}));

beforeEach(() => {
  vi.useFakeTimers();
  mocks.getCurrentTelemetry.mockReset().mockResolvedValue(createEmptyTelemetryState());
  const fixture = tanksFixture(6);
  useMinerStore.getState().resetDeviceData();
  seedHardware(fixture.hardware);
  useMinerStore.getState().telemetry.mergeTelemetry(fixture.telemetry);
});

afterEach(() => vi.useRealTimers());

test.each(["All", "Cooling"])(
  "warns about stale readings after a failed %s poll and clears on recovery",
  async (tab) => {
    render(<ContainerDiagnosticView />);
    await act(async () => {});
    if (tab !== "All") {
      fireEvent.mouseDown(screen.getByRole("button", { name: tab }));
      await act(async () => {});
    }
    mocks.getCurrentTelemetry.mockRejectedValueOnce(new Error("Offline"));
    await act(async () => vi.advanceTimersByTimeAsync(15_000));
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Could not refresh container readings. Displayed values may be out of date.",
    );
    expect(screen.getByTestId("container-diagnostics")).toBeInTheDocument();
    await act(async () => vi.advanceTimersByTimeAsync(15_000));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  },
);

test("polls plant-level telemetry only, keeps one poller across tabs, and stops on unmount", async () => {
  const view = render(<ContainerDiagnosticView />);
  await act(async () => {});
  expect(mocks.getCurrentTelemetry).toHaveBeenCalledTimes(1);
  expect(mocks.getCurrentTelemetry.mock.calls[0][0]).toEqual(["miner"]);
  const signal = mocks.getCurrentTelemetry.mock.calls[0][1].signal as AbortSignal;
  // No section needs per-board telemetry any more, so switching tabs neither aborts nor re-polls.
  for (const name of ["Cooling", "Power", "Alarms", "All"]) {
    fireEvent.mouseDown(screen.getByRole("button", { name }));
    await act(async () => {});
  }
  expect(signal.aborted).toBe(false);
  expect(mocks.getCurrentTelemetry).toHaveBeenCalledTimes(1);
  await act(async () => vi.advanceTimersByTimeAsync(15_000));
  expect(mocks.getCurrentTelemetry).toHaveBeenCalledTimes(2);
  expect(mocks.getCurrentTelemetry.mock.calls[1][0]).toEqual(["miner"]);
  const lastSignal = mocks.getCurrentTelemetry.mock.calls[1][1].signal as AbortSignal;
  view.unmount();
  await act(async () => vi.advanceTimersByTimeAsync(30_000));
  expect(lastSignal.aborted).toBe(true);
  expect(mocks.getCurrentTelemetry).toHaveBeenCalledTimes(2);
});

test("unmounting aborts an in-flight snapshot", async () => {
  mocks.getCurrentTelemetry.mockImplementationOnce(() => new Promise(() => {}));
  const view = render(<ContainerDiagnosticView />);
  const signal = mocks.getCurrentTelemetry.mock.calls[0][1].signal as AbortSignal;
  fireEvent.mouseDown(screen.getByRole("button", { name: "Power" }));
  await act(async () => {});
  expect(signal.aborted).toBe(false);
  view.unmount();
  expect(signal.aborted).toBe(true);
});
