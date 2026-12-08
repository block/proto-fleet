import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { useMiningGroupState } from "./useMiningGroupState";
import { GetStateResponseSchema } from "@/protoFleet/api/generated/mininggroups/v1/mininggroups_pb";

const getState = vi.hoisted(() => vi.fn());
vi.mock("@/protoFleet/api/clients", () => ({ miningGroupsClient: { getState } }));
const enabled = create(GetStateResponseSchema, { supported: true, enabled: true });
beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(Math, "random").mockReturnValue(0.5);
  getState.mockReset().mockResolvedValue(enabled);
});
afterEach(() => vi.useRealTimers());

it("loads mode before opening and shares an in-flight request between rows", async () => {
  const first = renderHook(() => useMiningGroupState("ct1", false));
  const second = renderHook(() => useMiningGroupState("ct1", false));
  await act(async () => {});
  expect(getState).toHaveBeenCalledTimes(1);
  expect(first.result.current.state).toBe(enabled);
  expect(second.result.current.state).toBe(enabled);
  await act(async () => vi.advanceTimersByTime(8000));
  expect(getState).toHaveBeenCalledTimes(1);
});

it("retains known mode through failed refreshes and applies a later mode change", async () => {
  const { result } = renderHook(() => useMiningGroupState("ct1", true));
  await act(async () => {});
  getState.mockRejectedValue(new Error("unavailable"));
  await act(async () => vi.advanceTimersByTime(8000));
  expect(result.current.state).toBe(enabled);
  const disabled = create(GetStateResponseSchema, { supported: true, enabled: false });
  getState.mockResolvedValue(disabled);
  await act(async () => vi.advanceTimersByTime(4000));
  expect(result.current.state).toBe(disabled);
});

it("clears mode on a device change and ignores an old in-flight response", async () => {
  let resolve!: (value: typeof enabled) => void;
  getState.mockReturnValueOnce(
    new Promise((done) => {
      resolve = done;
    }),
  );
  const { result, rerender } = renderHook(({ id }) => useMiningGroupState(id, true), { initialProps: { id: "old" } });
  getState.mockRejectedValue(new Error("unavailable"));
  rerender({ id: "new" });
  await act(async () => resolve(enabled));
  expect(result.current.state).toBeUndefined();
});

it("does not request mode without permission and clears it when access is removed", async () => {
  const { result, rerender } = renderHook(({ permitted }) => useMiningGroupState("ct1", true, permitted), {
    initialProps: { permitted: false },
  });
  expect(getState).not.toHaveBeenCalled();
  rerender({ permitted: true });
  await act(async () => {});
  expect(result.current.state).toBe(enabled);
  rerender({ permitted: false });
  expect(result.current.state).toBeUndefined();
});

it("stops closed-menu recovery after pool actions become available", async () => {
  getState.mockRejectedValueOnce(new Error("offline"));
  const { result } = renderHook(() => useMiningGroupState("ct1", false, true, true));
  await act(async () => {});
  await act(async () => vi.advanceTimersByTimeAsync(4000));
  expect(result.current.state).toBe(enabled);
  await act(async () => vi.advanceTimersByTimeAsync(60_000));
  expect(getState).toHaveBeenCalledTimes(2);
});

it("pauses recovery while hidden and resumes when visible", async () => {
  const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
  try {
    renderHook(() => useMiningGroupState("ct1", false, true, true));
    await act(async () => vi.advanceTimersByTimeAsync(60_000));
    expect(getState).not.toHaveBeenCalled();
    visibility.mockReturnValue("visible");
    await act(async () => document.dispatchEvent(new Event("visibilitychange")));
    expect(getState).toHaveBeenCalledTimes(1);
  } finally {
    visibility.mockRestore();
  }
});

it("does not retry an unsupported container while closed", async () => {
  getState.mockResolvedValue(create(GetStateResponseSchema, { supported: false }));
  renderHook(() => useMiningGroupState("ct1", false, true, true));
  await act(async () => vi.advanceTimersByTimeAsync(120_000));
  expect(getState).toHaveBeenCalledTimes(1);
});
