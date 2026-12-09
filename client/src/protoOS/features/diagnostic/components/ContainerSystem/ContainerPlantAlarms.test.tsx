import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import ContainerPlantAlarms from "./ContainerPlantAlarms";
import { ALARM_MUTE_OUTCOME_UNKNOWN, ALARM_RESET_OUTCOME_UNKNOWN } from "@/protoOS/api/adapters/alarmMessages";
import { toCanonicalContainer } from "@/protoOS/api/adapters/mdkV2/normalize";
import { applyAdapterPolicy } from "@/protoOS/api/adapters/policy";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import { usePlantAlarmCommandTracking } from "@/protoOS/features/containerHome/hooks/usePlantAlarmCommandTracking";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";
import { removeToast } from "@/shared/features/toaster";
import { READ_ONLY_POLICY } from "@/shared/types/adapterPolicy";

const mocks = vi.hoisted(() => ({
  isFleetHosted: false,
  telemetry: [] as { enabled?: boolean; pollIntervalMs?: number }[],
  toasts: [] as { message?: string; status?: string; onClose?: () => void }[],
  adapter: { muteContainerAlarm: vi.fn(), resetContainerAlarm: vi.fn() } as Record<string, unknown>,
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ adapter: mocks.adapter, isFleetHosted: mocks.isFleetHosted }),
}));
vi.mock("@/protoOS/api/hooks/useTelemetry", () => ({
  useTelemetry: (props: { enabled?: boolean; pollIntervalMs?: number }) => mocks.telemetry.push(props),
}));
// Toasts are tracked by id; an update rewrites the toast in place as the real toaster does.
vi.mock("@/shared/features/toaster", () => ({
  pushToast: vi.fn((toast: { onClose?: () => void }) => mocks.toasts.push(toast)),
  updateToast: vi.fn((id: number, toast: object) => Object.assign(mocks.toasts[id - 1], toast)),
  removeToast: vi.fn(),
}));
// The real useAuthRetry runs; only the token refresh is stubbed, and it always succeeds.
vi.mock("@/protoOS/store/hooks/useAuth", () => ({
  useAuthErrors: () => ({
    handleAuthErrors: ({
      error,
      onError,
      onSuccess,
    }: {
      error: { status?: number };
      onError?: (error: unknown) => void;
      onSuccess?: () => unknown;
    }) => (error?.status === 401 ? onSuccess?.() : onError?.(error)),
  }),
}));

const START = Date.parse("2026-11-14T12:00:00Z");
const map = { containerMap: { tanks: [{ id: 1 }] } };
const plantAlarms = {
  warning: {
    id: "coolant-low-pressure",
    name: "Coolant low pressure",
    severity: "SEVERITY_WARNING",
    componentId: "pump-1",
  },
  critical: { id: "tank-b-over-temp", name: "Tank B over temperature", severity: "SEVERITY_CRITICAL" },
};

interface Observation {
  at?: number;
  alarms?: (typeof plantAlarms)[keyof typeof plantAlarms][];
  alarmActive?: boolean;
  criticalAlarmActive?: boolean;
  buzzerActive?: boolean;
  alarmMuteSupported?: boolean;
}
// Merges a plant observation through the real normalizer, as a poll would. A poll's request is
// started when it is sent: pass an earlier `request` for a reading fetched before that point.
const startRequest = () => beginStoreWrite("telemetry:current:test");
const observe = (
  { at = START, alarms = [], alarmMuteSupported, ...flags }: Observation,
  request: ReturnType<typeof startRequest> = startRequest(),
) =>
  act(() => {
    const fixture = toCanonicalContainer(
      map,
      {},
      { timestamp: new Date(at).toISOString(), alarms, alarmMuteSupported, plant: flags } as never,
      "ct1-test",
      at,
    );
    const store = useMinerStore.getState();
    seedHardware(fixture.hardware);
    store.telemetry.mergeTelemetry(fixture.telemetry, request.requestId);
  });
const active = (extra: Observation = {}): Observation => ({
  alarms: [plantAlarms.warning, plantAlarms.critical],
  alarmActive: true,
  criticalAlarmActive: true,
  buzzerActive: true,
  ...extra,
});

const settings = { alarmMute: true, alarmReset: true };
// The app mounts the command tracking once at its root; the section relies on it for readback.
const Tracking = () => {
  usePlantAlarmCommandTracking();
  return null;
};
const renderAlarms = (value: Partial<typeof settings> = settings) =>
  render(
    <>
      <Tracking />
      <ContainerPlantAlarms settings={{ ...settings, ...value }} />
    </>,
  );
const button = (name: string) => screen.getByRole("button", { name });
const confirm = async (open: string, confirmName = open) => {
  fireEvent.click(button(open));
  const dialog = screen.getByRole("dialog");
  fireEvent.click(within(dialog).getByRole("button", { name: confirmName }));
  await act(async () => {});
};
const lastTelemetry = () => mocks.telemetry[mocks.telemetry.length - 1];
// The command's progress and result are reported only through the app-level toast.
const toast = () => mocks.toasts[mocks.toasts.length - 1];
const expectToast = (message: string, status: "loading" | "success" | "error") =>
  expect(toast()).toMatchObject({ message: expect.stringContaining(message), status });
const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => {
  vi.resetAllMocks();
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "setTimeout", "clearTimeout", "Date"] });
  vi.setSystemTime(START);
  mocks.isFleetHosted = false;
  mocks.telemetry = [];
  mocks.toasts = [];
  mocks.adapter = {
    muteContainerAlarm: vi.fn().mockResolvedValue(undefined),
    resetContainerAlarm: vi.fn().mockResolvedValue(undefined),
  };
  useMinerStore.getState().resetDeviceData();
});
afterEach(() => {
  vi.useRealTimers();
});

describe("evidence", () => {
  test("lists active alarms with their severity and component before any action", async () => {
    await observe(active({ at: START - 12_000 }));
    renderAlarms();
    const section = screen.getByRole("region", { name: "Container alarms" });
    expect(within(section).getByText("Active plant alarms")).toBeInTheDocument();
    const [, warning, critical] = within(section).getAllByRole("row");
    expect(within(warning).getByText("Warning")).toBeInTheDocument();
    expect(within(warning).getByText("Coolant low pressure")).toBeInTheDocument();
    expect(within(warning).getByText("pump-1")).toBeInTheDocument();
    expect(within(critical).getByText("Critical")).toBeInTheDocument();
    expect(within(critical).getByText("Tank B over temperature")).toBeInTheDocument();
    expect(screen.queryByText(/The latest report is stale\./)).not.toBeInTheDocument();
    expect(button("Mute buzzer")).toBeEnabled();
    expect(button("Reset alarms")).toBeEnabled();
  });

  test("marks an old observation stale", async () => {
    await observe(active({ at: START - 2 * 60_000 }));
    renderAlarms();
    const freshness = screen.getByText(/The latest report is stale\./);
    expect(freshness).toHaveAttribute("data-observation", "stale");
  });

  test("offers no actions when nothing is active and the buzzer is silent", async () => {
    await observe({ alarmActive: false, criticalAlarmActive: false, buzzerActive: false });
    renderAlarms();
    expect(screen.getByText("No active alarms")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Mute buzzer" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reset alarms" })).not.toBeInTheDocument();
  });

  test("keeps the freshness warning when a stale report says nothing is active", async () => {
    await observe({ alarmActive: false, criticalAlarmActive: false, buzzerActive: false, at: START - 2 * 60_000 });
    renderAlarms();
    expect(screen.getByText("No active alarms")).toBeInTheDocument();
    expect(screen.getByText("The latest report is stale.")).toHaveAttribute("data-observation", "stale");
    expect(screen.queryByRole("button", { name: "Mute buzzer" })).not.toBeInTheDocument();
  });

  test("treats unreported flags as unknown, never as clear", async () => {
    await observe({});
    renderAlarms();
    expect(screen.getByText("Alarm state not reported")).toBeInTheDocument();
    expect(screen.queryByText("No active alarms")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Mute buzzer" })).not.toBeInTheDocument();
  });

  test("offers the actions for a sounding buzzer without a listed alarm", async () => {
    await observe({ alarmActive: false, buzzerActive: true });
    renderAlarms();
    expect(button("Mute buzzer")).toBeEnabled();
  });

  test("spends the mute action once the buzzer is silent, since mute is a pulse with no unmute", async () => {
    await observe(active({ buzzerActive: false }));
    renderAlarms();
    expect(screen.queryByRole("button", { name: "Mute buzzer" })).not.toBeInTheDocument();
    expect(button("Buzzer off")).toBeDisabled();
    expect(button("Reset alarms")).toBeEnabled();
  });

  test("says when an active alarm is not listed", async () => {
    await observe({ alarmActive: true, buzzerActive: false });
    renderAlarms();
    expect(screen.getByText("The controller reports an active alarm but does not list it.")).toBeInTheDocument();
  });
});

describe("capability", () => {
  test("offers no Reset button on real CT1 hardware, which cannot reset alarms, while mute stays available", async () => {
    await observe(active());
    renderAlarms({ alarmReset: false });
    expect(button("Mute buzzer")).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Reset alarms" })).not.toBeInTheDocument();
    expect(screen.queryByText(/does not support resetting alarms/)).not.toBeInTheDocument();
  });

  test("disables mute when the controller does not advertise it", async () => {
    await observe(active());
    renderAlarms({ alarmMute: false });
    expect(button("Mute buzzer")).toBeDisabled();
    expect(screen.getByText("This controller does not support muting alarms.")).toBeInTheDocument();
  });

  test("honors live health narrowing of mute", async () => {
    await observe(active({ alarmMuteSupported: false }));
    renderAlarms();
    expect(button("Mute buzzer")).toBeDisabled();
    expect(screen.getByText("The controller cannot mute alarms right now.")).toBeInTheDocument();
    expect(button("Reset alarms")).toBeEnabled();
  });

  test("keeps assuming mute when health does not report support", async () => {
    await observe(active({ alarmMuteSupported: undefined }));
    renderAlarms();
    expect(button("Mute buzzer")).toBeEnabled();
  });

  test("offers both actions in a Fleet-hosted session when the adapter can send them", async () => {
    mocks.isFleetHosted = true;
    await observe(active());
    renderAlarms();
    expect(button("Mute buzzer")).toBeEnabled();
    expect(button("Reset alarms")).toBeEnabled();
  });

  test("keeps showing evidence but disables both actions when the host policy removes them", async () => {
    mocks.isFleetHosted = true;
    const { adapter } = mocks;
    mocks.adapter = applyAdapterPolicy(
      adapter as unknown as MinerAdapter,
      READ_ONLY_POLICY,
    ) as unknown as typeof adapter;
    await observe(active());
    renderAlarms();
    expect(screen.getByText("Coolant low pressure")).toBeInTheDocument();
    expect(button("Mute buzzer")).toBeDisabled();
    expect(button("Reset alarms")).toBeDisabled();
    // The reason is shared by both actions, so it shows once under the button row.
    expect(screen.getAllByText("This connection cannot send alarm commands.")).toHaveLength(1);
    fireEvent.click(button("Mute buzzer"));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(adapter.muteContainerAlarm).not.toHaveBeenCalled();
  });
});

describe("confirmation", () => {
  test("distinguishes mute from reset and says neither fixes a hardware fault", async () => {
    await observe(active());
    renderAlarms();
    fireEvent.click(button("Mute buzzer"));
    let dialog = screen.getByRole("dialog", { name: "Mute alarm buzzer?" });
    expect(
      within(dialog).getByText(/Silences the alarm buzzer\. Alarms stay active until their cause clears\./),
    ).toBeInTheDocument();
    expect(within(dialog).getByText(/does not fix or clear a hardware fault/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(mocks.adapter.muteContainerAlarm).not.toHaveBeenCalled();

    fireEvent.click(button("Reset alarms"));
    dialog = screen.getByRole("dialog", { name: "Reset alarms?" });
    expect(
      within(dialog).getByText(
        /Asks the controller to clear latched alarms\. An alarm whose cause is still present stays active\./,
      ),
    ).toBeInTheDocument();
    expect(within(dialog).getByText(/does not fix or clear a hardware fault/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(mocks.adapter.resetContainerAlarm).not.toHaveBeenCalled();
  });

  test("sends only the confirmed action, once", async () => {
    await observe(active());
    renderAlarms();
    await confirm("Mute buzzer");
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
    expect(mocks.adapter.resetContainerAlarm).not.toHaveBeenCalled();
  });
});

describe("readback", () => {
  test("waits for the controller after a mute and polls quickly meanwhile", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    expect(lastTelemetry()?.enabled).toBe(false);
    await confirm("Mute buzzer");
    expectToast("Sent; waiting for the controller to report…", "loading");
    expect(lastTelemetry()).toMatchObject({ enabled: true, pollIntervalMs: 3_000 });
    expect(button("Mute buzzer")).toBeDisabled();
  });

  test("confirms a mute from the next observation showing the buzzer silent", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Mute buzzer");
    await advance(2_000);
    // The same observation is not new: it cannot confirm anything.
    await observe(active({ at: START - 1_000, buzzerActive: false }));
    expectToast("Sent; waiting for the controller to report…", "loading");
    await observe(active({ at: START + 1_000, buzzerActive: false }));
    expectToast("Buzzer muted. Alarms stay active until their cause clears.", "success");
    expect(screen.getByText("Coolant low pressure")).toBeInTheDocument();
    expect(lastTelemetry()?.enabled).toBe(false);
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
  });

  test("does not use the browser clock to judge whether an observation is newer", async () => {
    // The controller clock runs well behind the browser: its observations still compare to each other.
    await observe(active({ at: START - 600_000 }));
    renderAlarms();
    await confirm("Mute buzzer");
    await observe(active({ at: START - 590_000, buzzerActive: false }));
    expectToast("Buzzer muted.", "success");
  });

  test("reports a buzzer that is still sounding only after the settle window", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Mute buzzer");
    await observe(active({ at: START + 1_000 }));
    expectToast("Sent; waiting", "loading");
    await advance(6_000);
    expectToast("Mute sent, but the controller still reports the buzzer sounding.", "error");
    expect(lastTelemetry()?.enabled).toBe(false);
    // The first decisive result is kept: a later reading cannot say what this command did.
    const count = mocks.toasts.length;
    await observe(active({ at: START + 9_000, buzzerActive: false }));
    expect(mocks.toasts).toHaveLength(count);
    expectToast("still reports the buzzer sounding", "error");
  });

  test("keeps a confirmed mute when an unrelated alarm sounds the buzzer later", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Mute buzzer");
    await observe(active({ at: START + 1_000, buzzerActive: false }));
    expectToast("Buzzer muted.", "success");
    await advance(10_000);
    await observe(active({ at: START + 11_000, buzzerActive: true }));
    expectToast("Buzzer muted.", "success");
    expect(mocks.toasts.some(({ status }) => status === "error")).toBe(false);
  });

  test("does not confirm from a reading requested before the command was acknowledged", async () => {
    await observe(active({ at: START - 1_000 }));
    let finish: () => void = () => {};
    mocks.adapter.muteContainerAlarm = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)));
    renderAlarms();
    await confirm("Mute buzzer");
    // A poll sent while the write was in flight lands after the acknowledgement.
    const inFlight = startRequest();
    await act(async () => finish());
    await observe(active({ at: START + 500, buzzerActive: false }), inFlight);
    expectToast("Sent; waiting", "loading");
    await observe(active({ at: START + 1_000, buzzerActive: false }));
    expectToast("Buzzer muted.", "success");
  });

  test("cannot confirm a mute when the controller does not report the buzzer", async () => {
    await observe(active({ at: START - 1_000, buzzerActive: undefined, alarmActive: true }));
    renderAlarms();
    await confirm("Mute buzzer");
    await observe(active({ at: START + 1_000, buzzerActive: undefined }));
    await advance(6_000);
    expectToast("Mute sent. This controller does not report buzzer state, so the result cannot be confirmed.", "error");
  });

  test("confirms a reset when a newer observation shows no alarms", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Reset alarms");
    await observe({ at: START + 1_000, alarmActive: false, criticalAlarmActive: false, buzzerActive: false });
    expectToast("Alarms reset. The controller reports no active alarms.", "success");
    expect(screen.queryByRole("button", { name: "Reset alarms" })).not.toBeInTheDocument();
    expect(mocks.adapter.resetContainerAlarm).toHaveBeenCalledOnce();
  });

  test("does not count an unreported critical flag as clear after a reset", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Reset alarms");
    await observe({ at: START + 1_000, alarmActive: false, buzzerActive: false });
    expect(toast().message).not.toContain("Alarms reset.");
    expectToast("Sent; waiting", "loading");
    await advance(6_000);
    expectToast("Reset sent. This controller does not report alarm state, so the result cannot be confirmed.", "error");
  });

  test("reports alarms that remain after a reset without calling it a failure", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Reset alarms");
    await observe({
      at: START + 1_000,
      alarms: [plantAlarms.critical],
      alarmActive: true,
      criticalAlarmActive: true,
      buzzerActive: false,
    });
    await advance(6_000);
    expectToast(
      "Reset sent, but the controller still reports 1 active alarm. An alarm whose cause is still present stays active.",
      "error",
    );
    expect(toast().message).not.toContain(ALARM_RESET_OUTCOME_UNKNOWN);
    expect(screen.getByText("Tank B over temperature")).toBeInTheDocument();
  });

  test("keeps an unconfirmed result when no newer observation arrives, until dismissed", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Mute buzzer");
    await advance(119_000);
    expectToast("Sent; waiting", "loading");
    await advance(2_000);
    expectToast(
      "Mute sent, but the controller has not reported since. Check the current alarm state before trying again.",
      "error",
    );
    expect(lastTelemetry()?.enabled).toBe(false);
    // Nothing is replayed, and the operator may decide to try again.
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
    expect(button("Mute buzzer")).toBeEnabled();
    // Closing the result toast dismisses it; a fresh command then starts its own toast.
    const count = mocks.toasts.length;
    act(() => toast().onClose?.());
    expect(mocks.toasts).toHaveLength(count);
    await confirm("Mute buzzer");
    expect(mocks.toasts).toHaveLength(count + 1);
    expectToast("Sent; waiting", "loading");
  });
});

describe("command tracking toasts", () => {
  test("hiding the progress toast keeps the command in flight and its readback running", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Mute buzzer");
    expect(mocks.toasts).toHaveLength(1);
    expect(mocks.toasts[0]).toMatchObject({ status: "loading" });
    expect(lastTelemetry()).toMatchObject({ enabled: true, pollIntervalMs: 3_000 });

    // The shared toaster lets a loading toast be dismissed. That is not a cancellation.
    act(() => mocks.toasts[0].onClose?.());
    expect(button("Mute buzzer")).toBeDisabled();
    expect(lastTelemetry()).toMatchObject({ enabled: true });
    expect(mocks.toasts).toHaveLength(1);

    // The result still arrives as its own toast once the controller reports.
    await observe(active({ at: START + 1_000, buzzerActive: false }));
    expect(mocks.toasts).toHaveLength(2);
    expect(mocks.toasts[1]).toMatchObject({
      message: "Buzzer muted. Alarms stay active until their cause clears.",
      status: "success",
    });
    expect(lastTelemetry()?.enabled).toBe(false);
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
  });

  test("keeps the toast and readback going after the alarms section unmounts", async () => {
    await observe(active({ at: START - 1_000 }));
    let finish: () => void = () => {};
    mocks.adapter.muteContainerAlarm = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)));
    render(<Tracking />);
    const section = render(<ContainerPlantAlarms settings={settings} />);
    await confirm("Mute buzzer");
    expect(mocks.toasts).toHaveLength(1);
    expect(mocks.toasts[0]).toMatchObject({ message: "Muting the alarm buzzer…", status: "loading" });

    // The operator moves to another tab while the controller still works on the command.
    section.unmount();
    await act(async () => finish());
    expect(mocks.toasts).toHaveLength(1);
    expect(mocks.toasts[0]).toMatchObject({
      message: "Sent; waiting for the controller to report…",
      status: "loading",
    });
    expect(lastTelemetry()).toMatchObject({ enabled: true, pollIntervalMs: 3_000 });

    await observe(active({ at: START + 1_000, buzzerActive: false }));
    expect(mocks.toasts).toHaveLength(1);
    expect(mocks.toasts[0]).toMatchObject({
      message: "Buzzer muted. Alarms stay active until their cause clears.",
      status: "success",
    });
    expect(lastTelemetry()?.enabled).toBe(false);
  });

  test("closing a result toast dismisses the result", async () => {
    await observe(active({ at: START - 1_000 }));
    renderAlarms();
    await confirm("Mute buzzer");
    await observe(active({ at: START + 1_000, buzzerActive: false }));
    const result = mocks.toasts[mocks.toasts.length - 1];
    expect(result).toMatchObject({ status: "success" });
    act(() => result.onClose?.());
    // The spent mute stays spent; a fresh command would start its own toast.
    expect(button("Buzzer off")).toBeDisabled();
    await observe(active({ at: START + 2_000 }));
    expect(button("Mute buzzer")).toBeEnabled();
  });
});

describe("failures", () => {
  test("shows a refusal as unchanged, keeps it visible, and never replays", async () => {
    await observe(active());
    mocks.adapter.muteContainerAlarm = vi.fn().mockRejectedValue(
      Object.assign(new Error("The controller refused the request: not primary. The alarm state was not changed."), {
        writeOutcome: "refused",
      }),
    );
    renderAlarms();
    await confirm("Mute buzzer");
    expectToast("The controller refused the request: not primary. The alarm state was not changed.", "error");
    expect(toast().message).not.toContain("did not confirm");
    const count = mocks.toasts.length;
    const result = toast().message;
    await advance(30_000);
    expect(mocks.toasts).toHaveLength(count);
    expect(toast()).toMatchObject({ message: result, status: "error" });
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
    expect(lastTelemetry()?.enabled).toBe(false);
    act(() => toast().onClose?.());
    // Dismissed: nothing new is reported and the action is offered again.
    expect(mocks.toasts).toHaveLength(count);
    expect(button("Mute buzzer")).toBeEnabled();
  });

  test.each([
    ["mute", "Mute buzzer", "muteContainerAlarm", ALARM_MUTE_OUTCOME_UNKNOWN],
    ["reset", "Reset alarms", "resetContainerAlarm", ALARM_RESET_OUTCOME_UNKNOWN],
  ])("shows an unknown %s outcome as not confirmed and never replays", async (_name, label, method, unknown) => {
    await observe(active());
    mocks.adapter[method] = vi.fn().mockRejectedValue(Object.assign(new Error(unknown), { writeOutcome: "unknown" }));
    renderAlarms();
    await confirm(label);
    expectToast(unknown, "error");
    const count = mocks.toasts.length;
    await advance(60_000);
    expect(mocks.toasts).toHaveLength(count);
    expectToast(unknown, "error");
    expect(mocks.adapter[method]).toHaveBeenCalledOnce();
  });

  test("treats an unclassified failure as an unknown outcome", async () => {
    await observe(active());
    mocks.adapter.muteContainerAlarm = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
    renderAlarms();
    await confirm("Mute buzzer");
    expectToast(ALARM_MUTE_OUTCOME_UNKNOWN, "error");
  });

  test("treats a stalled request as an unknown outcome", async () => {
    await observe(active());
    mocks.adapter.muteContainerAlarm = vi.fn(() => new Promise(() => {}));
    renderAlarms();
    await confirm("Mute buzzer");
    await advance(30_000);
    expectToast(ALARM_MUTE_OUTCOME_UNKNOWN, "error");
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
  });

  test("re-sends once after a sign-in rejection and reports a second rejection as not sent", async () => {
    await observe(active());
    mocks.adapter.muteContainerAlarm = vi.fn().mockRejectedValue({ status: 401, error: { code: 16 } });
    renderAlarms();
    await confirm("Mute buzzer");
    expectToast("Sign in again before trying again. The alarm state was not changed.", "error");
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledTimes(2);
  });

  test("sends the command again after a token refresh when the first was rejected for sign-in", async () => {
    await observe(active({ at: START - 1_000 }));
    mocks.adapter.muteContainerAlarm = vi
      .fn()
      .mockRejectedValueOnce({ status: 401, error: { code: 16 } })
      .mockResolvedValueOnce(undefined);
    renderAlarms();
    await confirm("Mute buzzer");
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledTimes(2);
    expectToast("Sent; waiting", "loading");
  });

  test("never re-sends a failure that is not a sign-in rejection", async () => {
    await observe(active());
    mocks.adapter.muteContainerAlarm = vi.fn().mockRejectedValue({ status: 500, error: { code: 13 } });
    renderAlarms();
    await confirm("Mute buzzer");
    expectToast(ALARM_MUTE_OUTCOME_UNKNOWN, "error");
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
  });

  test("keeps an unknown outcome visible after the section is closed and reopened", async () => {
    await observe(active());
    mocks.adapter.muteContainerAlarm = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
    render(<Tracking />);
    const first = render(<ContainerPlantAlarms settings={settings} />);
    await confirm("Mute buzzer");
    expectToast(ALARM_MUTE_OUTCOME_UNKNOWN, "error");
    const count = mocks.toasts.length;
    first.unmount();
    render(<ContainerPlantAlarms settings={settings} />);
    expect(mocks.toasts).toHaveLength(count);
    expectToast(ALARM_MUTE_OUTCOME_UNKNOWN, "error");
    expect(mocks.adapter.muteContainerAlarm).toHaveBeenCalledOnce();
  });

  test("records a write that finishes after the section closes, without aborting it", async () => {
    await observe(active({ at: START - 1_000 }));
    let finish: () => void = () => {};
    let signal: AbortSignal | undefined;
    mocks.adapter.muteContainerAlarm = vi.fn(
      (params?: { signal?: AbortSignal }) =>
        new Promise<void>((resolve) => {
          signal = params?.signal;
          finish = resolve;
        }),
    );
    render(<Tracking />);
    const first = render(<ContainerPlantAlarms settings={settings} />);
    await confirm("Mute buzzer");
    expectToast("Muting the alarm buzzer…", "loading");
    first.unmount();
    expect(signal?.aborted).toBe(false);
    await act(async () => finish());
    render(<ContainerPlantAlarms settings={settings} />);
    expect(mocks.toasts).toHaveLength(1);
    expectToast("Sent; waiting", "loading");
    expect(button("Mute buzzer")).toBeDisabled();
  });

  test("forgets the outcome when the controller connection changes", async () => {
    await observe(active());
    mocks.adapter.muteContainerAlarm = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
    render(<Tracking />);
    const first = render(<ContainerPlantAlarms settings={settings} />);
    await confirm("Mute buzzer");
    expectToast(ALARM_MUTE_OUTCOME_UNKNOWN, "error");
    first.unmount();
    act(() => useMinerStore.getState().resetDeviceData());
    await observe(active());
    render(<ContainerPlantAlarms settings={settings} />);
    // The new connection has no outcome: the old result toast is taken down and the action is offered again.
    expect(removeToast).toHaveBeenCalledWith(1);
    expect(button("Mute buzzer")).toBeEnabled();
  });
});
