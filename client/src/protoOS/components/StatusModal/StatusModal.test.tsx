import { useState } from "react";
import { MemoryRouter } from "react-router-dom";
import { act, fireEvent, render, renderHook, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";

import StatusModal from "./StatusModal";
import { toCanonicalErrors as rigErrors } from "@/protoOS/api/adapters/mdkV1/normalize";
import {
  boardFaultWithoutHealthFixture,
  moduleFixture,
  partialModuleFixture,
} from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import {
  toCanonicalContainer,
  toCanonicalSystemInfo,
  toErrorObservations,
} from "@/protoOS/api/adapters/mdkV2/normalize";
import ModuleModal from "@/protoOS/features/tanks/components/ModuleModal/ModuleModal";
import { type ContainerTopology, type MinerError, ROOT_MODULE_KEY } from "@/protoOS/store/contract";
import { useDetailedErrors, useHasIssues } from "@/protoOS/store/hooks/useMinerStatus";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import { seedHardware, seedHashboards } from "@/protoOS/tests/seedMinerStore";

vi.mock("@/protoOS/api/hooks/useTelemetry", () => ({ useTelemetry: () => ({}) }));
vi.mock("@/protoOS/api/hooks/useCoolingStatus", () => ({ useCoolingStatus: () => ({}) }));
vi.mock("@/protoOS/api/hooks/useErrors", () => ({ useErrors: () => ({}) }));
vi.mock("@/protoOS/api/hooks/useHashboardStatus", () => ({ useHashboardStatus: () => ({}) }));
const wakeMiner = vi.hoisted(() => vi.fn());
vi.mock("@/protoOS/hooks/useWakeMiner", () => ({ useWakeMiner: () => ({ wakeMiner }) }));
vi.mock("@/protoOS/hooks/status", () => ({ useMinerStatusTitle: () => ({ title: "Miner" }) }));
const useMinerHosting = vi.hoisted(() => vi.fn());
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting }));

beforeEach(() => {
  useMinerHosting.mockReturnValue({ minerRoot: "" });
  wakeMiner.mockReset();
  useMinerStore.getState().resetDeviceData();
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  // jsdom has no layout; model visible controls for the focus trap.
  vi.spyOn(HTMLElement.prototype, "getClientRects").mockReturnValue([{}] as unknown as DOMRectList);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

test("PSU details show named temperatures and identity, and qualify stale data even with a single fault", () => {
  vi.useFakeTimers();
  const fixture = seed();
  const psu = [...fixture.hardware.psus.values()][0];
  useMinerStore.setState((state) => {
    Object.assign(state.hardware.psus.get(psu.ref.id)!, {
      manufacturer: "Acme",
      hardwareRevision: "R3",
      firmware: { application: { version: "2.3.4" } },
    });
    const readings = state.telemetry.psus.get(psu.ref.id)!.rawObservations!;
    for (const sample of readings.temperatures) sample.observedAt = Date.now() - 119_000;
    readings.thermalState = [];
  });
  useMinerStore.getState().minerStatus.setErrors([fault(psu.ref, "Previously reported PSU warning")]);
  render(<StatusModal componentAddress={psu.ref} onClose={() => {}} />);
  const dialog = within(screen.getByRole("dialog"));
  for (const [label, value] of [
    ["PSU inlet", "50"],
    ["SR heatsink", "58"],
    ["PFC heatsink", "55"],
  ]) {
    expect(dialog.getByText(label).parentElement).toHaveTextContent(value);
  }
  for (const [label, value] of [
    ["Vendor", "Acme"],
    ["Hardware revision", "R3"],
    ["Firmware Version", "2.3.4"],
  ]) {
    expect(dialog.getByText(label).parentElement).toHaveTextContent(value);
  }
  expect(dialog.getByText("Thermal status unavailable")).toBeInTheDocument();
  act(() => vi.advanceTimersByTime(1_000));
  expect(dialog.getByText("PSU inlet").parentElement).toHaveTextContent("Stale");
  expect(dialog.getByText(/Temperatures stale/)).toBeInTheDocument();
  expect(dialog.getByText("Previously reported PSU warning")).toBeInTheDocument();
});

const seed = (fixture = moduleFixture()) => {
  const store = useMinerStore.getState();
  store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1-story", product: "CT1" } }));
  seedHardware(fixture.hardware);
  store.telemetry.mergeTelemetry(fixture.telemetry);
  return fixture;
};

test("PSU details show the last reported thermal fault while controller time is unknown", () => {
  useMinerHosting.mockReturnValue({ minerRoot: "", adapter: { telemetryNow: () => NaN } });
  const fixture = seed();
  const psu = [...fixture.hardware.psus.values()][0];
  useMinerStore.setState((state) => {
    const readings = state.telemetry.psus.get(psu.ref.id)!.rawObservations!;
    for (const sample of readings.thermalState) sample.health = "fault";
  });
  render(<StatusModal componentAddress={psu.ref} onClose={() => {}} />);
  const dialog = screen.getByRole("dialog", { name: /PSU status/ });
  expect(dialog).toHaveTextContent("Last reported over-temperature fault (age unknown)");
  expect(dialog).toHaveTextContent("Status unknown");
});

const fault = (component: MinerError["component"], message: string): MinerError => ({
  id: message,
  code: "fault",
  severity: "warning",
  owner: component!.owner,
  component,
  message,
});

test("module info opens the exact board and PSU, traps focus, and restores the module opener", () => {
  const fixture = seed();
  const topology = fixture.hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = [...topology.modules.values()][1];
  const board = fixture.hardware.hashboards.get(module.hashboardIds[0])!;
  const psu = fixture.hardware.psus.get(module.psuIds[0])!;
  useMinerStore
    .getState()
    .minerStatus.setErrors([
      fault(board.ref, "Selected board warning"),
      fault(psu.ref, "Selected PSU warning"),
      fault([...fixture.hardware.hashboards.values()][0].ref, "Other module fault"),
    ]);
  render(
    <MemoryRouter>
      <ModuleModal module={module} tank={tank} topology={topology} />
    </MemoryRouter>,
  );
  const moduleDialog = screen.getByRole("dialog", { name: "Modules" });
  const boardOpener = within(moduleDialog).getByRole("button", { name: "Board 1 info" });
  const psuOpener = within(moduleDialog).getByRole("button", { name: "More info" });
  boardOpener.focus();
  fireEvent.click(boardOpener);
  const details = screen.getByRole("dialog", { name: /Hashboard status.*Tank 1.*Module 2.*Board 1/ });
  expect(details).toHaveTextContent("T1-M2-HB1");
  expect(details).toHaveTextContent("Selected board warning");
  expect(details).not.toHaveTextContent("Other module fault");
  expect(details).not.toHaveTextContent("Selected PSU warning");
  expect(details.contains(document.activeElement)).toBe(true);
  const controls = within(details).getAllByRole("button");
  controls[controls.length - 1].focus();
  fireEvent.keyDown(document, { key: "Tab" });
  expect(controls[0]).toHaveFocus();
  fireEvent.keyDown(document, { key: "Escape" });
  expect(boardOpener).toHaveFocus();
  expect(moduleDialog).toBeInTheDocument();
  psuOpener.focus();
  fireEvent.click(psuOpener);
  const psuDetails = screen.getByRole("dialog", { name: /PSU status.*Module 2/ });
  expect(psuDetails).toHaveTextContent("PSU-2");
  expect(psuDetails).toHaveTextContent("Selected PSU warning");
  act(() => useMinerStore.getState().minerStatus.setErrors([]));
  expect(psuDetails).not.toHaveTextContent("Selected PSU warning");
  fireEvent.click(within(psuDetails).getAllByRole("button", { name: "Done" })[0]);
  expect(psuOpener).toHaveFocus();
});

test("shows the CT1 board MAC and clears the serial when the controller stops reporting it", () => {
  const macAddress = "02:00:00:00:00:01";
  const serialNumber = "HB-123";
  const inventory = (serial?: string) => {
    const slots = [{ occupied: true, hashboard: { macAddress, serial, location: { hashboardPosition: 1 } } }];
    const tanks = [{ id: 1, modules: [{ id: 1, slots }] }];
    return toCanonicalContainer({ containerMap: { tanks } }, {}, {}, "ct1", Date.now()).hardware;
  };
  useMinerStore.getState().systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } }));
  const hardware = inventory(serialNumber);
  const board = hardware.hashboards.get(getHashboardId(macAddress))!;
  seedHardware(hardware);
  render(<StatusModal componentAddress={board.ref} onClose={() => {}} />);
  const details = within(screen.getByRole("dialog", { name: /Hashboard status/ }));
  expect(details.getByText("MAC address").parentElement).toHaveTextContent(macAddress);
  expect(details.getByText("Serial number").parentElement).toHaveTextContent(serialNumber);

  act(() => seedHardware(inventory()));
  expect(details.getByText("MAC address").parentElement).toHaveTextContent(macAddress);
  expect(details.queryByText("Serial number")).not.toBeInTheDocument();
  expect(details.queryByText(serialNumber)).not.toBeInTheDocument();
});

test("resolves rig error navigation to canonical IDs and preserves hardware and readings", () => {
  const store = useMinerStore.getState();
  seedHashboards([{ serial: "RIG-HB-3", slot: 3, board: "R2" }]);
  store.minerStatus.setErrors(rigErrors([{ source: "hashboard", slot: 3, message: "Rig board warning" }]));
  useMinerStore.setState((state) => {
    const hashboardId = getHashboardId("RIG-HB-3");
    state.telemetry.hashboards.set(hashboardId, { hashboardId, hashrate: { latest: { value: 123.4, units: "TH/s" } } });
  });
  const Wrapper = () => {
    const [open, setOpen] = useState(true);
    return <StatusModal open={open} onClose={() => setOpen(false)} />;
  };
  render(<Wrapper />);
  fireEvent.click(screen.getByText("Rig board warning"));
  const details = screen.getByRole("dialog", { name: /Hashboard status.*Hashboard 3/ });
  expect(details).toHaveTextContent("RIG-HB-3");
  expect(details).toHaveTextContent("123.4 TH/S");
  expect(details).toHaveTextContent("Rig board warning");
  expect(within(details).queryByText("Mining status")).not.toBeInTheDocument();
  expect(within(details).queryByText("Isolation")).not.toBeInTheDocument();
  fireEvent.click(within(details).getByRole("button", { name: "Go back" }));
  expect(screen.getByRole("dialog", { name: "Miner status" })).toBeInTheDocument();
});

test("replaces all owners' active errors on refresh", () => {
  const fixture = seed();
  const boards = [...fixture.hardware.hashboards.values()];
  const { result } = renderHook(() => useDetailedErrors());
  act(() => useMinerStore.getState().minerStatus.setErrors([fault(boards[0].ref, "one"), fault(boards[3].ref, "two")]));
  expect(result.current.map((error) => error.message)).toEqual(["one", "two"]);
  act(() => useMinerStore.getState().minerStatus.setErrors([fault(boards[3].ref, "two")]));
  expect(result.current.map((error) => error.message)).toEqual(["two"]);
  act(() => useMinerStore.getState().minerStatus.setErrors([]));
  expect(result.current).toEqual([]);
});

test("identifies identical faults by component before navigating to the selected board", () => {
  const fixture = seed();
  const boards = [...fixture.hardware.hashboards.values()];
  useMinerStore.getState().minerStatus.setErrors([
    { ...fault(boards[0].ref, "Hashrail fault"), id: "module-1-fault" },
    { ...fault(boards[3].ref, "Hashrail fault"), id: "module-2-fault" },
  ]);
  render(<StatusModal onClose={() => {}} />);
  expect(screen.getByRole("button", { name: /Hashrail fault.*Tank 1.*Module 1.*Board 1/ })).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /Hashrail fault.*Tank 1.*Module 2.*Board 1/ }));
  expect(screen.getByRole("dialog", { name: /Hashboard status.*Module 2.*Board 1/ })).toHaveTextContent("T1-M2-HB1");
});

test("module status shows a known warning until it clears even when another board is unavailable", () => {
  const { hardware } = seed();
  const [module, other] = [...hardware.topology!.modules.values()];
  const [missing, second] = module.hashboardIds;
  const otherBoard = hardware.hashboards.get(other.hashboardIds[0])!;
  const { setErrors } = useMinerStore.getState().minerStatus;
  useMinerStore.setState((state) => {
    state.telemetry.hashboards.delete(missing);
  });
  setErrors([
    {
      id: "hot",
      code: "hot",
      message: "High temperature",
      severity: "warning",
      owner: { kind: "hashboard", id: second },
    },
    fault(otherBoard.ref, "Other module fault"),
  ]);

  render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={() => {}} />);
  const summary = screen.getByRole("dialog", { name: "Tank 1 · Module 1 status" });
  expect(summary).toHaveTextContent("Needs attention");
  expect(within(summary).getByText("1 component affected · 1 reported issue")).toBeInTheDocument();
  expect(summary).not.toHaveTextContent("Other module fault");
  const [warning, unavailable] = within(summary).getAllByRole("button", { name: /Board [12]/ });
  expect(warning).toHaveAccessibleName(/High temperature.*Board 2/);
  expect(unavailable).toHaveAccessibleName(/Readings unavailable.*Board 1/);
  fireEvent.click(warning);
  expect(screen.getByRole("dialog", { name: /Hashboard status.*Board 2/ })).toHaveTextContent("High temperature");

  act(() => setErrors([]));
  fireEvent.keyDown(document, { key: "Escape" });
  expect(screen.getByRole("dialog")).toHaveTextContent("Status unknown");
  expect(screen.queryByText("High temperature")).not.toBeInTheDocument();
});

test("keeps board and power supply faults when only the missing board supplied the module ID", () => {
  const { partial, errors } = partialModuleFixture();
  const [module] = [...partial.hardware.topology!.modules.values()];
  expect(errors.reports[0].owner.id).not.toBe(module.id);
  seed(partial);
  useMinerStore.getState().minerStatus.setErrors(errors);
  render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={() => {}} />);
  expect(screen.getByRole("dialog", { name: "Tank 1 · Module 1 status" })).toHaveTextContent("Needs attention");
  fireEvent.click(screen.getByRole("button", { name: /Stack 2.*Tank 1.*Module 1.*Board 2/ }));
  expect(screen.getByRole("dialog", { name: /Hashboard status.*Module 1.*Board 2/ })).toHaveTextContent("HB2");
  fireEvent.keyDown(document, { key: "Escape" });
  fireEvent.click(screen.getByRole("button", { name: /Power supply fault.*Tank 1.*Module 1.*PSU 1/ }));
  expect(screen.getByRole("dialog", { name: /PSU status.*Module 1/ })).toHaveTextContent("Power supply fault");
});

test("does not switch open power supply details to a replacement module after a partial map", () => {
  const { partial, errors } = partialModuleFixture();
  seed(partial);
  useMinerStore.getState().minerStatus.setErrors(errors);
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Power supply fault.*PSU 1/ }));
  expect(screen.getByRole("dialog")).toHaveTextContent("PSU2");
  const replacement = partialModuleFixture("replacement").original;
  act(() => useMinerStore.getState().telemetry.mergeTelemetry(replacement.telemetry));
  const detail = screen.getByRole("dialog", { name: /PSU status/ });
  expect(detail).not.toHaveTextContent("PSU2");
  expect(within(detail).getByRole("status")).toHaveTextContent("The controller cannot locate this power supply.");
  expect(screen.getByRole("button", { name: /Back to Container/ })).toBeInTheDocument();
});

test.each(["M1", "M2"])("drops the previous supply fault after a replacement in module %s", (moduleId) => {
  const { original, errors } = partialModuleFixture();
  seed(original);
  useMinerStore.getState().minerStatus.setErrors(errors);
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Power supply fault.*PSU 1/ }));
  expect(screen.getByRole("dialog")).toHaveTextContent("PSU2");
  const replacement = partialModuleFixture(moduleId, "PSU3").original;
  act(() => useMinerStore.getState().telemetry.mergeTelemetry(replacement.telemetry));
  const detail = screen.getByRole("dialog", { name: /PSU status/ });
  expect(detail).not.toHaveTextContent("Power supply fault");
  expect(detail).not.toHaveTextContent("PSU3");
  expect(within(detail).getByText("Tank 1 · Module 1 · PSU 1")).toBeInTheDocument();
  expect(within(detail).getByRole("status")).toHaveTextContent("The power supply has changed.");
  fireEvent.click(screen.getByRole("button", { name: /Back to Container/ }));
  expect(screen.getByRole("dialog")).not.toHaveTextContent("Power supply fault");
  expect(screen.getByRole("button", { name: /Stack 2.*Board 2/ })).toBeInTheDocument();
});

test.each(["address", "observation"])(
  "keeps the selected supply through a partial map without error details (%s)",
  (source) => {
    const { original, partial } = partialModuleFixture();
    seed(original);
    const [psu] = original.hardware.psus.values();
    render(
      <StatusModal
        scope={{ kind: "container" }}
        componentAddress={source === "address" ? psu.ref : undefined}
        onClose={() => {}}
      />,
    );
    if (source === "observation") fireEvent.click(screen.getByRole("button", { name: /Readings unavailable.*PSU 1/ }));
    expect(screen.getByRole("dialog", { name: /PSU status/ })).toHaveTextContent("PSU2");
    act(() => useMinerStore.getState().telemetry.mergeTelemetry(partial.telemetry));
    expect(screen.getByRole("dialog", { name: /PSU status/ })).toHaveTextContent("PSU2");
  },
);

test("shows a controller alarm without a severity in the status dialog and the issue alert", () => {
  seed();
  const alarms = toErrorObservations({}, "ct1-story", { alarms: [{ name: "Pump alarm" }] });
  useMinerStore.getState().minerStatus.setErrors(alarms);
  expect(renderHook(() => useHasIssues()).result.current).toBe(true);
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  expect(screen.getByRole("dialog")).toHaveTextContent("Severity unknown: Pump alarm");
});

test("keeps an open power supply warning when a partial map changes the module ID", () => {
  const { original, partial, errors } = partialModuleFixture();
  seed(original);
  useMinerStore.getState().minerStatus.setErrors(errors);
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Power supply fault.*PSU 1/ }));
  const detail = () => screen.getByRole("dialog", { name: /PSU status.*Module 1/ });
  expect(detail()).toHaveTextContent("Power supply fault");
  act(() => useMinerStore.getState().telemetry.mergeTelemetry(partial.telemetry));
  expect([...useMinerStore.getState().hardware.topology!.modules.keys()]).toEqual([
    ...partial.hardware.topology!.modules.keys(),
  ]);
  expect(detail()).toHaveTextContent("Power supply fault");
  act(() => useMinerStore.getState().minerStatus.setErrors([]));
  expect(detail()).not.toHaveTextContent("Power supply fault");
});

test("keeps a replacement fault out of the previous supply's open details before inventory updates", () => {
  const old = partialModuleFixture("M1", "OLD");
  const current = partialModuleFixture("M1", "NEW");
  seed(old.original);
  const store = useMinerStore.getState();
  const sequence = () => store.beginStoreWrite().requestId;
  store.telemetry.mergeTelemetry(old.original.telemetry, sequence());
  store.minerStatus.setErrors(old.errors, NaN, sequence());
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Power supply fault.*PSU 1/ }));
  const details = () => screen.getByRole("dialog", { name: /PSU status/ });
  expect(details()).toHaveTextContent("OLD");
  act(() => store.minerStatus.setErrors(current.errors, NaN, sequence()));
  expect(details()).toHaveTextContent("The power supply has changed.");
  expect(details()).not.toHaveTextContent("OLD");
  expect(details()).not.toHaveTextContent("Power supply fault");
  fireEvent.click(within(details()).getByRole("button", { name: /Back to/ }));
  expect(screen.getByRole("button", { name: /Power supply fault.*PSU 1/ })).toBeInTheDocument();
});

test("opens the selected fault when two supply serials share a module position", () => {
  const old = partialModuleFixture("M1", "OLD");
  const current = partialModuleFixture("M1", "NEW");
  seed(old.original);
  const store = useMinerStore.getState();
  const report = (fixture: typeof old) => fixture.errors.reports.find((error) => error.component?.kind === "psu")!;
  store.minerStatus.setErrors(
    [
      { ...report(old), message: "Previous fault" },
      { ...report(current), message: "Replacement fault" },
    ],
    NaN,
    store.beginStoreWrite().requestId,
  );
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Replacement fault.*PSU 1/ }));
  const detail = screen.getByRole("dialog", { name: /PSU status/ });
  expect(detail).toHaveTextContent("Replacement fault");
  expect(detail).not.toHaveTextContent("Previous fault");
  expect(detail).not.toHaveTextContent("OLD");
});

test("shows a replacement supply fault without showing the old serial while the hardware map catches up", () => {
  const old = partialModuleFixture("M1", "OLD");
  const current = partialModuleFixture("M1", "NEW");
  seed(old.original);
  const store = useMinerStore.getState();
  const sequence = () => store.beginStoreWrite().requestId;
  store.telemetry.mergeTelemetry(old.original.telemetry, sequence());
  store.minerStatus.setErrors(current.errors, NaN, sequence());
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Power supply fault.*PSU 1/ }));
  const details = () => screen.getByRole("dialog", { name: /PSU status/ });
  expect(details()).toHaveTextContent("Power supply fault");
  expect(within(details()).getByRole("status")).toHaveTextContent("The power supply has changed.");
  expect(details()).not.toHaveTextContent("OLD");
  act(() => store.telemetry.mergeTelemetry(current.original.telemetry, sequence()));
  expect(details()).toHaveTextContent("NEW");
  expect(details()).toHaveTextContent("Power supply fault");
  expect(details()).not.toHaveTextContent("The power supply has changed.");
});

test("the alert clears when only a previous power supply reported an issue", () => {
  const { original, errors } = partialModuleFixture();
  seed(original);
  const { setErrors } = useMinerStore.getState().minerStatus;
  setErrors(errors.reports.filter((error) => error.component?.kind === "psu"));
  const { result } = renderHook(() => useHasIssues());
  expect(result.current).toBe(true);
  const replacement = partialModuleFixture("M1", "PSU3");
  act(() => useMinerStore.getState().telemetry.mergeTelemetry(replacement.partial.telemetry));
  expect(result.current).toBe(false);
  act(() => setErrors(replacement.errors));
  expect(result.current).toBe(true);
});

test("does not repeat missing health notices for offline boards", () => {
  const { hardware } = seed();
  const [module] = hardware.topology!.modules.values();
  useMinerStore.setState((state) => {
    Object.assign(state.telemetry.hashboards.get(module.hashboardIds[0])!, {
      health: "offline",
      disconnected: true,
      miningStatus: "unknown",
      reportedIssueCount: null,
    });
  });
  render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Offline.*Board 1/ }));
  expect(screen.getByRole("dialog")).toHaveTextContent("Offline");
  expect(screen.queryByText("Health readings are unavailable.")).not.toBeInTheDocument();
});

test("keeps the operating fault in board details when the controller omits health", () => {
  seed(boardFaultWithoutHealthFixture());
  render(<StatusModal scope={{ kind: "container" }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Fault reported.*Board 1/ }));
  const detail = screen.getByRole("dialog", { name: /Hashboard status.*Board 1/ });
  expect(detail).toHaveTextContent("Board 1 · Fault");
  expect(detail).toHaveTextContent("Health readings are unavailable.");
  expect(detail).not.toHaveTextContent("Status unknown");
});

test("explains missing health in board details while keeping the reported mining state", () => {
  const { hardware } = seed();
  const [module] = [...hardware.topology!.modules.values()];
  useMinerStore.setState((state) => {
    state.telemetry.hashboards.get(module.hashboardIds[0])!.reportedIssueCount = null;
  });
  render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={() => {}} />);
  fireEvent.click(screen.getByRole("button", { name: /Readings unavailable.*Board 1/ }));
  const detail = screen.getByRole("dialog", { name: /Hashboard status.*Board 1/ });
  expect(detail).toHaveTextContent("Status unknown");
  expect(detail).toHaveTextContent("Health readings are unavailable.");
  expect(detail).toHaveTextContent("Mining statusMining");
});

test("module summary keeps a single PSU fault clickable and dismiss returns to its refreshed scope", () => {
  const fixture = seed();
  const module = [...fixture.hardware.topology!.modules.values()][1];
  const psu = fixture.hardware.psus.get(module.psuIds[0])!;
  const outside = [...fixture.hardware.hashboards.values()][0];
  useMinerStore
    .getState()
    .minerStatus.setErrors([fault(psu.ref, "PSU temperature fault"), fault(outside.ref, "Outside fault")]);
  const onClose = vi.fn();
  render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={onClose} />);
  const summary = screen.getByRole("dialog", { name: "Tank 1 · Module 2 status" });
  expect(summary).toHaveTextContent("1 component affected");
  expect(summary).not.toHaveTextContent("Outside fault");
  fireEvent.click(within(summary).getByRole("button", { name: /PSU temperature fault.*Module 2.*PSU 1/ }));
  expect(screen.getByRole("dialog", { name: /PSU status.*Module 2/ })).toHaveTextContent("PSU-2");
  act(() => useMinerStore.getState().minerStatus.setErrors([]));
  fireEvent.keyDown(document, { key: "Escape" });
  expect(onClose).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog", { name: "Tank 1 · Module 2 status" })).toHaveTextContent(
    "All components operational",
  );
  expect(screen.queryByText("PSU temperature fault")).not.toBeInTheDocument();
});

test("module summary stops claiming operational health when PSU evidence expires without a poll", () => {
  vi.useFakeTimers();
  const fixture = seed();
  const module = [...fixture.hardware.topology!.modules.values()][0];
  render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={() => {}} />);
  expect(screen.getByText("All components operational")).toBeInTheDocument();

  act(() => vi.advanceTimersByTime(120_000));
  expect(screen.queryByText("All components operational")).not.toBeInTheDocument();
  expect(screen.getByText("Status unknown")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /Readings unavailable.*PSU 1/ }));
  const details = screen.getByRole("dialog", { name: /PSU status/ });
  expect(details).toHaveTextContent("Thermal status stale");
});

test("shows one shared PSU issue with reporting boards and ages, and clears it on recovery", () => {
  vi.useFakeTimers();
  const fixture = seed();
  const module = [...fixture.hardware.topology!.modules.values()][0];
  const psu = fixture.hardware.psus.get(module.psuIds[0])!;
  const boards = module.hashboardIds.map((id) => fixture.hardware.hashboards.get(id)!);
  useMinerStore.getState().minerStatus.setErrors([
    {
      ...fault(psu.ref, "Power supply fault"),
      reportedBy: boards.slice(0, 2).map((board, index) => ({
        component: board.ref,
        label: `Board ${index + 1}`,
        observedAt: index === 0 ? Date.now() : undefined,
      })),
    },
  ]);
  useMinerStore.setState((state) => {
    state.telemetry.hashboards.get(boards[0].ref.id)!.health = "fault";
  });
  const { unmount } = render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={() => {}} />);
  expect(screen.getByRole("dialog")).toHaveTextContent("1 reported issue");
  expect(screen.queryByText("Fault reported; details unavailable")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /Power supply fault.*PSU 1/ }));
  const details = screen.getByRole("dialog", { name: /PSU status/ });
  expect(details).toHaveTextContent("Reported by Board 1, Board 2 (age unavailable)");
  act(() => vi.advanceTimersByTime(120_000));
  expect(details).toHaveTextContent("Board 1 (stale)");
  unmount();
  render(<StatusModal componentAddress={boards[0].ref} onClose={() => {}} />);
  const boardDetails = screen.getByRole("dialog", { name: /Hashboard status/ });
  expect(boardDetails).toHaveTextContent("Power supply fault");
  expect(boardDetails).toHaveTextContent("Board 1 (stale)");
  act(() => useMinerStore.getState().minerStatus.setErrors([]));
  expect(boardDetails).not.toHaveTextContent("Power supply fault");
  expect(boardDetails).not.toHaveTextContent("Reported by");
});

test("container summary retains the wake action without offering container power in a tank summary", () => {
  const fixture = seed();
  const tank = [...(fixture.hardware.topology as ContainerTopology).tanks.values()][0];
  useMinerStore.setState((state) => {
    state.minerStatus.operationalByOwner.set(ROOT_MODULE_KEY, {
      owner: { kind: "container", id: (fixture.hardware.topology as ContainerTopology).containerId },
      resource: { status: "ready", updatedAtMs: 1 },
      miningStatus: "stopped",
    });
  });
  const onClose = vi.fn();
  const { rerender } = render(<StatusModal onClose={onClose} />);
  expect(screen.getByText("Container is asleep")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Wake miner" }));
  expect(onClose).toHaveBeenCalledOnce();
  expect(wakeMiner).toHaveBeenCalledOnce();
  rerender(<StatusModal scope={{ kind: "tank", id: tank.id }} onClose={onClose} />);
  expect(screen.queryByRole("button", { name: "Wake miner" })).not.toBeInTheDocument();
});

test("tank drill-down restores the summary scroll position and reopen starts at the summary", () => {
  const fixture = seed();
  const tank = [...(fixture.hardware.topology as ContainerTopology).tanks.values()][0];
  const board = [...fixture.hardware.hashboards.values()][0];
  useMinerStore.getState().minerStatus.setErrors([fault(board.ref, "Board fault")]);
  const { rerender } = render(<StatusModal scope={{ kind: "tank", id: tank.id }} open onClose={() => {}} />);
  const summary = screen.getByRole("dialog", { name: "Tank 1 status" });
  const scroller = within(summary).getByTestId("modal");
  fireEvent.scroll(scroller, { target: { scrollTop: 240 } });
  fireEvent.click(within(summary).getByRole("button", { name: /Board fault/ }));
  expect(scroller.scrollTop).toBe(0);
  fireEvent.click(screen.getByRole("button", { name: "Back to Tank 1" }));
  expect(scroller.scrollTop).toBe(240);
  fireEvent.click(screen.getByRole("button", { name: /Board fault/ }));
  rerender(<StatusModal scope={{ kind: "tank", id: tank.id }} open={false} onClose={() => {}} />);
  rerender(<StatusModal scope={{ kind: "tank", id: tank.id }} open onClose={() => {}} />);
  expect(screen.getByRole("dialog", { name: "Tank 1 status" })).toBeInTheDocument();
});

test("module health button opens its own scope and Done in details returns to it", () => {
  const fixture = seed();
  const topology = fixture.hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = [...topology.modules.values()][1];
  const psu = fixture.hardware.psus.get(module.psuIds[0])!;
  useMinerStore.getState().minerStatus.setErrors([fault(psu.ref, "PSU fault")]);
  render(
    <MemoryRouter>
      <ModuleModal module={module} tank={tank} topology={topology} />
    </MemoryRouter>,
  );
  const opener = screen.getByRole("button", { name: "Tank 1 · Module 2 health: Needs attention" });
  opener.focus();
  fireEvent.click(opener);
  fireEvent.click(screen.getByRole("button", { name: /PSU fault.*Module 2/ }));
  const detail = screen.getByRole("dialog", { name: /PSU status/ });
  fireEvent.click(within(detail).getAllByRole("button", { name: "Done" })[0]);
  const summary = screen.getByRole("dialog", { name: "Tank 1 · Module 2 status" });
  expect(summary).toHaveTextContent("PSU fault");
  fireEvent.click(within(summary).getByRole("button", { name: "Close dialog" }));
  expect(opener).toHaveFocus();
  act(() => useMinerStore.getState().minerStatus.setErrors([]));
  expect(opener).toHaveAccessibleName("Tank 1 · Module 2 health: All components operational");
});

test("uses the container modal while container topology is still loading", () => {
  useMinerStore.getState().systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } }));
  render(<StatusModal onClose={() => {}} />);
  expect(screen.getByRole("dialog", { name: "Container status" })).toBeInTheDocument();
  expect(screen.queryByRole("dialog", { name: "Miner status" })).not.toBeInTheDocument();
});

test.each([
  { observation: "Sleeping", miningStatus: "stopped", isolated: false, statusLabel: "Stopped" },
  { observation: "Sleeping", miningStatus: "curtailed", isolated: false, statusLabel: "Curtailed" },
  { observation: "Sleeping", miningStatus: "stopped", isolated: true, statusLabel: "Stopped" },
] as const)(
  "retains $statusLabel / $observation details and updates them on recovery",
  ({ observation, miningStatus, isolated, statusLabel }) => {
    const fixture = seed();
    const module = [...fixture.hardware.topology!.modules.values()][0];
    const boardId = module.hashboardIds[0];
    useMinerStore.setState((state) => {
      Object.assign(state.telemetry.hashboards.get(boardId)!, { miningStatus, isolated });
    });
    render(<StatusModal scope={{ kind: "module", id: module.id }} onClose={() => {}} />);
    fireEvent.click(screen.getByRole("button", { name: new RegExp(`${observation}.*Board 1`) }));
    const details = screen.getByRole("dialog", { name: /Hashboard status/ });
    expect(within(details).getByText("Mining status").parentElement).toHaveTextContent(statusLabel);
    expect(within(details).getByText("Isolation").parentElement).toHaveTextContent(
      isolated ? "Isolated" : "Not isolated",
    );

    act(() =>
      useMinerStore.setState((state) => {
        Object.assign(state.telemetry.hashboards.get(boardId)!, { miningStatus: "mining", isolated: false });
      }),
    );
    expect(within(details).getByText("Mining status").parentElement).toHaveTextContent("Mining");
    expect(details).not.toHaveTextContent(statusLabel);
    expect(within(details).getByText("Isolation").parentElement).toHaveTextContent("Not isolated");
    fireEvent.click(within(details).getByRole("button", { name: /Back to/ }));
    expect(screen.getByRole("dialog", { name: "Tank 1 · Module 1 status" })).toHaveTextContent(
      "All components operational",
    );
  },
);

test("missing CT1 operational readings remain unknown in component details", () => {
  const fixture = seed();
  const board = [...fixture.hardware.hashboards.values()][0];
  useMinerStore.setState((state) => {
    state.telemetry.hashboards.delete(board.ref.id);
  });
  render(<StatusModal componentAddress={board.ref} onClose={() => {}} showBackButton={false} />);
  const details = screen.getByRole("dialog", { name: /Hashboard status/ });
  expect(within(details).getByText("Mining status").parentElement).toHaveTextContent("Unknown");
  expect(within(details).getByText("Isolation").parentElement).toHaveTextContent("Unknown");
});

test.each(["fault", "degraded"] as const)(
  "preserves %s health without error messages and clears it on recovery",
  (health) => {
    const fixture = seed();
    const board = [...fixture.hardware.hashboards.values()][0];
    useMinerStore.setState((state) => {
      state.telemetry.hashboards.set(board.ref.id, { hashboardId: board.ref.id, health });
    });
    render(<StatusModal componentAddress={board.ref} onClose={() => {}} showBackButton={false} />);
    const details = screen.getByRole("dialog", { name: /Hashboard status/ });
    const label = health === "fault" ? "Fault" : "Degraded";
    expect(details).toHaveTextContent(`Tank 1 · Module 1 · Board 1 · ${label}`);
    act(() =>
      useMinerStore.setState((state) => {
        state.telemetry.hashboards.set(board.ref.id, { hashboardId: board.ref.id, health: "ok" });
      }),
    );
    expect(details).not.toHaveTextContent(label);
  },
);

test("shows unknown CT1 health and unavailable readings without enabling commands", () => {
  const fixture = seed();
  const board = [...fixture.hardware.hashboards.values()][0];
  useMinerStore.setState((state) => {
    state.telemetry.hashboards.set(board.ref.id, { hashboardId: board.ref.id, health: "unknown" });
  });
  render(<StatusModal componentAddress={board.ref} onClose={() => {}} showBackButton={false} />);
  const details = screen.getByRole("dialog", { name: /Hashboard status/ });
  expect(details).toHaveTextContent("Status unknown");
  expect(within(details).getAllByText("N/A")).toHaveLength(5);
  expect(within(details).queryByRole("button", { name: /wake|reboot|locate/i })).not.toBeInTheDocument();
});
