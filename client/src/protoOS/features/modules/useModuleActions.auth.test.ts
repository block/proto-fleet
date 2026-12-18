import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { useModuleActions } from "./useModuleActions";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

const mocks = vi.hoisted(() => ({
  command: vi.fn(),
  telemetry: vi.fn(),
  authErrors: vi.fn(),
  toast: vi.fn(() => 123),
}));
vi.mock("@/shared/features/toaster", () => ({ pushToast: mocks.toast, removeToast: vi.fn() }));
const adapter = { runHashboardAction: mocks.command, getCurrentTelemetry: mocks.telemetry };
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ adapter, isFleetHosted: false }),
}));
vi.mock("@/protoOS/store/hooks/useAuth", () => ({
  useAuthErrors: () => ({ handleAuthErrors: mocks.authErrors }),
}));

beforeEach(() => {
  vi.clearAllMocks();
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

test.each(["timeout", "device change"])("%s during auth refresh prevents a late command retry", async (cancel) => {
  const fixture = tanksFixture(1, 1);
  const state = useMinerStore.getState();
  state.resetDeviceData();
  seedHardware(fixture.hardware);
  state.telemetry.mergeTelemetry(fixture.telemetry);
  const [moduleId] = fixture.topology.modules.keys();
  const { result } = renderHook(() => useModuleActions(fixture.topology));
  mocks.command.mockRejectedValueOnce({ status: 401, error: { message: "Unauthorized" } });
  let finishRefresh!: () => void;
  mocks.authErrors.mockImplementation(
    ({ onSuccess }: { onSuccess: () => Promise<void> }) =>
      new Promise<void>((resolve) => {
        finishRefresh = () => resolve(onSuccess());
      }),
  );
  act(() => result.current.actionsFor([moduleId])[0].onClick());
  let command!: Promise<void>;
  await act(async () => {
    command = result.current.confirm();
  });
  expect(mocks.authErrors).toHaveBeenCalledTimes(1);
  if (cancel === "timeout") {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    expect(mocks.toast).toHaveBeenLastCalledWith(
      expect.objectContaining({ status: "error", message: expect.stringContaining("outcome is unknown") }),
    );
  } else {
    await act(async () => {
      useMinerStore.getState().resetDeviceData();
    });
    expect(result.current.request).toBeUndefined();
  }
  expect(result.current.pending).toBe(false);
  await command;
  await act(async () => {
    finishRefresh();
  });
  expect(mocks.command).toHaveBeenCalledTimes(1);
  expect(mocks.telemetry).not.toHaveBeenCalled();
  expect(mocks.toast).toHaveBeenCalledTimes(cancel === "timeout" ? 2 : 1);
  expect(vi.getTimerCount()).toBe(0);
});
