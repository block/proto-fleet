import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";

import BoardHistorySection from "./BoardHistorySection";
import { containerHistoryKey, type ContainerHistoryRequest } from "@/protoOS/api/adapters/containerHistory";
import { toCanonicalContainer } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import useMinerStore from "@/protoOS/store/useMinerStore";
import type {
  BoardEventPage,
  RecoveryEvidencePage,
  RecoveryEvidenceRecord,
  RecoveryEvidenceSummary,
} from "@/shared/features/boardHistory/types";
import type { ControllerRecordsSource } from "@/shared/features/controllerLogs/types";
import { createDeferred } from "@/tests/deferred";

const mocks = vi.hoisted(() => ({
  handleAuthErrors: vi.fn(),
  downloadBlob: vi.fn(),
  adapter: undefined as MinerAdapter | undefined,
  isFleetHosted: false,
  controllerRecords: undefined as ControllerRecordsSource | undefined,
}));
vi.mock("@/shared/utils/utility", async (original) => ({
  ...(await original<typeof import("@/shared/utils/utility")>()),
  downloadBlob: mocks.downloadBlob,
}));
vi.mock("@/protoOS/store/hooks/useAuth", () => ({
  useAuthErrors: () => ({ handleAuthErrors: mocks.handleAuthErrors }),
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => mocks,
}));

const MAC = "02:00:00:00:00:0a";
const page = (overrides: Partial<BoardEventPage> = {}): BoardEventPage => ({
  events: [
    {
      id: "1",
      kind: "error",
      time: "2026-11-15T10:00:00Z",
      lastSeen: "2026-11-15T10:18:00Z",
      samples: 36,
      cause: "HASHBOARD_ERROR_CAUSE_BOARD_OVER_TEMPERATURE",
    },
    { id: "2", kind: "stackDropout", time: "2026-11-15T10:05:00Z", stack: 2 },
  ],
  window: { start: "2026-11-15T00:00:00Z", end: "2026-11-16T00:00:00Z" },
  fetchedAt: "2026-11-16T00:00:00Z",
  ...overrides,
});
const summary: RecoveryEvidenceSummary = {
  id: "evidence-1",
  episodeId: "episode-3",
  trigger: "power_recovery",
  causes: ["HASHBOARD_ERROR_CAUSE_BOARD_UNDER_VOLTAGE"],
  capturedAt: "2026-11-14T08:00:00Z",
  capturedBy: "ct1-a",
  truncated: true,
};

describe("Board history section", () => {
  beforeEach(() => {
    mocks.handleAuthErrors.mockImplementation(({ onSuccess }) => onSuccess());
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.clearAllMocks();
    mocks.adapter = undefined;
    mocks.isFleetHosted = false;
    mocks.controllerRecords = undefined;
  });

  it("renders nothing when the adapter has no board history", () => {
    mocks.adapter = {} as MinerAdapter;
    const { container } = render(<BoardHistorySection mac={MAC} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("never falls back to direct reads in a client account or a host without log access", () => {
    mocks.isFleetHosted = true;
    const read = vi.fn();
    mocks.adapter = {
      getBoardEvents: read,
      listRecoveryEvidence: read,
      getRecoveryEvidence: read,
    } as unknown as MinerAdapter;
    render(<BoardHistorySection mac={MAC} />);
    expect(screen.queryByRole("button", { name: "View evidence" })).not.toBeInTheDocument();
    expect(read).not.toHaveBeenCalled();
  });

  it("opens Fleet evidence without board events and discards a late snapshot when the board changes", async () => {
    mocks.isFleetHosted = true;
    const pending = createDeferred<RecoveryEvidenceRecord>();
    const readEvidence = vi.fn(() => pending.promise);
    const listBoardEvidence = vi
      .fn()
      .mockResolvedValueOnce({ snapshots: [summary], readEvidence, unknownSiteCount: 1, limitReached: true })
      .mockResolvedValueOnce({ snapshots: [], readEvidence });
    mocks.controllerRecords = { listBoardEvidence };
    const view = render(<BoardHistorySection mac={MAC} />);
    expect(screen.queryByText("Earlier")).not.toBeInTheDocument();
    expect(listBoardEvidence).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "View evidence" }));
    expect(await screen.findByTestId("recovery-evidence-coverage")).toHaveTextContent(/1 snapshot.*Older snapshots/);
    expect(listBoardEvidence).toHaveBeenCalledWith(MAC, expect.any(AbortSignal));
    expect(readEvidence).not.toHaveBeenCalled();
    await userEvent.click(screen.getByText("Power recovery"));
    expect(readEvidence).toHaveBeenCalledWith(summary.id, expect.any(AbortSignal));

    const other = "02:00:00:00:00:0b";
    view.rerender(<BoardHistorySection mac={other} />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "View evidence" }));
    expect(await screen.findByText("No snapshots available to view")).toBeVisible();
    expect(listBoardEvidence).toHaveBeenLastCalledWith(other, expect.any(AbortSignal));
    await act(async () => pending.resolve({ summary, json: "{}" }));
    expect(screen.queryByText(summary.id)).not.toBeInTheDocument();
    expect(screen.queryByText("Download record (JSON)")).not.toBeInTheDocument();
  });

  it("clears an open snapshot list when the same board gets a new container ID", async () => {
    mocks.isFleetHosted = true;
    const readEvidence = vi.fn();
    mocks.controllerRecords = {
      sourceId: "7",
      listBoardEvidence: async () => ({ snapshots: [summary], readEvidence }),
    };
    const view = render(<BoardHistorySection mac={MAC} />);
    await userEvent.click(screen.getByRole("button", { name: "View evidence" }));
    expect(await screen.findByText("Power recovery")).toBeVisible();

    // A permission change replaces the callbacks for the same container.
    mocks.controllerRecords = { ...mocks.controllerRecords, listAuditEvents: vi.fn() };
    view.rerender(<BoardHistorySection mac={MAC} />);
    expect(screen.getByText("Power recovery")).toBeVisible();

    const listBoardEvidence = vi.fn().mockResolvedValue({ snapshots: [], readEvidence });
    mocks.controllerRecords = { sourceId: "8", listBoardEvidence };
    view.rerender(<BoardHistorySection mac={MAC} />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "View evidence" }));
    expect(await screen.findByText("No snapshots available to view")).toBeVisible();
    expect(listBoardEvidence).toHaveBeenCalledWith(MAC, expect.any(AbortSignal));
  });

  it("cancels a pending snapshot when the same board gets a new container ID", async () => {
    mocks.isFleetHosted = true;
    const pending = createDeferred<RecoveryEvidenceRecord>();
    const readEvidence = vi.fn<RecoveryEvidencePage["readEvidence"]>(() => pending.promise);
    const listBoardEvidence = async () => ({ snapshots: [summary], readEvidence });
    mocks.controllerRecords = { sourceId: "7", listBoardEvidence };
    const view = render(<BoardHistorySection mac={MAC} />);
    await userEvent.click(screen.getByRole("button", { name: "View evidence" }));
    await userEvent.click(await screen.findByText("Power recovery"));
    expect(readEvidence).toHaveBeenCalledTimes(1);

    mocks.controllerRecords = { sourceId: "8", listBoardEvidence };
    view.rerender(<BoardHistorySection mac={MAC} />);
    expect(readEvidence.mock.calls[0][1].aborted).toBe(true);
    await act(async () => pending.resolve({ summary, json: "{}" }));
    expect(screen.queryByText(summary.id)).not.toBeInTheDocument();
    expect(screen.queryByText("Download record (JSON)")).not.toBeInTheDocument();
  });

  it("shows a failed list read as unavailable, not as an empty list", async () => {
    mocks.isFleetHosted = true;
    mocks.controllerRecords = { listBoardEvidence: vi.fn().mockRejectedValue(new Error("controller offline")) };
    render(<BoardHistorySection mac={MAC} />);
    await userEvent.click(screen.getByRole("button", { name: "View evidence" }));
    expect(await screen.findByTestId("recovery-evidence-unavailable")).toHaveTextContent("controller offline");
    expect(screen.queryByText("No snapshots available to view")).not.toBeInTheDocument();
  });

  it("does not offer the previous download if a snapshot disappears on a second read", async () => {
    mocks.isFleetHosted = true;
    const readEvidence = vi
      .fn()
      .mockResolvedValueOnce({ summary, json: "{}" })
      .mockRejectedValueOnce(new Error("No longer available"));
    mocks.controllerRecords = { listBoardEvidence: async () => ({ snapshots: [summary], readEvidence }) };
    render(<BoardHistorySection mac={MAC} />);
    await userEvent.click(screen.getByRole("button", { name: "View evidence" }));
    await userEvent.click(await screen.findByText("Power recovery"));
    expect(await screen.findByText(summary.id)).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Back" }));
    await userEvent.click(await screen.findByText("Power recovery"));
    expect(await screen.findByText("No longer available")).toBeVisible();
    expect(screen.queryByText(summary.id)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Download record (JSON)" })).toBeDisabled();
  });

  it("shows recorded zero hashrate and marks missing intervals in the same board history", async () => {
    const now = Date.parse("2026-11-16T00:00:00Z");
    const interval = 15 * 60_000;
    const getContainerHistory = vi.fn().mockResolvedValue({
      series: {
        [`hashrate:${MAC}`]: {
          units: "TH/s",
          bucketSizeMs: interval,
          points: [
            { timestampMs: now - 3 * interval, value: 50 },
            { timestampMs: now - interval, value: 0 },
          ],
        },
      },
      unavailable: [],
    });
    mocks.adapter = { getContainerHistory, telemetryNow: () => now } as unknown as MinerAdapter;
    render(<BoardHistorySection mac={MAC} />);
    expect(await screen.findByText("Gaps show periods with missing readings.")).toBeVisible();
    expect(screen.getByRole("list", { name: "Latest series values" })).toHaveTextContent("0.0 TH/s");
    expect(getContainerHistory).toHaveBeenCalledWith(
      expect.objectContaining({
        endTime: new Date(now).toISOString(),
        selections: [{ metric: "hashrate", identifier: MAC }],
      }),
      expect.anything(),
    );
  });

  it("pages through sparse observations and returns to the current window", async () => {
    const now = Date.parse("2026-11-16T00:00:00Z");
    const telemetryNow = vi.fn().mockReturnValue(now);
    const getContainerHistory = vi.fn(async ({ endTime, selections }: ContainerHistoryRequest) => {
      const key = containerHistoryKey(selections[0]);
      const interval = 15 * 60_000;
      const points =
        endTime === "2026-11-15T00:00:00.000Z" ? [] : [{ timestampMs: Date.parse(endTime) - interval, value: 75 }];
      return { series: { [key]: { units: "TH/s", points, bucketSizeMs: interval } }, unavailable: [] };
    });
    mocks.adapter = { getContainerHistory, telemetryNow } as unknown as MinerAdapter;
    const user = userEvent.setup();
    render(<BoardHistorySection mac={MAC} />);
    const performance = within(screen.getByRole("region", { name: "Board performance history" }));
    const earlier = performance.getByRole("button", { name: "Earlier" });
    const later = performance.getByRole("button", { name: "Later" });
    await performance.findByRole("figure");
    expect(later).toBeDisabled();

    await user.click(earlier);
    expect(await performance.findByText("No readings recorded in this window.")).toBeVisible();
    expect(earlier).toBeEnabled();
    telemetryNow.mockReturnValue(now + 3_600_000);
    await user.click(earlier);
    expect(await performance.findByRole("list", { name: "Latest series values" })).toHaveTextContent("75.0 TH/s");
    expect(getContainerHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({ endTime: "2026-11-14T00:00:00.000Z" }),
      expect.anything(),
    );

    await user.click(later);
    expect(await performance.findByText("No readings recorded in this window.")).toBeVisible();
    await user.click(later);
    expect(await performance.findByRole("figure")).toBeVisible();
    expect(later).toBeDisabled();
    expect(getContainerHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({ endTime: "2026-11-16T01:00:00.000Z" }),
      expect.anything(),
    );
  });

  it("does not page back from an older cached window on a revisit", async () => {
    const now = Date.parse("2026-11-16T00:00:00Z");
    const telemetryNow = vi.fn().mockReturnValue(now);
    const respond = ({ endTime, selections }: ContainerHistoryRequest) => ({
      series: {
        [containerHistoryKey(selections[0])]: {
          units: "TH/s",
          bucketSizeMs: 15 * 60_000,
          points: [{ timestampMs: Date.parse(endTime) - 15 * 60_000, value: 75 }],
        },
      },
      unavailable: [],
    });
    const getContainerHistory = vi.fn(async (request: ContainerHistoryRequest) => respond(request));
    mocks.adapter = { getContainerHistory, telemetryNow } as unknown as MinerAdapter;
    const first = render(<BoardHistorySection mac={MAC} />);
    await screen.findByRole("figure");
    first.unmount();

    // The latest window moves while the user is away.
    telemetryNow.mockReturnValue(now + 3_600_000);
    let answer!: () => void;
    getContainerHistory.mockImplementationOnce(
      (request) => new Promise((resolve) => (answer = () => resolve(respond(request)))),
    );
    const user = userEvent.setup();
    render(<BoardHistorySection mac={MAC} />);
    const performance = within(screen.getByRole("region", { name: "Board performance history" }));
    const earlier = performance.getByRole("button", { name: "Earlier" });
    expect(performance.getByRole("figure")).toBeVisible();
    expect(earlier).toBeDisabled();
    await waitFor(() => expect(getContainerHistory).toHaveBeenCalledTimes(2));
    await act(async () => answer());
    await waitFor(() => expect(earlier).toBeEnabled());
    await user.click(earlier);
    await waitFor(() =>
      expect(getContainerHistory).toHaveBeenLastCalledWith(
        expect.objectContaining({ endTime: "2026-11-15T01:00:00.000Z" }),
        expect.anything(),
      ),
    );
  });

  it("includes a partial last raw window and directs users to older hourly history", async () => {
    const now = Date.parse("2026-11-16T10:22:00Z");
    const cutoff = "2026-08-18T10:00:00.000Z";
    const getContainerHistory = vi.fn(async ({ startTime, intervalMs, selections }: ContainerHistoryRequest) => {
      const key = containerHistoryKey(selections[0]);
      const points = startTime === cutoff ? [{ timestampMs: Date.parse(cutoff), value: 75 }] : [];
      return { series: { [key]: { units: "TH/s", points, bucketSizeMs: intervalMs } }, unavailable: [] };
    });
    mocks.adapter = { getContainerHistory, telemetryNow: () => now } as unknown as MinerAdapter;
    render(<BoardHistorySection mac={MAC} />);
    const performance = within(screen.getByRole("region", { name: "Board performance history" }));
    const earlier = performance.getByRole("button", { name: "Earlier" });
    await performance.findByText("No readings recorded in this window.");

    for (let index = 0; index < 90; index++) {
      expect(earlier).toBeEnabled();
      await act(async () => {
        fireEvent.click(earlier);
      });
    }

    expect(getContainerHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({ startTime: cutoff, endTime: "2026-08-18T10:15:00.000Z", intervalMs: 900_000 }),
      expect.anything(),
    );
    expect(performance.getByRole("list", { name: "Latest series values" })).toHaveTextContent("75.0 TH/s");
    expect(performance.getByText(/Select 5d for older hourly history/)).toBeVisible();
    expect(earlier).toBeDisabled();
    expect(performance.getByRole("button", { name: "Later" })).toBeEnabled();

    await act(async () => {
      fireEvent.click(performance.getByRole("button", { name: "5d" }));
    });
    expect(earlier).toBeEnabled();
    expect(performance.queryByText(/Select 5d for older hourly history/)).toBeNull();
    expect(getContainerHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({ intervalMs: 3_600_000 }),
      expect.anything(),
    );
  });

  it("keeps the last board health time through a missing report and never shares it with a replacement", async () => {
    const now = Date.parse("2026-11-16T00:00:00Z");
    const lastHealth = new Date(now - 3 * 60_000).toISOString();
    const other = "02:00:00:00:00:0b";
    const telemetryNow = vi.fn().mockReturnValue(now);
    const getContainerHistory = vi.fn().mockImplementation(({ selections: [selection] }) =>
      Promise.resolve({
        series: { [`${selection.metric}:${selection.identifier}`]: { units: "TH/s", points: [] } },
        unavailable: [],
      }),
    );
    mocks.adapter = {
      getContainerHistory,
      telemetryNow,
      getBoardEvents: vi.fn().mockResolvedValue(page()),
    } as unknown as MinerAdapter;
    useMinerStore.getState().resetDeviceData();
    const report = (macAddress: string, timestamp?: string) => {
      const board = { macAddress, health: timestamp ? { timestamp, hashrate: 0 } : undefined };
      const map = { containerMap: { tanks: [{ id: 1, modules: [{ id: 1, slots: [{ hashboard: board }] }] }] } };
      useMinerStore.getState().telemetry.mergeTelemetry(toCanonicalContainer(map, {}, {}, "ct1", now).telemetry);
    };
    report(MAC, lastHealth);
    const { rerender } = render(<BoardHistorySection mac={MAC} />);
    const performance = () => within(screen.getByRole("region", { name: "Board performance history" }));
    expect(await performance().findByText("No readings recorded in this window.")).toBeVisible();
    expect(performance().getByText(/Last confirmed online/)).toHaveTextContent("stale reading");
    expect(performance().getByRole("time")).toHaveAttribute("datetime", lastHealth);
    act(() => report(MAC));
    expect(performance().getByRole("time")).toHaveAttribute("datetime", lastHealth);
    telemetryNow.mockReturnValue(NaN);
    rerender(<BoardHistorySection mac={MAC} />);
    expect(performance().getByText(/Last confirmed online/)).toHaveTextContent("age unknown");

    telemetryNow.mockReturnValue(now);
    act(() => report(other));
    rerender(<BoardHistorySection mac={other} />);
    expect(await performance().findByText("No readings recorded in this window.")).toBeVisible();
    expect(performance().getByText(/Last confirmed online/)).toHaveTextContent("Unknown");
    expect(performance().queryByRole("time")).toBeNull();
    expect(getContainerHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({
        selections: [{ metric: "hashrate", identifier: other }],
      }),
      expect.anything(),
    );
  });

  it("shows past events for the board's window, and pages to the window before it", async () => {
    const getBoardEvents = vi.fn().mockResolvedValue(page());
    mocks.adapter = { getBoardEvents } as unknown as MinerAdapter;
    render(<BoardHistorySection mac={MAC} />);

    expect(await screen.findByText("Error: Board over temperature")).toBeInTheDocument();
    expect(screen.getByText("Stack 2 (firmware index) dropped out")).toBeInTheDocument();
    expect(screen.getByText(/not its current state/)).toBeInTheDocument();
    const [identifier, first] = getBoardEvents.mock.calls[0];
    expect(identifier).toBe(MAC);
    expect(Date.parse(first.end) - Date.parse(first.start)).toBe(24 * 60 * 60 * 1000);
    expect(screen.getByTestId("board-history-later")).toBeDisabled();

    await userEvent.click(screen.getByTestId("board-history-earlier"));

    await waitFor(() => expect(getBoardEvents).toHaveBeenCalledTimes(2));
    // The earlier window ends where the controller's effective window started.
    expect(getBoardEvents.mock.calls[1][1].end).toBe("2026-11-15T00:00:00.000Z");
    expect(screen.getByTestId("board-history-later")).toBeEnabled();
  });

  it("shows reported outcomes and distinguishes evidence capture from a power cycle", async () => {
    const time = "2026-11-15T10:00:00Z";
    const getBoardEvents = vi.fn().mockResolvedValue(
      page({
        partial: true,
        events: [
          { id: "1", time, kind: "readyRecovery", outcome: "HASHBOARD_RECOVERY_OUTCOME_EXHAUSTED" },
          { id: "2", time, kind: "powerRecovery", outcome: "HASHBOARD_RECOVERY_OUTCOME_CAPTURE_ONLY" },
          { id: "3", time, kind: "firmwareFlash", outcome: "HASHBOARD_FIRMWARE_FLASH_OUTCOME_FAILED" },
        ],
      }),
    );
    mocks.adapter = { getBoardEvents } as unknown as MinerAdapter;
    render(<BoardHistorySection mac={MAC} />);

    expect(await screen.findByText("Ready recovery: Exhausted")).toBeVisible();
    expect(screen.getByText("Captured without power recovery")).toBeVisible();
    expect(screen.getByText("Firmware update: Failed")).toBeVisible();
    expect(screen.getByText("Board history may be incomplete")).toBeVisible();
  });

  it("pages back to the live window through the windows it passed, and resets on a new range", async () => {
    type Query = { start: string; end: string };
    const getBoardEvents = vi.fn((_mac: string, query: Query) => Promise.resolve(page({ window: query })));
    mocks.adapter = { getBoardEvents } as unknown as MinerAdapter;
    const queries = () => getBoardEvents.mock.calls.map(([, query]) => query);
    const click = async (testId: string, reads: number) => {
      await userEvent.click(screen.getByTestId(testId));
      await waitFor(() => expect(getBoardEvents).toHaveBeenCalledTimes(reads));
    };
    render(<BoardHistorySection mac={MAC} />);
    await screen.findByText("Error: Board over temperature");

    await click("board-history-earlier", 2);
    await waitFor(() => expect(screen.getByTestId("board-history-window")).toBeInTheDocument());
    await click("board-history-earlier", 3);
    expect(queries()[2].end).toBe(queries()[1].start);

    await click("board-history-later", 4);
    expect(queries()[3]).toEqual(queries()[1]);
    expect(screen.getByTestId("board-history-later")).toBeEnabled();

    // The last step back reads up to now, not up to when the first read was made.
    await click("board-history-later", 5);
    expect(Date.parse(queries()[4].end)).toBeGreaterThanOrEqual(Date.parse(queries()[0].end));
    expect(screen.getByTestId("board-history-later")).toBeDisabled();

    await click("board-history-earlier", 6);
    // The option list opens only once the Select can measure its trigger.
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(20, 20, 240, 40));
    await userEvent.click(screen.getByRole("button", { name: "Window" }));
    await userEvent.click(screen.getByRole("option", { name: "7 days" }));
    await waitFor(() => expect(getBoardEvents).toHaveBeenCalledTimes(7));
    const week = queries()[6];
    expect(Date.parse(week.end) - Date.parse(week.start)).toBe(7 * 24 * 60 * 60 * 1000);
    expect(Date.parse(week.end)).toBeGreaterThanOrEqual(Date.parse(queries()[0].end));
    expect(screen.getByTestId("board-history-later")).toBeDisabled();
  });

  it("starts over on the live window when the board changes", async () => {
    const other = "02:00:00:00:00:0b";
    const getBoardEvents = vi.fn((mac: string) =>
      Promise.resolve(
        mac === MAC
          ? page()
          : page({
              events: [
                {
                  id: "9",
                  kind: "warning",
                  time: "2026-11-15T11:00:00Z",
                  cause: "HASHBOARD_ERROR_CAUSE_BOARD_UNDER_VOLTAGE",
                },
              ],
            }),
      ),
    );
    mocks.adapter = { getBoardEvents } as unknown as MinerAdapter;
    const { rerender } = render(<BoardHistorySection mac={MAC} />);
    await screen.findByText("Error: Board over temperature");
    await userEvent.click(screen.getByTestId("board-history-earlier"));
    await waitFor(() => expect(screen.getByTestId("board-history-later")).toBeEnabled());

    rerender(<BoardHistorySection mac={other} />);

    expect(await screen.findByText("Warning: Board under voltage")).toBeInTheDocument();
    expect(screen.queryByText("Error: Board over temperature")).not.toBeInTheDocument();
    expect(screen.getByTestId("board-history-later")).toBeDisabled();
    const calls = getBoardEvents.mock.calls as unknown as [string, { start: string; end: string }][];
    const [identifier, query] = calls[calls.length - 1];
    expect(identifier).toBe(other);
    expect(Date.parse(query.end) - Date.parse(query.start)).toBe(24 * 60 * 60 * 1000);
  });

  it("says when history can't be read", async () => {
    mocks.adapter = {
      getBoardEvents: vi.fn().mockRejectedValue(new Error("history store offline")),
    } as unknown as MinerAdapter;
    render(<BoardHistorySection mac={MAC} />);
    expect(await screen.findByTestId("board-history-unavailable")).toHaveTextContent("history store offline");
  });

  it("opens retained evidence and a snapshot's coverage on request", async () => {
    const listRecoveryEvidence = vi.fn().mockResolvedValue([summary]);
    const json = JSON.stringify({
      sources: { health: { status: "ok", count: 1 }, asic_frames: { status: "error", detail: "timed out" } },
      omitted: ["asic_frames"],
      events: { stack_dropouts: [{ stack: 1, cleared_at: "2026-11-14T08:04:00Z" }] },
    });
    const getRecoveryEvidence = vi.fn().mockResolvedValue({ summary, json });
    mocks.adapter = {
      getBoardEvents: vi.fn().mockResolvedValue(page({ events: [] })),
      listRecoveryEvidence,
      getRecoveryEvidence,
    } as unknown as MinerAdapter;
    render(<BoardHistorySection mac={MAC} />);
    expect(await screen.findByText("No events recorded in this window")).toBeInTheDocument();
    expect(listRecoveryEvidence).not.toHaveBeenCalled();

    await userEvent.click(screen.getByTestId("board-history-evidence"));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(await within(dialog).findByText("Power recovery"));

    expect(await within(dialog).findByTestId("recovery-evidence-truncated")).toHaveTextContent("ASIC frames");
    expect(within(dialog).getByTestId("recovery-evidence-sources")).toHaveTextContent("Failed: timed out");
    expect(within(dialog).getByText("Stack 1 (firmware index)")).toBeInTheDocument();
    expect(listRecoveryEvidence).toHaveBeenCalledWith(MAC, expect.anything());
    expect(getRecoveryEvidence).toHaveBeenCalledWith("evidence-1", expect.anything());

    // The download is the stored document, byte for byte.
    await userEvent.click(within(dialog).getByRole("button", { name: "Download record (JSON)" }));
    const [blob, filename] = mocks.downloadBlob.mock.calls[0] as [Blob, string];
    expect(await blob.text()).toBe(json);
    expect(filename).toMatch(/^recovery-evidence-02000000000a-evidence-1.*\.json$/);
    expect(filename).not.toContain(":");
    // The operator can go back and download another snapshot.
    expect(dialog).toBeInTheDocument();
  });
});
