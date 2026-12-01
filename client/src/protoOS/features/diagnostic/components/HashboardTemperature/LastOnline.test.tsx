import { act, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";

import LastOnline from "./LastOnline";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import type { HashboardTelemetry } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";

const mocks = vi.hoisted(() => ({
  getBoardLastOnline: vi.fn<NonNullable<MinerAdapter["getBoardLastOnline"]>>(),
  telemetryNow: vi.fn<() => number>(),
}));
const adapter = { getBoardLastOnline: mocks.getBoardLastOnline, telemetryNow: mocks.telemetryNow };
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: () => ({ adapter }) }));

const MAC = "02:00:00:00:00:0a";
const OTHER_MAC = "02:00:00:00:00:0b";
const NOW = Date.parse("2026-11-17T00:00:00.000Z");
const RETAINED_AT = "2026-11-16T00:00:00.000Z";
const hashboardId = getHashboardId(MAC);

const store = () => useMinerStore.getState();
const board = () => store().telemetry.hashboards.get(hashboardId);
const retained = () => store().telemetry.retainedBoardOnlineTimes.get(hashboardId);
const report = (fields: Partial<HashboardTelemetry>) => {
  const snapshot = createEmptyTelemetryState();
  snapshot.hashboards.set(hashboardId, { hashboardId, ...fields });
  store().telemetry.mergeTelemetry(snapshot);
};

describe("LastOnline", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    store().resetDeviceData();
    mocks.telemetryNow.mockReturnValue(NOW);
    mocks.getBoardLastOnline.mockResolvedValue(Date.parse(RETAINED_AT));
  });

  it.each([{ disconnected: true }, { disconnected: true, unverifiedLastOnlineAt: NOW + 60_000 }])(
    "loads retained health for an offline board without usable evidence",
    async (telemetry) => {
      report(telemetry);
      render(<LastOnline mac={MAC} />);

      expect(mocks.getBoardLastOnline).toHaveBeenCalledWith(MAC, { signal: expect.any(AbortSignal) });
      expect(await screen.findByRole("time")).toHaveAttribute("datetime", RETAINED_AT);
      expect(screen.getByText(/Last confirmed online/)).toHaveTextContent("stale reading");
      expect(board()?.healthObservedAt).toBeUndefined();
    },
  );

  it("prefers newer live evidence and keeps the retained time through a read failure", async () => {
    render(<LastOnline mac={MAC} />);
    expect(await screen.findByRole("time")).toHaveAttribute("datetime", RETAINED_AT);
    expect(board()).toBeUndefined();

    act(() => report({ lastOnlineAt: NOW, healthObservedAt: NOW, disconnected: false }));
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(NOW).toISOString());
    expect(mocks.getBoardLastOnline).toHaveBeenCalledTimes(1);

    mocks.getBoardLastOnline.mockRejectedValueOnce(new Error("unavailable")).mockResolvedValueOnce(undefined);
    act(() => report({ healthObservedAt: undefined, disconnected: true }));
    const retry = await screen.findByRole("button", { name: "Retry last confirmed online" });
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(NOW).toISOString());

    await userEvent.click(retry);
    expect(mocks.getBoardLastOnline).toHaveBeenCalledTimes(3);
    expect(screen.queryByRole("button", { name: "Retry last confirmed online" })).toBeNull();
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(NOW).toISOString());
  });

  it("rechecks retained evidence when a board disconnects without controller time", async () => {
    mocks.telemetryNow.mockReturnValue(NaN);
    mocks.getBoardLastOnline.mockResolvedValueOnce(undefined);
    report({ disconnected: false });
    render(<LastOnline mac={MAC} />);
    expect(screen.getByText(/Last confirmed online/)).toHaveTextContent("Unknown");
    expect(mocks.getBoardLastOnline).toHaveBeenCalledTimes(1);

    act(() => report({ disconnected: true }));
    expect(await screen.findByRole("time")).toHaveAttribute("datetime", RETAINED_AT);
    expect(screen.getByText(/Last confirmed online/)).toHaveTextContent("age unknown");
    expect(mocks.getBoardLastOnline).toHaveBeenCalledTimes(2);
  });

  it("discards a late result when the selection changes", async () => {
    let finish: (value: number) => void = () => {};
    mocks.getBoardLastOnline
      .mockImplementationOnce(() => new Promise((resolve) => (finish = resolve)))
      .mockResolvedValueOnce(undefined);
    const { rerender } = render(<LastOnline mac={MAC} />);
    const signal = mocks.getBoardLastOnline.mock.calls[0][1]?.signal;
    rerender(<LastOnline mac={OTHER_MAC} />);
    expect(signal?.aborted).toBe(true);
    expect(mocks.getBoardLastOnline).toHaveBeenLastCalledWith(OTHER_MAC, { signal: expect.any(AbortSignal) });

    await act(async () => finish(Date.parse(RETAINED_AT)));
    expect(board()).toBeUndefined();
    expect(retained()).toBeUndefined();
    expect(screen.queryByRole("time")).toBeNull();
    expect(screen.getByText(/Last confirmed online/)).toHaveTextContent("Unknown");
  });

  it("discards a late result after a device reset, even for the same MAC", async () => {
    let finish: (value: number) => void = () => {};
    mocks.getBoardLastOnline
      .mockImplementationOnce(() => new Promise((resolve) => (finish = resolve)))
      .mockResolvedValueOnce(undefined);
    render(<LastOnline mac={MAC} />);
    const signal = mocks.getBoardLastOnline.mock.calls[0][1]?.signal;

    await act(async () => {
      store().resetDeviceData();
      finish(Date.parse(RETAINED_AT));
    });
    expect(signal?.aborted).toBe(true);
    expect(board()).toBeUndefined();
    expect(retained()).toBeUndefined();
    expect(screen.queryByRole("time")).toBeNull();
  });

  it.each([
    { timestamp: Date.parse(RETAINED_AT), valid: true },
    { timestamp: NOW + 60_000, valid: false },
  ])("verifies a retained timestamp when the controller clock recovers", async ({ timestamp, valid }) => {
    mocks.telemetryNow.mockReturnValue(NaN);
    mocks.getBoardLastOnline.mockResolvedValue(timestamp);
    const { rerender } = render(<LastOnline mac={MAC} />);
    expect(await screen.findByRole("time")).toHaveAttribute("datetime", new Date(timestamp).toISOString());
    expect(screen.getByText(/Last confirmed online/)).toHaveTextContent("age unknown");
    expect(retained()?.unverifiedLastOnlineAt).toBe(timestamp);
    expect(board()).toBeUndefined();

    mocks.telemetryNow.mockReturnValue(NOW);
    act(() => store().telemetry.refreshBoardOnlineTimes(NOW));
    expect(retained()?.unverifiedLastOnlineAt).toBeUndefined();
    expect(retained()?.lastOnlineAt).toBe(valid ? timestamp : undefined);

    mocks.telemetryNow.mockReturnValue(NaN);
    rerender(<LastOnline mac={MAC} />);
    expect(screen.queryByRole("time") !== null).toBe(valid);
  });

  it.each([
    { live: NOW - 60_000, detail: NOW - 30_000, expected: NOW - 30_000 },
    { live: NOW - 60_000, detail: NOW + 60_000, expected: NOW - 60_000 },
    { live: NOW + 60_000, detail: NOW - 30_000, expected: NOW - 30_000 },
  ])("selects the newest valid live or retained frame when the clock returns", async ({ live, detail, expected }) => {
    mocks.telemetryNow.mockReturnValue(NaN);
    mocks.getBoardLastOnline.mockResolvedValue(detail);
    report({ disconnected: true, healthObservedAt: live, unverifiedLastOnlineAt: live });
    render(<LastOnline mac={MAC} />);
    await waitFor(() => expect(retained()?.unverifiedLastOnlineAt).toBe(detail));
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(Math.max(live, detail)).toISOString());

    mocks.telemetryNow.mockReturnValue(NOW);
    act(() => store().telemetry.refreshBoardOnlineTimes(NOW));
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(expected).toISOString());
  });

  it("keeps showing verified evidence until a newer retained frame passes the clock check", async () => {
    const verified = NOW - 60_000;
    const unchecked = NOW - 30_000;
    mocks.telemetryNow.mockReturnValue(NaN);
    mocks.getBoardLastOnline.mockResolvedValue(unchecked);
    report({ disconnected: true, lastOnlineAt: verified });
    render(<LastOnline mac={MAC} />);
    await waitFor(() => expect(retained()?.unverifiedLastOnlineAt).toBe(unchecked));
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(verified).toISOString());

    mocks.telemetryNow.mockReturnValue(NOW);
    act(() => store().telemetry.refreshBoardOnlineTimes(NOW));
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(unchecked).toISOString());
  });

  it("keeps the valid retained fallback after a correction and a later clock loss", async () => {
    report({ disconnected: true, healthObservedAt: NOW, lastOnlineAt: NOW });
    const { rerender } = render(<LastOnline mac={MAC} />);
    await waitFor(() => expect(retained()?.lastOnlineAt).toBe(Date.parse(RETAINED_AT)));
    expect(screen.getByRole("time")).toHaveAttribute("datetime", new Date(NOW).toISOString());

    mocks.telemetryNow.mockReturnValue(NOW - 60_000);
    act(() => store().telemetry.refreshBoardOnlineTimes(NOW - 60_000));
    expect(screen.getByRole("time")).toHaveAttribute("datetime", RETAINED_AT);

    mocks.telemetryNow.mockReturnValue(NaN);
    rerender(<LastOnline mac={MAC} />);
    expect(screen.getByRole("time")).toHaveAttribute("datetime", RETAINED_AT);
    expect(screen.getByText(/Last confirmed online/)).toHaveTextContent("age unknown");
  });
});
