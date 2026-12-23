import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { useContainerSettings } from "./containerSettings";
import ContainerSystemControls from "./ContainerSystemControls";
import { FAN_REVERSAL_OUTCOME_UNKNOWN } from "@/protoOS/api/adapters/fanReversalMessages";
import type { ContainerSettings, DryCoolerFanReversalStatus } from "@/protoOS/api/adapters/types";
import { asComponentId, asContainerId } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { Toaster } from "@/shared/features/toaster";

const mocks = vi.hoisted(() => ({
  isFleetHosted: false,
  readOnly: false,
  adapter: {
    getContainerSettings: vi.fn(),
    setContainerControl: vi.fn(),
    setContainerSetpoint: vi.fn(),
    runDryCoolerFanReversal: vi.fn(),
    getCurrentTelemetry: vi.fn(),
  },
}));
const readOnlyAdapter = { ...mocks.adapter, runDryCoolerFanReversal: undefined };
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({
    adapter: mocks.readOnly ? readOnlyAdapter : mocks.adapter,
    isFleetHosted: mocks.isFleetHosted,
  }),
}));
// The real useAuthRetry runs; only the token refresh is stubbed, and it always succeeds. The stub
// is one stable object, as the real hook's result is, so effects that depend on it do not re-run.
const auth = vi.hoisted(() => ({
  handleAuthErrors: ({
    error,
    onError,
    onSuccess,
  }: {
    error: { status?: number };
    onError?: (error: unknown) => void;
    onSuccess?: () => unknown;
  }) => (error?.status === 401 ? onSuccess?.() : onError?.(error)),
}));
vi.mock("@/protoOS/store/hooks/useAuth", () => ({ useAuthErrors: () => auth }));

// The Systems page Cooling section: reads the controls once, then renders the dry cooler and fan
// reversal cards from that read, as `CoolingControls` does.
const Cooling = () => {
  const { loaded, update } = useContainerSettings();
  if (!loaded) return <p role="status">Loading…</p>;
  return (
    <ContainerSystemControls
      sections={["cooler", "fanReversal"]}
      settings={loaded.settings}
      settingsRequestedAtMs={loaded.requestedAtMs}
      onRead={update}
    />
  );
};

const settings = (status?: DryCoolerFanReversalStatus, auto = true): ContainerSettings => ({
  supported: true,
  controls: [
    { name: "dry_cooler", enabled: true },
    { name: "dry_cooler_auto", enabled: auto },
  ],
  setpoints: [],
  dryCoolerFanReversal: { status },
});
const standby = settings({ state: "stopped", durationMinutes: 7 });

beforeEach(() => {
  vi.resetAllMocks();
  mocks.isFleetHosted = false;
  mocks.readOnly = false;
  useMinerStore.getState().resetDeviceData();
  render(<Toaster />);
  useMinerStore.setState((state) => {
    for (const slot of [1, 2, 3]) {
      const id = asComponentId(`ct1:fan:${slot}`);
      state.hardware.fans.set(id, {
        ref: { id, kind: "fan", owner: { kind: "container", id: asContainerId("ct1") } },
        slot,
      });
    }
  });
  mocks.adapter.getContainerSettings.mockResolvedValue(standby);
});
afterEach(() => {
  vi.useRealTimers();
});

const section = () => screen.getByRole("region", { name: "Fan reversal" });
const openConfirmation = async () => {
  fireEvent.click(await screen.findByRole("button", { name: "Run fan reversal" }));
  return screen.findByRole("dialog", { name: "Fan reversal" });
};

test("names the duration and the affected fans before sending one dedicated command", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(standby)
    .mockResolvedValue(settings({ state: "finished", durationMinutes: 7 }));
  let finish!: (status: DryCoolerFanReversalStatus) => void;
  mocks.adapter.runDryCoolerFanReversal.mockImplementation(() => new Promise((resolve) => (finish = resolve)));
  render(<Cooling />);
  expect(await screen.findByRole("button", { name: "Run fan reversal" })).toBeEnabled();

  const dialog = await openConfirmation();
  expect(dialog).toHaveTextContent("Reverse all 3 dry cooler fans for 7 minutes?");
  fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(dialog).not.toBeInTheDocument();
  expect(mocks.adapter.runDryCoolerFanReversal).not.toHaveBeenCalled();

  const confirm = await openConfirmation();
  fireEvent.click(within(confirm).getByRole("button", { name: "Reverse fans" }));
  // The button carries the run while it is away from standby.
  expect(await within(section()).findByRole("button", { name: "Running · 7 min" })).toBeDisabled();
  // The PLC owns the cooler while the procedure runs.
  expect(screen.getByLabelText("Dry cooler power")).toBeDisabled();
  expect(screen.getByText("Dry cooler settings are locked while the fan reversal runs.")).toBeInTheDocument();

  await act(async () => finish({ state: "finished", durationMinutes: 7 }));
  expect(await within(screen.getByTestId("toast")).findByRole("status")).toHaveTextContent(
    "Fan reversal finished after 7 minutes.",
  );
  expect(within(section()).getByText("Finished, on standby")).toBeInTheDocument();
  expect(within(section()).queryByText(/finished after/)).not.toBeInTheDocument();
  expect(within(section()).queryByRole("button", { name: "Dismiss" })).not.toBeInTheDocument();
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledExactlyOnceWith(7, expect.anything());
  expect(mocks.adapter.setContainerControl).not.toHaveBeenCalled();
  expect(screen.getByLabelText("Dry cooler power")).toBeEnabled();
});

test("shows one result toast even if Cooling is closed before the run finishes", async () => {
  let finish!: (status: DryCoolerFanReversalStatus) => void;
  mocks.adapter.runDryCoolerFanReversal.mockImplementation(() => new Promise((resolve) => (finish = resolve)));
  const view = render(<Cooling />);
  fireEvent.click(within(await openConfirmation()).getByRole("button", { name: "Reverse fans" }));
  view.unmount();

  await act(async () => finish({ state: "finished", durationMinutes: 7 }));
  expect(await screen.findByTestId("toast")).toHaveTextContent("Fan reversal finished after 7 minutes.");
  render(<Cooling />);
  await screen.findByRole("button", { name: "Run fan reversal" });
  expect(screen.getAllByTestId("toast")).toHaveLength(1);
});

test("reports a controller refusal and sends nothing else", async () => {
  const refusal = Object.assign(
    new Error(
      "The controller refused the request: a dry-cooler fan reversal is already in progress. The fan reversal did not start.",
    ),
    { writeOutcome: "refused" },
  );
  mocks.adapter.runDryCoolerFanReversal.mockRejectedValue(refusal);
  render(<Cooling />);
  fireEvent.click(within(await openConfirmation()).getByRole("button", { name: "Reverse fans" }));

  expect(within(await screen.findByTestId("toast")).getByRole("alert")).toHaveTextContent(refusal.message);
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledOnce();
  expect(screen.getByRole("button", { name: "Run fan reversal" })).toBeEnabled();
});

test("reports a run that stopped before finishing as failed", async () => {
  mocks.adapter.runDryCoolerFanReversal.mockResolvedValue({ state: "stopped", durationMinutes: 7 });
  render(<Cooling />);
  fireEvent.click(within(await openConfirmation()).getByRole("button", { name: "Reverse fans" }));
  expect(await screen.findByTestId("toast")).toHaveTextContent(
    "Fan reversal stopped early. Check the dry cooler and its alarms before you try again.",
  );
});

test("holds another run after an unknown outcome until a newer reading, and never resends", async () => {
  mocks.adapter.runDryCoolerFanReversal.mockRejectedValue(
    Object.assign(new Error(FAN_REVERSAL_OUTCOME_UNKNOWN), { writeOutcome: "unknown" }),
  );
  render(<Cooling />);
  const dialog = await openConfirmation();
  vi.useFakeTimers({ shouldAdvanceTime: true });
  fireEvent.click(within(dialog).getByRole("button", { name: "Reverse fans" }));

  expect(await screen.findByTestId("toast")).toHaveTextContent(FAN_REVERSAL_OUTCOME_UNKNOWN);
  expect(screen.getByRole("button", { name: "Waiting for a new reading" })).toBeDisabled();
  // Wait for a new settings read before allowing a change.
  expect(screen.getByLabelText("Dry cooler power")).toBeDisabled();

  mocks.adapter.getContainerSettings.mockResolvedValueOnce(settings({ state: "unknown" }));
  await act(() => vi.advanceTimersByTimeAsync(3_000));
  expect(screen.getByRole("button", { name: "Checking controller state" })).toBeDisabled();
  expect(screen.getByLabelText("Dry cooler power")).toBeEnabled();

  await act(() => vi.advanceTimersByTimeAsync(3_000));
  await waitFor(() => expect(screen.getByRole("button", { name: "Run fan reversal" })).toBeEnabled());
  expect(screen.getByLabelText("Dry cooler power")).toBeEnabled();
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledOnce();
});

test("re-sends once after a sign-in rejection that the token refresh recovers", async () => {
  mocks.adapter.runDryCoolerFanReversal
    .mockRejectedValueOnce({ status: 401, error: { code: 16 } })
    .mockResolvedValueOnce({ state: "finished", durationMinutes: 7 });
  render(<Cooling />);
  fireEvent.click(within(await openConfirmation()).getByRole("button", { name: "Reverse fans" }));
  expect(await screen.findByText(/finished after 7 minutes/)).toBeInTheDocument();
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledTimes(2);
});

test("reports a second sign-in rejection as not started", async () => {
  mocks.adapter.runDryCoolerFanReversal.mockRejectedValue({ status: 401, error: { code: 16 } });
  render(<Cooling />);
  fireEvent.click(within(await openConfirmation()).getByRole("button", { name: "Reverse fans" }));
  expect(await screen.findByTestId("toast")).toHaveTextContent(
    "The fan reversal did not start. Sign in and try again.",
  );
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledTimes(2);
});

test("never re-sends a failure that is not a sign-in rejection", async () => {
  mocks.adapter.runDryCoolerFanReversal.mockRejectedValue({ status: 500, error: { code: 13 } });
  render(<Cooling />);
  fireEvent.click(within(await openConfirmation()).getByRole("button", { name: "Reverse fans" }));
  expect(await screen.findByTestId("toast")).toHaveTextContent(FAN_REVERSAL_OUTCOME_UNKNOWN);
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledOnce();
});

test("keeps reading until the controller reports a settled state", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValueOnce(settings({ state: "unknown" })).mockResolvedValue(standby);
  vi.useFakeTimers({ shouldAdvanceTime: true });
  render(<Cooling />);
  expect(await screen.findByRole("button", { name: "Checking controller state" })).toBeDisabled();

  await act(() => vi.advanceTimersByTimeAsync(3_000));
  await waitFor(() => expect(screen.getByRole("button", { name: "Run fan reversal" })).toBeEnabled());
});

test("locks the dry cooler when another operator starts a reversal after standby", async () => {
  mocks.isFleetHosted = true;
  vi.useFakeTimers({ shouldAdvanceTime: true });
  render(<Cooling />);
  const power = await screen.findByLabelText("Dry cooler power");
  expect(power).toBeEnabled();
  fireEvent.click(power);
  const dialog = await screen.findByRole("dialog", { name: "Turn off Dry cooler?" });
  const turnOff = within(dialog).getByRole("button", { name: "Turn off" });
  expect(turnOff).toBeEnabled();

  mocks.adapter.getContainerSettings.mockResolvedValue(settings({ state: "inProgress", durationMinutes: 7 }));
  await act(() => vi.advanceTimersByTimeAsync(15_000));
  expect(turnOff).toBeDisabled();
  expect(power).toBeDisabled();
  fireEvent.click(turnOff);
  expect(mocks.adapter.setContainerControl).not.toHaveBeenCalled();
  expect(mocks.adapter.runDryCoolerFanReversal).not.toHaveBeenCalled();

  mocks.adapter.getContainerSettings.mockResolvedValue(settings({ state: "finished", durationMinutes: 7 }));
  await act(() => vi.advanceTimersByTimeAsync(3_000));
  expect(turnOff).toBeEnabled();
  expect(power).toBeEnabled();
});

test("locks an open reversal confirmation when another operator starts a run", async () => {
  mocks.isFleetHosted = true;
  vi.useFakeTimers({ shouldAdvanceTime: true });
  render(<Cooling />);
  const reverse = within(await openConfirmation()).getByRole("button", { name: "Reverse fans" });
  expect(reverse).toBeEnabled();

  mocks.adapter.getContainerSettings.mockResolvedValue(settings({ state: "inProgress", durationMinutes: 7 }));
  await act(() => vi.advanceTimersByTimeAsync(15_000));
  expect(reverse).toBeDisabled();
  fireEvent.click(reverse);
  expect(mocks.adapter.runDryCoolerFanReversal).not.toHaveBeenCalled();
});

test("keeps holding another run after the unknown outcome is dismissed", async () => {
  mocks.adapter.runDryCoolerFanReversal.mockRejectedValue(
    Object.assign(new Error(FAN_REVERSAL_OUTCOME_UNKNOWN), { writeOutcome: "unknown" }),
  );
  render(<Cooling />);
  const dialog = await openConfirmation();
  vi.useFakeTimers({ shouldAdvanceTime: true });
  fireEvent.click(within(dialog).getByRole("button", { name: "Reverse fans" }));
  await screen.findByTestId("toast");

  fireEvent.click(screen.getByRole("button", { name: "Dismiss notification" }));
  expect(screen.queryByRole("button", { name: "Dismiss notification" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Waiting for a new reading" })).toBeDisabled();

  await act(() => vi.advanceTimersByTimeAsync(3_000));
  await waitFor(() => expect(screen.getByRole("button", { name: "Run fan reversal" })).toBeEnabled());
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledOnce();
});

test("does not release the hold on a reading requested before the run settled", async () => {
  let fail!: (error: unknown) => void;
  mocks.adapter.runDryCoolerFanReversal.mockImplementation(() => new Promise((_resolve, reject) => (fail = reject)));
  render(<Cooling />);
  const dialog = await openConfirmation();
  vi.useFakeTimers({ shouldAdvanceTime: true });
  fireEvent.click(within(dialog).getByRole("button", { name: "Reverse fans" }));
  await within(section()).findByRole("button", { name: "Running · 7 min" });

  // A poll goes out while the run is open and is answered only after the run settles.
  let answerPoll!: (value: ContainerSettings) => void;
  mocks.adapter.getContainerSettings.mockImplementationOnce(() => new Promise((resolve) => (answerPoll = resolve)));
  await act(() => vi.advanceTimersByTimeAsync(3_000));
  await act(async () => fail(Object.assign(new Error(FAN_REVERSAL_OUTCOME_UNKNOWN), { writeOutcome: "unknown" })));
  await screen.findByTestId("toast");
  await act(async () => answerPoll(standby));

  expect(screen.getByRole("button", { name: "Waiting for a new reading" })).toBeDisabled();
  await act(() => vi.advanceTimersByTimeAsync(3_000));
  await waitFor(() => expect(screen.getByRole("button", { name: "Run fan reversal" })).toBeEnabled());
});

test("holds a run while a plant controls change is being saved", async () => {
  mocks.adapter.setContainerControl.mockImplementation(() => new Promise(() => {}));
  render(<Cooling />);
  await screen.findByRole("button", { name: "Run fan reversal" });
  fireEvent.click(screen.getByLabelText("Dry cooler power"));
  fireEvent.click(
    within(await screen.findByRole("dialog", { name: /^Turn off/ })).getByRole("button", { name: "Turn off" }),
  );

  await waitFor(() => expect(screen.getByRole("button", { name: "Run fan reversal" })).toBeDisabled());
  expect(screen.getByText("Wait for the current setting to save.")).toBeInTheDocument();
  expect(mocks.adapter.runDryCoolerFanReversal).not.toHaveBeenCalled();
});

test("warns when the dry cooler mode reads differently after the run", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(standby)
    .mockResolvedValue(settings({ state: "finished", durationMinutes: 7 }, false));
  mocks.adapter.runDryCoolerFanReversal.mockResolvedValue({ state: "finished", durationMinutes: 7 });
  render(<Cooling />);
  fireEvent.click(within(await openConfirmation()).getByRole("button", { name: "Reverse fans" }));
  expect(await screen.findByTestId("toast")).toHaveTextContent("Dry cooler mode changed from Auto to Manual.");
  // The card shows the mode the controller reads now, so the next change starts from it.
  const cooler = screen.getByRole("region", { name: "Dry cooler controls" });
  await waitFor(() => expect(within(cooler).getByText("Manual")).toBeInTheDocument());
});

test("keeps the procedure read-only while the controller reports it running", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(settings({ state: "inProgress", durationMinutes: 4 }));
  render(<Cooling />);
  expect(await screen.findByRole("button", { name: "Running · 4 min" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "Run fan reversal" })).not.toBeInTheDocument();
  expect(screen.getByLabelText("Dry cooler power")).toBeDisabled();
});

test.each([
  ["starting", "Starting · 7 min"],
  ["inProgress", "Running · 7 min"],
] as const)("shows the controller's %s state in Fleet", async (state, label) => {
  mocks.isFleetHosted = true;
  mocks.adapter.getContainerSettings.mockResolvedValue(settings({ state, durationMinutes: 7 }));
  render(<Cooling />);
  expect(await screen.findByRole("button", { name: label })).toBeDisabled();
});

test("offers confirmation for the Fleet command", async () => {
  mocks.isFleetHosted = true;
  render(<Cooling />);
  expect(await openConfirmation()).toBeInTheDocument();
  expect(screen.getByText("Stopped")).toBeInTheDocument();
});

test("hides the reversal control when Fleet does not grant it", async () => {
  mocks.isFleetHosted = true;
  mocks.readOnly = true;
  render(<Cooling />);
  await screen.findByLabelText("Dry cooler power");
  expect(screen.queryByRole("region", { name: "Fan reversal" })).not.toBeInTheDocument();
});

test("starts one readback poll while the Fleet request waits", async () => {
  mocks.isFleetHosted = true;
  mocks.adapter.runDryCoolerFanReversal.mockReturnValue(new Promise(() => undefined));
  render(<Cooling />);
  const dialog = await openConfirmation();
  vi.useFakeTimers({ shouldAdvanceTime: true });
  mocks.adapter.getContainerSettings.mockResolvedValue(settings({ state: "starting", durationMinutes: 7 }));
  fireEvent.click(within(dialog).getByRole("button", { name: "Reverse fans" }));

  await act(() => vi.advanceTimersByTimeAsync(3_000));

  expect(screen.getByRole("button", { name: "Starting · 7 min" })).toBeDisabled();
  expect(mocks.adapter.getContainerSettings).toHaveBeenCalledTimes(2);
  expect(mocks.adapter.runDryCoolerFanReversal).toHaveBeenCalledOnce();
});

test("hides the procedure unless the controller advertises it", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  mocks.adapter.getContainerSettings.mockResolvedValue({ ...standby, dryCoolerFanReversal: undefined });
  render(<Cooling />);
  await screen.findByLabelText("Dry cooler power");
  expect(screen.queryByRole("region", { name: "Fan reversal" })).not.toBeInTheDocument();
  await act(() => vi.advanceTimersByTimeAsync(15_000));
  expect(mocks.adapter.getContainerSettings).toHaveBeenCalledOnce();
});
