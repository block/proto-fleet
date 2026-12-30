import { act, fireEvent, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { useContainerSettings } from "./containerSettings";
import ContainerSystemControls, { type ControlSection } from "./ContainerSystemControls";
import { useContainerControlWrites } from "./useContainerControlWrites";
import { BREAKER_OUTCOME_UNKNOWN } from "@/protoOS/api/adapters/breakerMessages";
import { recordFanReversalReadback } from "@/protoOS/features/containerHome/hooks/useFanReversalOutcome";
import useMinerStore from "@/protoOS/store/useMinerStore";

const mocks = vi.hoisted(() => ({
  changeConnectionAfterSuccess: false,
  // A host policy that removes the breaker command, as for a caller without the permission.
  breakerRemoved: false,
  adapter: {
    getContainerSettings: vi.fn(),
    setContainerControl: vi.fn(),
    setContainerSetpoint: vi.fn(),
    setMainCircuitBreakerState: vi.fn(),
    getCurrentTelemetry: vi.fn(),
  },
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({
    adapter: mocks.breakerRemoved ? { ...mocks.adapter, setMainCircuitBreakerState: undefined } : mocks.adapter,
  }),
}));
vi.mock("@/protoOS/store/hooks/useAuthRetry", () => {
  const retry = async ({
    request,
    onSuccess,
  }: {
    request: (params: object) => Promise<unknown>;
    onSuccess: (value: unknown) => unknown;
  }) => {
    await onSuccess(await request({}));
    if (mocks.changeConnectionAfterSuccess) useMinerStore.getState().resetDeviceData();
  };
  return { useAuthRetry: () => retry };
});

// A Systems page section: reads the controls once, then renders every card from that read.
const Controls = () => {
  const { loaded, update } = useContainerSettings();
  if (!loaded) return <p role="status">Loading…</p>;
  return (
    <ContainerSystemControls
      settings={loaded.settings}
      settingsRequestedAtMs={loaded.requestedAtMs}
      settingsRequestId={loaded.requestId}
      onRead={update}
    />
  );
};
// The Systems page: Cooling and Power each render their own form from one read of the controls.
const SplitControls = ({ sections }: { sections: ControlSection[][] }) => {
  const { loaded, update } = useContainerSettings();
  if (!loaded) return <p role="status">Loading…</p>;
  return sections.map((section) => (
    <ContainerSystemControls
      key={section.join()}
      settings={loaded.settings}
      settingsRequestedAtMs={loaded.requestedAtMs}
      settingsRequestId={loaded.requestId}
      sections={section}
      onRead={update}
    />
  ));
};

beforeEach(() => {
  vi.resetAllMocks();
  mocks.changeConnectionAfterSuccess = false;
  mocks.breakerRemoved = false;
  useMinerStore.getState().resetDeviceData();
  mocks.adapter.getContainerSettings.mockResolvedValue({
    supported: true,
    controls: [],
    setpoints: [{ name: "coolant_pump_speed_hz", value: 50, unit: "Hz" }],
  });
});
afterEach(() => {
  vi.useRealTimers();
});

const openPumpSpeed = async () => {
  fireEvent.click(await screen.findByRole("button", { name: "Manage coolant pump" }));
  const modal = within(screen.getByRole("dialog", { name: "Manage pump speed settings" }));
  return { modal, input: modal.getByLabelText("Pump speed (Hz)") };
};
const savePumpSpeed = (modal: ReturnType<typeof within>, input: HTMLElement, value: string) => {
  fireEvent.change(input, { target: { value } });
  fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);
};

test("holds a queued dry cooler write when the controller reports a reversal before it is sent", async () => {
  const settings = {
    supported: true,
    controls: [
      { name: "coolant_pump", enabled: true },
      { name: "dry_cooler", enabled: true },
    ],
    setpoints: [],
  };
  mocks.adapter.getContainerSettings.mockResolvedValue({
    ...settings,
    controls: [{ name: "coolant_pump", enabled: false }, settings.controls[1]],
  });
  let finishPumpWrite!: () => void;
  mocks.adapter.setContainerControl
    .mockImplementationOnce(() => new Promise<void>((resolve) => (finishPumpWrite = resolve)))
    .mockResolvedValue(undefined);
  const { result } = renderHook(() => useContainerControlWrites({ settings, settingsRequestedAtMs: 0 }));

  let pumpWrite!: Promise<boolean>;
  let coolerWrite!: Promise<boolean>;
  act(() => {
    pumpWrite = result.current.save("coolant_pump", false, "Coolant pump");
    coolerWrite = result.current.save("dry_cooler", false, "Dry cooler");
  });
  await waitFor(() => expect(mocks.adapter.setContainerControl).toHaveBeenCalledTimes(1));
  act(() =>
    recordFanReversalReadback(useMinerStore.getState().connectionGeneration, {
      status: { state: "inProgress" },
      readAtMs: Date.now(),
    }),
  );

  await act(async () => {
    finishPumpWrite();
    expect(await pumpWrite).toBe(true);
    expect(await coolerWrite).toBe(false);
  });
  expect(mocks.adapter.setContainerControl).toHaveBeenCalledExactlyOnceWith("coolant_pump", false, expect.anything());
  expect(result.current.errors.dry_cooler).toBe("Dry cooler settings are locked while the fan reversal runs.");
});

test("does not refresh the old adapter when the connection changes after write success", async () => {
  render(<Controls />);
  const { modal, input } = await openPumpSpeed();
  const generation = useMinerStore.getState().connectionGeneration;
  mocks.changeConnectionAfterSuccess = true;
  savePumpSpeed(modal, input, "45");
  await waitFor(() => expect(useMinerStore.getState().connectionGeneration).toBeGreaterThan(generation));
  await act(async () => {});
  expect(mocks.adapter.getCurrentTelemetry).not.toHaveBeenCalled();
  expect(mocks.adapter.setContainerSetpoint).toHaveBeenCalledOnce();
  // The write outlived its connection, but the controls must not stay locked behind it.
  await waitFor(() => {
    const save = screen.queryAllByRole("button", { name: "Save" })[0];
    if (save) expect(save).toBeEnabled();
    expect(screen.getByRole("button", { name: "Manage coolant pump" })).toBeEnabled();
  });
});

test("keeps a setpoint write's outcome when the state cannot be re-read", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce({
      supported: true,
      controls: [],
      setpoints: [{ name: "coolant_pump_speed_hz", value: 50, unit: "Hz" }],
    })
    .mockRejectedValueOnce(new Error("Failed to fetch"));
  mocks.adapter.setContainerSetpoint.mockResolvedValue(undefined);
  render(<Controls />);
  const { modal, input } = await openPumpSpeed();
  savePumpSpeed(modal, input, "45");

  const notice = (await screen.findAllByText(/accepted the change, but the current state could not be re-read/))[0];
  expect(notice).not.toHaveTextContent("Could not save");
  expect(screen.queryByText(/Could not save/)).not.toBeInTheDocument();
  expect(mocks.adapter.setContainerSetpoint).toHaveBeenCalledOnce();
});

test("keeps the Manage modal open and holds the mode when a target write cannot be confirmed", async () => {
  const cooler = (auto: boolean) => ({
    supported: true,
    controls: [{ name: "dry_cooler_auto", enabled: auto }],
    setpoints: [
      { name: "dry_cooler_auto_temp_c", value: 30, unit: "C" },
      { name: "dry_cooler_manual_speed_percent", value: 50, unit: "%" },
    ],
  });
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(cooler(true))
    .mockRejectedValueOnce(new Error("Failed to fetch"));
  mocks.adapter.setContainerSetpoint.mockResolvedValue(undefined);
  mocks.adapter.setContainerControl.mockResolvedValue(undefined);
  render(<Controls />);
  fireEvent.click(await screen.findByRole("button", { name: "Manage dry cooler" }));
  const modal = within(screen.getByRole("dialog", { name: "Manage dry cooler settings" }));
  fireEvent.click(modal.getByRole("button", { name: "Manual" }));
  fireEvent.change(modal.getByLabelText("Fan speed (%)"), { target: { value: "65" } });
  fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);

  await modal.findByText(/accepted the change, but the current state could not be re-read/);
  await act(async () => {});
  // The fan speed was accepted but never confirmed, so the mode that depends on it is not written.
  expect(mocks.adapter.setContainerSetpoint).toHaveBeenCalledOnce();
  expect(mocks.adapter.setContainerControl).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog", { name: "Manage dry cooler settings" })).toBeInTheDocument();
});

test("follows a read made by another controls form on the page", async () => {
  const plant = (closed: boolean) => ({
    supported: true,
    controls: [{ name: "coolant_pump", enabled: true }],
    setpoints: [{ name: "coolant_pump_speed_hz", value: 50, unit: "Hz" }],
    mainCircuitBreaker: { closed },
  });
  mocks.adapter.getContainerSettings.mockResolvedValueOnce(plant(true)).mockResolvedValue(plant(false));
  mocks.adapter.setContainerSetpoint.mockResolvedValue(undefined);
  render(<SplitControls sections={[["pump"], ["breaker"]]} />);
  const breaker = await screen.findByRole("region", { name: "Main circuit breaker controls" });
  expect(within(breaker).getByText("Closed")).toBeInTheDocument();
  const { modal, input } = await openPumpSpeed();
  savePumpSpeed(modal, input, "45");

  // The pump form's confirming read saw the breaker open; the breaker form shows that read.
  await waitFor(() => expect(within(breaker).getByText("Open")).toBeInTheDocument());
  expect(within(breaker).getByLabelText("Main circuit breaker closed")).not.toBeChecked();
  expect(mocks.adapter.setMainCircuitBreakerState).not.toHaveBeenCalled();
  expect(mocks.adapter.getContainerSettings).toHaveBeenCalledTimes(2);
});

const breakerOnly = (closed?: boolean) => ({
  supported: false,
  controls: [],
  setpoints: [],
  mainCircuitBreaker: { closed },
});

test("shows the dedicated breaker when ordinary plant controls are unsupported", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(breakerOnly(true));
  render(<Controls />);
  const breaker = await screen.findByRole("region", { name: "Main circuit breaker controls" });
  expect(within(breaker).getByText("Closed")).toBeInTheDocument();
  expect(within(breaker).getByText("Affects the whole container.")).toBeInTheDocument();
  expect(within(breaker).getByLabelText("Main circuit breaker closed")).toBeChecked();
  expect(screen.queryByRole("region", { name: /^(Coolant pump|Dry cooler|Tank lights) controls$/ })).toBeNull();
});

test("hides the breaker unless the controller advertises it", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue({
    supported: true,
    controls: [{ name: "air_conditioner_1", enabled: true }],
    setpoints: [],
  });
  render(<Controls />);
  await screen.findByLabelText("Air conditioner 1 power");
  expect(screen.queryByRole("region", { name: "Main circuit breaker controls" })).not.toBeInTheDocument();
});

test("disables the breaker while its state is unknown", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(breakerOnly(undefined));
  render(<Controls />);
  const breaker = await screen.findByRole("region", { name: "Main circuit breaker controls" });
  expect(within(breaker).getByText("Unavailable")).toBeInTheDocument();
  expect(within(breaker).getByLabelText("Main circuit breaker closed")).toBeDisabled();
});

test("confirms whole-container scope and writes only the dedicated breaker command", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValueOnce(breakerOnly(true)).mockResolvedValue(breakerOnly(false));
  mocks.adapter.setMainCircuitBreakerState.mockResolvedValue(undefined);
  render(<Controls />);
  fireEvent.click(await screen.findByLabelText("Main circuit breaker closed"));

  const dialog = await screen.findByRole("dialog", { name: "Open the main circuit breaker?" });
  expect(within(dialog).getByText(/whole container, not a single tank or module/)).toBeInTheDocument();
  fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(dialog).not.toBeInTheDocument();
  expect(mocks.adapter.setMainCircuitBreakerState).not.toHaveBeenCalled();

  fireEvent.click(screen.getByLabelText("Main circuit breaker closed"));
  fireEvent.click(await screen.findByRole("button", { name: "Open breaker" }));
  await waitFor(() => expect(screen.getByText("Open")).toBeInTheDocument());
  expect(mocks.adapter.setMainCircuitBreakerState).toHaveBeenCalledExactlyOnceWith(false, expect.anything());
  expect(mocks.adapter.setContainerControl).not.toHaveBeenCalled();
});

const confirmBreakerChange = async (action: string) => {
  fireEvent.click(await screen.findByLabelText("Main circuit breaker closed"));
  fireEvent.click(await screen.findByRole("button", { name: action }));
};

test("reports a failed breaker write without replaying it", async () => {
  // The controller closed the breaker even though the write call failed.
  mocks.adapter.getContainerSettings.mockResolvedValueOnce(breakerOnly(false)).mockResolvedValue(breakerOnly(true));
  mocks.adapter.setMainCircuitBreakerState.mockRejectedValue(new Error(BREAKER_OUTCOME_UNKNOWN));
  render(<Controls />);
  await confirmBreakerChange("Close breaker");

  const breaker = screen.getByRole("region", { name: "Main circuit breaker controls" });
  expect(await within(breaker).findByRole("alert")).toHaveTextContent(BREAKER_OUTCOME_UNKNOWN);
  // The state shown afterwards comes from a separate read, never a second write.
  expect(mocks.adapter.getContainerSettings).toHaveBeenCalledTimes(2);
  expect(mocks.adapter.setMainCircuitBreakerState).toHaveBeenCalledOnce();
  expect(within(breaker).getByText("Closed")).toBeInTheDocument();
});

test("reports a stalled breaker write as an unknown outcome without replaying it", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(breakerOnly(false));
  render(<Controls />);
  const toggle = await screen.findByLabelText("Main circuit breaker closed");
  vi.useFakeTimers();
  mocks.adapter.setMainCircuitBreakerState.mockImplementation(() => new Promise(() => {}));
  fireEvent.click(toggle);
  fireEvent.click(screen.getByRole("button", { name: "Close breaker" }));
  await act(async () => {});

  await act(() => vi.advanceTimersByTimeAsync(30_000));
  const breaker = screen.getByRole("region", { name: "Main circuit breaker controls" });
  expect(within(breaker).getByRole("alert")).toHaveTextContent(BREAKER_OUTCOME_UNKNOWN);
  expect(mocks.adapter.setMainCircuitBreakerState).toHaveBeenCalledOnce();
});

test("keeps the breaker write outcome when the state cannot be re-read", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(breakerOnly(false))
    .mockRejectedValueOnce(new Error("Failed to fetch"));
  mocks.adapter.setMainCircuitBreakerState.mockRejectedValue(new Error(BREAKER_OUTCOME_UNKNOWN));
  render(<Controls />);
  await confirmBreakerChange("Close breaker");

  const breaker = screen.getByRole("region", { name: "Main circuit breaker controls" });
  const alert = await within(breaker).findByRole("alert");
  expect(alert).toHaveTextContent(BREAKER_OUTCOME_UNKNOWN);
  expect(alert).toHaveTextContent("The current state could not be re-read.");
  expect(within(breaker).getByText("Unavailable")).toBeInTheDocument();
  expect(mocks.adapter.setMainCircuitBreakerState).toHaveBeenCalledOnce();
});

test("re-reads the breaker on demand after a failed confirming read, without another command", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(breakerOnly(false))
    .mockRejectedValueOnce(new Error("Failed to fetch"))
    .mockResolvedValue(breakerOnly(true));
  mocks.adapter.setMainCircuitBreakerState.mockResolvedValue(undefined);
  render(<Controls />);
  await confirmBreakerChange("Close breaker");

  const breaker = screen.getByRole("region", { name: "Main circuit breaker controls" });
  await within(breaker).findByRole("alert");
  expect(within(breaker).getByText("Unavailable")).toBeInTheDocument();
  expect(within(breaker).getByLabelText("Main circuit breaker closed")).toBeDisabled();
  fireEvent.click(within(breaker).getByRole("button", { name: "Refresh main circuit breaker" }));

  await waitFor(() => expect(within(breaker).getByText("Closed")).toBeInTheDocument());
  expect(within(breaker).getByLabelText("Main circuit breaker closed")).toBeEnabled();
  expect(within(breaker).queryByRole("alert")).not.toBeInTheDocument();
  expect(within(breaker).queryByRole("button", { name: "Refresh main circuit breaker" })).not.toBeInTheDocument();
  expect(mocks.adapter.setMainCircuitBreakerState).toHaveBeenCalledOnce();
  expect(mocks.adapter.getContainerSettings).toHaveBeenCalledTimes(3);
});

test("does not report a confirmed breaker write as failed when the state cannot be re-read", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(breakerOnly(true))
    .mockRejectedValueOnce(new Error("Failed to fetch"));
  mocks.adapter.setMainCircuitBreakerState.mockResolvedValue(undefined);
  render(<Controls />);
  await confirmBreakerChange("Open breaker");

  const breaker = screen.getByRole("region", { name: "Main circuit breaker controls" });
  const alert = await within(breaker).findByRole("alert");
  expect(alert).toHaveTextContent("The controller accepted the change, but the current state could not be re-read.");
  expect(alert).not.toHaveTextContent("Could not save");
  expect(within(breaker).getByText("Unavailable")).toBeInTheDocument();
  expect(mocks.adapter.setMainCircuitBreakerState).toHaveBeenCalledOnce();
});

test("keeps the breaker read-only when the adapter cannot change it", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(breakerOnly(true));
  mocks.breakerRemoved = true;
  render(<Controls />);
  const breaker = await screen.findByRole("region", { name: "Main circuit breaker controls" });
  expect(within(breaker).getByText("Closed")).toBeInTheDocument();
  expect(within(breaker).getByLabelText("Main circuit breaker closed")).toBeDisabled();
  expect(within(breaker).getByText(/cannot change the breaker/)).toBeInTheDocument();
});

// A dry cooler whose manual speed has a documented range the controller may report outside of.
const rangedCooler = (auto: boolean, speed: number) => ({
  supported: true,
  controls: [{ name: "dry_cooler_auto", enabled: auto }],
  setpoints: [
    { name: "dry_cooler_auto_temp_c", value: 30, unit: "C" },
    { name: "dry_cooler_manual_speed_percent", value: speed, unit: "%", min: 20, max: 100 },
  ],
});
const openCooler = async () => {
  fireEvent.click(await screen.findByRole("button", { name: "Manage dry cooler" }));
  return within(screen.getByRole("dialog", { name: "Manage dry cooler settings" }));
};
const saveCooler = (modal: ReturnType<typeof within>) =>
  fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);

test("saves nothing for an untouched fan speed the controller reports outside its range", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(rangedCooler(false, 0));
  render(<Controls />);
  const modal = await openCooler();
  expect(modal.getByLabelText("Fan speed (%)")).toHaveValue("0");
  saveCooler(modal);

  // Unchanged is a no-op, not a range error on a value the operator never entered.
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "Manage dry cooler settings" })).toBeNull());
  expect(screen.queryByText(/Enter a value/)).not.toBeInTheDocument();
  expect(mocks.adapter.setContainerSetpoint).not.toHaveBeenCalled();
  expect(mocks.adapter.setContainerControl).not.toHaveBeenCalled();
});

test("asks for a valid fan speed before switching to Manual on an out-of-range reported speed", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(rangedCooler(true, 0))
    .mockResolvedValueOnce(rangedCooler(true, 60))
    .mockResolvedValue(rangedCooler(false, 60));
  mocks.adapter.setContainerSetpoint.mockResolvedValue(undefined);
  mocks.adapter.setContainerControl.mockResolvedValue(undefined);
  mocks.adapter.getCurrentTelemetry.mockResolvedValue(undefined);
  render(<Controls />);
  const modal = await openCooler();
  fireEvent.click(modal.getByRole("button", { name: "Manual" }));
  saveCooler(modal);

  expect(
    await modal.findByText(
      "The controller reports 0 %, which is outside its range. Enter a value from 20–100 %. The mode command was not sent.",
    ),
  ).toBeInTheDocument();
  expect(mocks.adapter.setContainerSetpoint).not.toHaveBeenCalled();
  expect(mocks.adapter.setContainerControl).not.toHaveBeenCalled();

  // The field is there to take a valid speed, which is written and confirmed before the mode.
  fireEvent.change(modal.getByLabelText("Fan speed (%)"), { target: { value: "60" } });
  saveCooler(modal);
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "Manage dry cooler settings" })).toBeNull());
  expect(mocks.adapter.setContainerSetpoint).toHaveBeenCalledWith(
    "dry_cooler_manual_speed_percent",
    60,
    expect.anything(),
  );
  expect(mocks.adapter.setContainerControl).toHaveBeenCalledWith("dry_cooler_auto", false, expect.anything());
  expect(mocks.adapter.setContainerSetpoint.mock.invocationCallOrder[0]).toBeLessThan(
    mocks.adapter.setContainerControl.mock.invocationCallOrder[0],
  );
});

test("says the mode command was not sent when the fan speed write is rejected in Auto", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(rangedCooler(true, 50));
  mocks.adapter.setContainerSetpoint.mockRejectedValue(
    new Error("The controller did not apply the change. Check the current setting before trying again."),
  );
  render(<Controls />);
  const modal = await openCooler();
  fireEvent.click(modal.getByRole("button", { name: "Manual" }));
  fireEvent.change(modal.getByLabelText("Fan speed (%)"), { target: { value: "65" } });
  saveCooler(modal);

  expect(
    await modal.findByText(
      "The controller did not apply the change. Check the current setting before trying again. The mode command was not sent.",
    ),
  ).toBeInTheDocument();
  await act(async () => {});
  expect(mocks.adapter.setContainerSetpoint).toHaveBeenCalledOnce();
  expect(mocks.adapter.setContainerControl).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog", { name: "Manage dry cooler settings" })).toBeInTheDocument();
});

test("shows a failed mode write in the Manage modal", async () => {
  mocks.adapter.getContainerSettings.mockResolvedValue(rangedCooler(true, 50));
  mocks.adapter.setContainerControl.mockRejectedValue(
    new Error(
      "The command was sent, but the controller could not confirm it. Check the current setting before trying again.",
    ),
  );
  render(<Controls />);
  const modal = await openCooler();
  fireEvent.click(modal.getByRole("button", { name: "Manual" }));
  saveCooler(modal);

  expect(await modal.findByText(/the controller could not confirm it/)).toBeInTheDocument();
  // The reported speed was valid and untouched, so only the mode was sent.
  expect(mocks.adapter.setContainerSetpoint).not.toHaveBeenCalled();
  expect(mocks.adapter.setContainerControl).toHaveBeenCalledOnce();
  expect(screen.getByRole("dialog", { name: "Manage dry cooler settings" })).toBeInTheDocument();
});

test("does not switch to Manual on an out-of-range speed after a mode read failed", async () => {
  mocks.adapter.getContainerSettings
    .mockResolvedValueOnce(rangedCooler(false, 0))
    .mockRejectedValueOnce(new Error("Failed to fetch"))
    .mockResolvedValue(rangedCooler(true, 0));
  mocks.adapter.setContainerControl.mockResolvedValue(undefined);
  render(<Controls />);
  const modal = await openCooler();
  fireEvent.click(modal.getByRole("button", { name: "Auto" }));
  saveCooler(modal);
  // The Auto command applied, but its confirming read failed: the form still holds Manual.
  await modal.findByText(/accepted the change, but the current state could not be re-read/);
  expect(mocks.adapter.setContainerControl).toHaveBeenCalledOnce();

  fireEvent.click(modal.getByRole("button", { name: "Manual" }));
  saveCooler(modal);
  // The re-read before the write finds Auto, so Manual would start on the reported 0 %.
  expect(
    await modal.findByText(
      "The controller reports 0 %, which is outside its range. Enter a value from 20–100 %. The mode command was not sent.",
    ),
  ).toBeInTheDocument();
  expect(mocks.adapter.setContainerControl).toHaveBeenCalledOnce();
  expect(mocks.adapter.setContainerSetpoint).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog", { name: "Manage dry cooler settings" })).toBeInTheDocument();
});
