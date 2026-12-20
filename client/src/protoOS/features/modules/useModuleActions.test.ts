import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { useModuleActions } from "./useModuleActions";
import type { HashboardActionResult } from "@/protoOS/api/adapters/types";
import { useResetDeviceStateOnMinerChange } from "@/protoOS/contexts/MinerHostingContext/useResetDeviceStateOnMinerChange";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import type { TelemetryState } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";
import type { AdapterPolicy } from "@/shared/types/adapterPolicy";
import { createDeferred } from "@/tests/deferred";

const mocks = vi.hoisted(() => ({
  command: vi.fn(),
  toast: vi.fn(() => 123),
  removeToast: vi.fn(),
  telemetry: vi.fn(),
  policy: undefined as AdapterPolicy | undefined,
}));
vi.mock("@/shared/features/toaster", () => ({ pushToast: mocks.toast, removeToast: mocks.removeToast }));
const adapter = { runHashboardAction: mocks.command, getCurrentTelemetry: mocks.telemetry };
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ adapter, adapterPolicy: mocks.policy }),
}));
vi.mock("@/protoOS/store/hooks/useAuthRetry", () => ({
  useAuthRetry:
    () =>
    async ({
      request,
      onSuccess,
      onError,
      signal,
    }: {
      request: (params: unknown) => Promise<unknown>;
      onSuccess: (result: unknown) => Promise<void>;
      onError: () => void;
      signal: AbortSignal;
    }) => {
      try {
        await onSuccess(await request({ signal }));
      } catch {
        onError();
      }
    },
}));
beforeEach(() => {
  vi.clearAllMocks();
  mocks.policy = undefined;
});
afterEach(() => vi.useRealTimers());

const withoutStartStop = () => {
  const fixture = tanksFixture(2, 2);
  const [first] = fixture.topology.modules.values();
  first.capabilities = { commands: { ...first.capabilities.commands, startStop: "unsupported" } };
  return fixture;
};

const setup = (fixture = tanksFixture(2, 2), minerKey?: string) => {
  const state = useMinerStore.getState();
  state.resetDeviceData(minerKey);
  seedHardware(fixture.hardware);
  state.telemetry.mergeTelemetry(fixture.telemetry);
  mocks.command.mockResolvedValue({ accepted: 3, failures: [] });
  mocks.telemetry.mockResolvedValue(fixture.telemetry);
  const [first, second] = fixture.topology.modules.values();
  const { result, unmount } = renderHook(() => useModuleActions(fixture.topology));
  const open = (action: "start" | "stop") => {
    const menu = result.current.actionsFor([first.id]);
    act(() => menu.find((item) => item.testId === `module-action-${action}`)!.onClick());
  };
  return { first, second, telemetry: fixture.telemetry, result, unmount, open };
};

const expectErrorToast = (message: string) => {
  expect(mocks.toast).toHaveBeenLastCalledWith(
    expect.objectContaining({ status: "error", ttl: false, message: expect.stringContaining(message) }),
  );
};

test("a failed command replaces the progress toast with an error", async () => {
  const { result, open } = setup();
  mocks.command.mockRejectedValueOnce(new Error("offline"));
  open("stop");
  await act(() => result.current.confirm());
  expect(result.current.request).toBeUndefined();
  expect(mocks.removeToast).toHaveBeenCalledWith(123);
  expectErrorToast("Could not complete the command");
  expect(mocks.telemetry).not.toHaveBeenCalled();
});

test("a stalled command times out and ignores a late result", async () => {
  vi.useFakeTimers();
  const { result, open } = setup();
  const response = createDeferred<HashboardActionResult>();
  mocks.command.mockReturnValue(response.promise);
  open("stop");
  let command!: Promise<void>;
  act(() => {
    command = result.current.confirm();
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000);
  });
  expect(result.current.pending).toBe(false);
  expectErrorToast("timed out");
  expect(mocks.command.mock.calls[0][2].signal.aborted).toBe(true);
  await command;
  await act(async () => {
    response.resolve({ accepted: 3, failures: [] });
  });
  expect(mocks.toast).toHaveBeenCalledTimes(2);
  expect(mocks.telemetry).not.toHaveBeenCalled();
  expect(mocks.command).toHaveBeenCalledTimes(1);
  expect(vi.getTimerCount()).toBe(0);
  expect(result.current.request).toBeUndefined();
});

test("a stalled refresh preserves accepted results and ignores late telemetry", async () => {
  vi.useFakeTimers();
  const { result, open } = setup();
  const response = createDeferred<TelemetryState>();
  mocks.telemetry.mockReturnValue(response.promise);
  open("stop");
  let command!: Promise<void>;
  await act(async () => {
    command = result.current.confirm();
  });
  expect(result.current.request).toBeUndefined();
  expect(result.current.pending).toBe(true);
  expect(mocks.toast).toHaveBeenLastCalledWith(expect.objectContaining({ status: "loading" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15_000);
  });
  expect(result.current.pending).toBe(false);
  expectErrorToast("stop mining on 1 module. Could not refresh module status.");
  expect(mocks.telemetry.mock.calls[0][1].signal.aborted).toBe(true);
  await command;
  const telemetry = useMinerStore.getState().telemetry;
  await act(async () => {
    response.resolve(tanksFixture(1, 1).telemetry);
  });
  expect(useMinerStore.getState().telemetry).toBe(telemetry);
  expect(mocks.command).toHaveBeenCalledTimes(1);
  expect(vi.getTimerCount()).toBe(0);
});

test("leaving a module keeps the command active and reports its result once", async () => {
  const { result, first, unmount, open } = setup();
  const response = createDeferred<HashboardActionResult>();
  mocks.command.mockReturnValue(response.promise);
  open("stop");
  let command!: Promise<void>;
  act(() => {
    command = result.current.confirm();
  });
  unmount();
  expect(mocks.command.mock.calls[0][2].signal.aborted).toBe(false);
  expect(mocks.toast).toHaveBeenCalledWith(expect.objectContaining({ status: "loading", ttl: false }));
  const list = renderHook(() => useModuleActions(useMinerStore.getState().hardware.topology));
  const stop = () => list.result.current.actionsFor([first.id])[0];
  expect(stop().disabled).toBe(true);
  act(() => stop().onClick());
  expect(list.result.current.request).toBeUndefined();
  await act(async () => {
    response.resolve({ accepted: 3, failures: [] });
    await command;
  });
  expect(stop().disabled).toBe(false);
  expect(mocks.command).toHaveBeenCalledTimes(1);
  expect(mocks.telemetry).toHaveBeenCalledTimes(1);
  expect(mocks.toast).toHaveBeenCalledTimes(2);
  expect(mocks.toast).toHaveBeenLastCalledWith(
    expect.objectContaining({ status: "success", message: expect.stringContaining("stop mining on 1 module.") }),
  );
  act(() => useMinerStore.getState().resetDeviceData());
  expect(mocks.removeToast).toHaveBeenCalledWith(123);
});

test("reopening the same Fleet container retains the command but does not write to the new connection", async () => {
  const key = "/api-proxy/miners/a";
  const { result, unmount, open } = setup(tanksFixture(1, 1), key);
  const response = createDeferred<HashboardActionResult>();
  mocks.command.mockReturnValue(response.promise);
  open("stop");
  let command!: Promise<void>;
  act(() => {
    command = result.current.confirm();
  });
  unmount();
  mocks.removeToast.mockClear();
  const generation = useMinerStore.getState().connectionGeneration;
  const reopened = renderHook(() => useResetDeviceStateOnMinerChange(key));
  expect(useMinerStore.getState().connectionGeneration).toBeGreaterThan(generation);
  expect(mocks.command.mock.calls[0][2].signal.aborted).toBe(false);
  expect(mocks.removeToast).not.toHaveBeenCalled();
  await act(async () => {
    response.resolve({ accepted: 3, failures: [] });
    await command;
  });
  expect(mocks.command).toHaveBeenCalledTimes(1);
  expect(mocks.telemetry).not.toHaveBeenCalled();
  expect(mocks.toast).toHaveBeenLastCalledWith(
    expect.objectContaining({ status: "success", message: expect.stringContaining("stop mining on 1 module.") }),
  );
  reopened.unmount();
  mocks.removeToast.mockClear();
  renderHook(() => useResetDeviceStateOnMinerChange(key));
  expect(mocks.removeToast).not.toHaveBeenCalled();
  renderHook(() => useResetDeviceStateOnMinerChange("/api-proxy/miners/b"));
  expect(mocks.removeToast).toHaveBeenCalledWith(123);
});

test("a timeout after navigation reports the unknown outcome and releases the command", async () => {
  vi.useFakeTimers();
  const { result, unmount, open } = setup();
  mocks.command.mockImplementation(() => new Promise(() => {}));
  open("stop");
  act(() => {
    void result.current.confirm();
  });
  unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000);
  });
  expect(mocks.toast).toHaveBeenCalledTimes(2);
  expect(mocks.toast).toHaveBeenLastCalledWith(
    expect.objectContaining({ status: "error", ttl: false, message: expect.stringContaining("outcome is unknown") }),
  );
  expect(mocks.command.mock.calls[0][2].signal.aborted).toBe(true);
  expect(vi.getTimerCount()).toBe(0);
  expect(mocks.telemetry).not.toHaveBeenCalled();
});

test("confirmation preserves the exact row target and reports partial results", async () => {
  const { result, open } = setup();
  open("stop");
  mocks.command.mockResolvedValue({ accepted: 2, failures: [{ identifier: "board", message: "disconnected" }] });
  await act(() => result.current.confirm());
  expect(mocks.command).toHaveBeenCalledExactlyOnceWith(
    "stop",
    ["T1-M1-HB1", "T1-M1-HB2", "T1-M1-HB3"],
    expect.anything(),
  );
  expectErrorToast("2 of 3 hashboards. board: disconnected");
});

test.each(["removed", "replaced"])("rejects a stale confirmation when a board is %s", async (change) => {
  const { first, result, open } = setup();
  open("stop");
  const updated = tanksFixture(2, 2);
  const id = first.hashboardIds[0];
  if (change === "removed") updated.topology.hashboards.delete(id);
  else updated.topology.hashboards.get(id)!.identity = { kind: "serial", value: "replacement" };
  act(() => seedHardware(updated.hardware));
  await act(() => result.current.confirm());
  expect(mocks.command).not.toHaveBeenCalled();
  expectErrorToast("selected modules changed");
});

test("start and stop are disabled when a selected module does not support start-stop commands", () => {
  const { first, result } = setup(withoutStartStop());

  const actions = result.current.actionsFor([first.id]);

  expect(actions.find((action) => action.testId === "module-action-start")?.disabled).toBe(true);
  expect(actions.find((action) => action.testId === "module-action-stop")?.disabled).toBe(true);
  expect(actions.find((action) => action.testId === "module-action-identify")?.disabled).toBe(false);
});

test("explains an empty module in single and bulk selections", () => {
  const fixture = tanksFixture(1, 3);
  const [empty, , incomplete] = fixture.topology.modules.values();
  empty.hashboardIds = [];
  incomplete.hashboardIds = [];
  incomplete.incompleteHashboardMap = true;
  const { first, second, result } = setup(fixture);
  const stop = (ids: string[]) => result.current.actionsFor(ids).find((item) => item.testId === "module-action-stop");
  const emptyActions = result.current.actionsFor([first.id]);
  expect(emptyActions.map(({ label }) => label)).toEqual(expect.arrayContaining(["Isolate", "Remove isolation"]));
  for (const item of emptyActions) {
    expect(item).toMatchObject({ disabled: true, disabledReason: "This module has no hashboards." });
  }
  expect(stop([first.id, second.id])).toMatchObject({
    disabled: true,
    disabledReason: "A selected module has no hashboards.",
  });
  expect(stop([incomplete.id])?.disabledReason).toBe("Check the identity and location of each selected hashboard.");
  expect(stop([second.id])?.disabled).toBe(false);
});

test("the host policy splits identify from the mining actions", () => {
  mocks.policy = { allowed: new Set(["identify"]) };
  const { first, result } = setup();
  expect(result.current.actionsFor([first.id]).map((action) => action.label)).toEqual([
    "Blink LEDs",
    "Stop blinking LEDs",
  ]);
});

test("hides all commands for a read-only host", () => {
  mocks.policy = { allowed: new Set() };
  const { first, result } = setup();
  expect(result.current.actionsFor([first.id])).toEqual([]);
});

test("offers isolation changes for the selected boards and both options when isolation is unknown", () => {
  const { first, second, result, telemetry } = setup();
  for (const module of [first, second]) {
    for (const id of module.hashboardIds) {
      const board = telemetry.hashboards.get(id)!;
      telemetry.hashboards.set(id, { ...board, isolated: module === second });
    }
  }
  act(() => useMinerStore.getState().telemetry.mergeTelemetry(telemetry));
  const labels = (ids: string[]) => result.current.actionsFor(ids).map(({ label }) => label);
  const common = ["Stop mining", "Start mining", "Blink LEDs", "Stop blinking LEDs"];
  expect(labels([first.id])).toEqual([...common, "Isolate"]);
  expect(labels([second.id])).toEqual([...common, "Remove isolation"]);
  expect(labels([first.id, second.id])).toEqual([...common, "Isolate", "Remove isolation"]);
  const peer = first.hashboardIds[0];
  telemetry.hashboards.set(peer, { ...telemetry.hashboards.get(peer)!, isolated: undefined });
  act(() => useMinerStore.getState().telemetry.mergeTelemetry(telemetry));
  expect(labels([first.id])).toEqual([...common, "Isolate", "Remove isolation"]);
});

test("capability changes after confirmation opens prevent the command", async () => {
  const { result, open } = setup();
  open("start");
  act(() => seedHardware(withoutStartStop().hardware));

  await act(() => result.current.confirm());

  expect(mocks.command).not.toHaveBeenCalled();
  expectErrorToast("selected modules changed");
});

test("rejects a confirmation if the same module and boards move to another position", async () => {
  const { first, second, result, open } = setup();
  open("stop");
  const updated = tanksFixture(2, 2);
  updated.topology.modules.get(first.id)!.location = second.location;
  updated.topology.modules.get(second.id)!.location = first.location;
  act(() => seedHardware(updated.hardware));
  await act(() => result.current.confirm());
  expect(mocks.command).not.toHaveBeenCalled();
  expectErrorToast("selected modules changed");
});

test("duplicate confirmation cannot replay a pending command; failed refresh does not replay it", async () => {
  const { result, open } = setup();
  const response = createDeferred<HashboardActionResult>();
  mocks.command.mockReturnValue(response.promise);
  mocks.telemetry.mockRejectedValue(new Error("refresh failed"));
  open("stop");
  let pending!: Promise<void>;
  act(() => {
    pending = result.current.confirm();
  });
  await act(() => result.current.confirm());
  await act(async () => {
    response.resolve({ accepted: 3, failures: [] });
    await pending;
  });
  expect(mocks.command).toHaveBeenCalledTimes(1);
  expectErrorToast("stop mining on 1 module. Could not refresh module status.");
});

test.each([undefined, "/api-proxy/miners/a"])(
  "device changes abort pending work and discard its result (%s)",
  async (key) => {
    const { result, open } = setup(tanksFixture(1, 1), key);
    const response = createDeferred<HashboardActionResult>();
    mocks.command.mockReturnValue(response.promise);
    open("stop");
    let pending!: Promise<void>;
    act(() => {
      pending = result.current.confirm();
    });
    act(() => useMinerStore.getState().resetDeviceData(key && "/api-proxy/miners/b"));
    await act(async () => {
      response.resolve({ accepted: 3, failures: [] });
      await pending;
    });
    expect(mocks.command.mock.calls[0][2].signal.aborted).toBe(true);
    expect(mocks.telemetry).not.toHaveBeenCalled();
    expect(result.current.request).toBeUndefined();
  },
);
