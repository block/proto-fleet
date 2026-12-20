import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import PerformanceResults from "./PerformanceResults";
import PerformanceTestsPanel from "./PerformanceTestsPanel";
import type { PerformancePoint, PerformanceTest, PerformanceTests } from "@/protoOS/api/adapters/performanceTests";

const target = { mac: "02:00:00:00:00:01", serial: "CU1-HB-1" };
const definition = { id: "settings-1", name: "1000 W", changesCooling: false };
const queued: PerformanceTest = {
  id: "run-1",
  definitionId: definition.id,
  name: definition.name,
  state: "Queued",
  active: true,
  cancelRequested: false,
  progress: "",
  watts: [1000],
  temperatures: [],
};

const fakeService = (overrides: Partial<PerformanceTests>): PerformanceTests => ({
  list: async () => ({ prepared: [], runs: [] }),
  getRun: async () => queued,
  prepare: async () => definition.id,
  discard: async () => {},
  start: async () => queued,
  cancel: async () => {},
  points: async () => [],
  read: async () => ({ hashrate: 40, power: 980, efficiency: 24.5 }),
  ...overrides,
});

test("retries the same saved start after a lost reply and reopening the section", async () => {
  const user = userEvent.setup();
  let prepared = false;
  let started = false;
  const prepare = vi.fn(async () => {
    prepared = true;
    return definition.id;
  });
  const start = vi
    .fn<PerformanceTests["start"]>()
    .mockRejectedValueOnce(new Error("The start reply did not arrive."))
    .mockImplementation(async () => {
      started = true;
      return queued;
    });
  const service = fakeService({
    prepare,
    start,
    list: async () => ({ prepared: prepared && !started ? [definition] : [], runs: started ? [queued] : [] }),
  });
  render(<PerformanceTestsPanel {...target} service={service} />);

  await user.click(screen.getByText("Performance tests"));
  await user.type(await screen.findByLabelText("Power targets (W)"), "1000");
  const startButton = screen.getByRole("button", { name: "Start test" });
  await user.click(startButton);
  expect(await screen.findByRole("alert")).toHaveTextContent("The start reply did not arrive.");
  expect(screen.queryByRole("button", { name: "Start test" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Start saved test" })).toBeNull();

  const summary = screen.getByText("Performance tests");
  await user.click(summary);
  expect(summary.closest("details")).not.toHaveAttribute("open");
  await user.click(summary);
  const retry = await screen.findByRole("button", { name: "Retry start" });
  await waitFor(() => expect(retry).toBeEnabled());
  await user.click(retry);

  expect(await screen.findByRole("article", { name: "Queued performance test" })).toBeVisible();
  expect(prepare).toHaveBeenCalledTimes(1);
  expect(start.mock.calls).toEqual([
    [definition.id, target],
    [definition.id, target],
  ]);
  expect(screen.queryByRole("button", { name: "Retry start" })).toBeNull();
});

test("discards saved settings after an unconfirmed start", async () => {
  const user = userEvent.setup();
  let saved = true;
  const discard = vi.fn(async () => {
    saved = false;
  });
  const service = fakeService({
    list: async () => ({ runs: [], prepared: saved ? [definition] : [] }),
    start: async () => {
      throw new Error("Start unconfirmed.");
    },
    discard,
  });
  render(<PerformanceTestsPanel {...target} service={service} />);
  await user.click(screen.getByText("Performance tests"));
  await user.click(await screen.findByRole("button", { name: "Start saved test" }));
  await screen.findByText("Start unconfirmed.");
  await user.click(screen.getByRole("button", { name: "Discard saved settings" }));
  expect(discard).toHaveBeenCalledExactlyOnceWith(definition.id, target.serial);
  await waitFor(() => expect(screen.queryByRole("button", { name: "Start saved test" })).toBeNull());
  expect(screen.queryByRole("button", { name: "Retry start" })).toBeNull();
});

test.each([
  [65, 1, "64 power targets", "Power targets (W)"],
  [1, 65, "64 inlet temperature targets", "Inlet targets (°C, optional)"],
  [33, 32, "1,024 or fewer combinations", undefined],
] as const)(
  "explains the target limit before saving %i power and %i temperature targets",
  async (powers, temps, message, field) => {
    const user = userEvent.setup();
    const prepare = vi.fn<PerformanceTests["prepare"]>();
    render(<PerformanceTestsPanel {...target} service={fakeService({ prepare })} />);
    await user.click(screen.getByText("Performance tests"));
    fireEvent.change(await screen.findByLabelText("Power targets (W)"), {
      target: { value: Array(powers).fill(900).join(",") },
    });
    fireEvent.change(screen.getByLabelText("Inlet targets (°C, optional)"), {
      target: { value: Array(temps).fill(30).join(",") },
    });
    await user.click(screen.getByRole("button", { name: "Start test" }));
    if (field) {
      const input = screen.getByLabelText(field);
      expect(input).toHaveFocus();
      expect(input).toBeInvalid();
      expect(input).toHaveAccessibleDescription(expect.stringContaining(message));
    } else {
      expect(await screen.findByRole("alert")).toHaveTextContent(message);
    }
    expect(prepare).not.toHaveBeenCalled();
  },
);

test("shows a duration error on the field and clears it when corrected", async () => {
  const user = userEvent.setup();
  const prepare = vi.fn<PerformanceTests["prepare"]>();
  render(<PerformanceTestsPanel {...target} service={fakeService({ prepare })} />);
  await user.click(screen.getByText("Performance tests"));
  await user.type(await screen.findByLabelText("Power targets (W)"), "1000");
  const duration = screen.getByLabelText("Minutes per point");
  fireEvent.change(duration, { target: { value: "0" } });
  await user.click(screen.getByRole("button", { name: "Start test" }));
  expect(duration).toHaveFocus();
  expect(duration).toHaveAccessibleDescription("Enter a whole number from 1 to 10,080.");
  expect(prepare).not.toHaveBeenCalled();
  fireEvent.change(duration, { target: { value: "5" } });
  expect(duration).toBeValid();
  expect(duration).not.toHaveAccessibleDescription();
});

test("shows a confirmed terminal test even when it is outside the history window", async () => {
  const user = userEvent.setup();
  const service = fakeService({
    list: async () => ({ runs: [], prepared: [definition], historyAtLimit: true }),
    start: async () => ({ ...queued, state: "Canceled", active: false }),
  });
  render(<PerformanceTestsPanel {...target} service={service} />);
  await user.click(screen.getByText("Performance tests"));
  await user.type(await screen.findByLabelText("Power targets (W)"), "1000");
  await user.click(screen.getByRole("button", { name: "Start saved test" }));
  expect(await screen.findByRole("article", { name: "Canceled performance test" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Start saved test" })).toBeNull();
  await waitFor(() => expect(screen.getByRole("button", { name: "Start test" })).toBeEnabled());
});

test("can cancel a known run when both the status and list refresh fail", async () => {
  const user = userEvent.setup();
  const cancel = vi.fn<PerformanceTests["cancel"]>().mockResolvedValue(undefined);
  const list = vi
    .fn<PerformanceTests["list"]>()
    .mockResolvedValueOnce({ prepared: [], runs: [queued] })
    .mockRejectedValue(new Error("History unavailable."));
  const getRun = vi.fn<PerformanceTests["getRun"]>().mockRejectedValue(new Error("Status unavailable."));
  render(<PerformanceTestsPanel {...target} service={fakeService({ list, getRun, cancel })} />);
  await user.click(screen.getByText("Performance tests"));
  await screen.findByText(/Status unavailable/);
  await user.click(screen.getByRole("button", { name: "Refresh tests" }));
  await screen.findByText(/History unavailable/);
  await user.click(screen.getByRole("button", { name: "Cancel test" }));
  expect(cancel).toHaveBeenCalledExactlyOnceWith(queued.id);
});

test("blocks new and saved starts on an older controller but allows cancellation", async () => {
  const user = userEvent.setup();
  const cancel = vi.fn<PerformanceTests["cancel"]>().mockResolvedValue(undefined);
  const service = fakeService({
    cancel,
    list: async () => ({
      prepared: [{ ...definition, id: "settings-2" }],
      runs: [queued],
      startUnavailable: "Update controller firmware to start new performance tests.",
    }),
  });
  render(<PerformanceTestsPanel {...target} service={service} />);

  await user.click(screen.getByText("Performance tests"));
  await user.type(await screen.findByLabelText("Power targets (W)"), "1000");
  expect(screen.getByRole("status")).toHaveTextContent("Update controller firmware");
  expect(screen.getByRole("button", { name: "Start test" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Start saved test" })).toBeDisabled();

  await user.click(screen.getByRole("button", { name: "Cancel test" }));
  expect(cancel).toHaveBeenCalledExactlyOnceWith(queued.id);
});

test("shows the controller's cancellation status when the command reply is lost", async () => {
  const user = userEvent.setup();
  let cancelRequested = false;
  const service = fakeService({
    cancel: async () => {
      cancelRequested = true;
      throw new Error("The cancellation reply did not arrive.");
    },
    list: async () => ({ prepared: [], runs: [{ ...queued, cancelRequested }] }),
  });
  render(<PerformanceTestsPanel {...target} service={service} />);

  await user.click(screen.getByText("Performance tests"));
  await user.click(await screen.findByRole("button", { name: "Cancel test" }));

  expect(await screen.findByText("Cancel requested")).toHaveAttribute("role", "status");
  expect(screen.queryByRole("alert")).toBeNull();
});

test("polls only the known active test and stops when it ends", async () => {
  vi.useFakeTimers();
  try {
    const list = vi.fn<PerformanceTests["list"]>().mockResolvedValue({ prepared: [], runs: [queued] });
    const getRun = vi
      .fn<PerformanceTests["getRun"]>()
      .mockResolvedValueOnce({ ...queued, state: "Running", progress: "Measuring point 1" })
      .mockResolvedValue({ ...queued, state: "Complete", active: false });
    render(<PerformanceTestsPanel {...target} service={fakeService({ list, getRun })} />);

    fireEvent.click(screen.getByText("Performance tests"));
    await act(async () => vi.advanceTimersByTimeAsync(1));
    expect(screen.getByRole("article", { name: "Running performance test" })).toBeVisible();
    expect(getRun).toHaveBeenCalledExactlyOnceWith(target.serial, queued.id, expect.any(AbortSignal));

    await act(async () => vi.advanceTimersByTimeAsync(10_000));
    expect(screen.getByRole("article", { name: "Complete performance test" })).toBeVisible();
    await act(async () => vi.advanceTimersByTimeAsync(30_000));
    expect(getRun).toHaveBeenCalledTimes(2);
    expect(list).toHaveBeenCalledTimes(1);
  } finally {
    vi.useRealTimers();
  }
});

test("shows the refreshed list status while the newer test read is pending", async () => {
  const user = userEvent.setup();
  const running = { ...queued, state: "Running" };
  const list = vi
    .fn<PerformanceTests["list"]>()
    .mockResolvedValueOnce({ prepared: [], runs: [queued] })
    .mockResolvedValue({ prepared: [], runs: [running] });
  const getRun = vi
    .fn<PerformanceTests["getRun"]>()
    .mockResolvedValueOnce(queued)
    .mockImplementation(() => new Promise(() => {}));
  render(<PerformanceTestsPanel {...target} service={fakeService({ list, getRun })} />);

  await user.click(screen.getByText("Performance tests"));
  await waitFor(() => expect(getRun).toHaveBeenCalledTimes(1));
  expect(screen.getByRole("article", { name: "Queued performance test" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Refresh tests" }));

  expect(await screen.findByRole("article", { name: "Running performance test" })).toBeVisible();
});

test("confirms a start with the run list when the controller loses the start reply", async () => {
  const user = userEvent.setup();
  let started = false;
  const service = fakeService({
    start: async () => {
      started = true;
      throw new Error("The start reply did not arrive.");
    },
    list: async () => ({ prepared: [], runs: started ? [queued] : [] }),
  });
  render(<PerformanceTestsPanel {...target} service={service} />);

  await user.click(screen.getByText("Performance tests"));
  await user.type(await screen.findByLabelText("Power targets (W)"), "1000");
  await user.click(screen.getByRole("button", { name: "Start test" }));

  expect(await screen.findByRole("article", { name: "Queued performance test" })).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("button", { name: "Retry start" })).toBeNull();
});

const makePoints = (length: number): PerformancePoint[] =>
  Array.from({ length }, (_, i) => ({
    taskId: String(i),
    serverId: "ct1-a",
    ready: true,
    size: 180,
    databaseSize: 8192,
    digest: "",
    state: i === 16 ? "Canceled during measurement." : "",
    targetWatts: 100 + i,
    targetC: 30,
  }));

test("shows why a recorded point has no measurements", async () => {
  const service = fakeService({
    points: async () => makePoints(1),
    read: async () => ({ note: "The controller recorded no samples." }),
  });
  render(<PerformanceResults run={{ ...queued, state: "Complete", active: false }} service={service} />);
  expect(await screen.findByRole("cell", { name: "The controller recorded no samples." })).toBeVisible();
});

test("keeps recorded values and their cancellation status through a refresh failure", async () => {
  const user = userEvent.setup();
  const points = vi
    .fn<PerformanceTests["points"]>()
    .mockResolvedValueOnce(makePoints(18))
    .mockRejectedValueOnce(new Error("Could not read the result list."))
    .mockResolvedValueOnce(makePoints(9));
  render(
    <PerformanceResults
      run={{ ...queued, state: "Canceled", active: false }}
      service={fakeService({
        points,
        read: async (point) => {
          if (point.taskId === "17") throw new Error("Could not read this file.");
          return { hashrate: 40, power: 980, efficiency: 24.5 };
        },
      })}
    />,
  );

  await screen.findByRole("table", { name: "Measured operating points" });
  expect(screen.queryByRole("columnheader", { name: "Status" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Retry results" })).toBeNull();
  const next = screen.getByRole("button", { name: "Next points" });
  await user.click(next);
  await user.click(next);
  const lastPoint = await screen.findByRole("row", { name: /116 30 40 980 24.5 Canceled during measurement/ });
  expect(screen.getByRole("columnheader", { name: "Status" })).toBeVisible();
  const refresh = screen.getByRole("button", { name: "Retry results" });
  await user.click(refresh);

  expect(await screen.findByRole("alert")).toHaveTextContent("These results may be out of date.");
  expect(lastPoint).toBeVisible();
  expect(screen.getByText("Page 3 of 3")).toBeVisible();

  await user.click(refresh);
  expect(await screen.findByText("Page 2 of 2")).toBeVisible();
  expect(await screen.findByRole("row", { name: "108 30 40 980 24.5" })).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Previous points" }));
  const table = await screen.findByRole("table", { name: "Measured operating points" });
  expect(within(table).getByRole("row", { name: "100 30 40 980 24.5" })).toBeVisible();
});
