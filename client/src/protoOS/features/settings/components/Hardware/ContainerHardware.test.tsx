import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, test } from "vitest";
import { ContainerHardwareView } from "./ContainerHardware";
import { containerInventory } from "./containerInventory";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import { asDeviceId, type SystemInfoData } from "@/protoOS/store/contract";
import { Fleet, LightningAlt, Speedometer, ThemeLight } from "@/shared/assets/icons";

const systemInfo: SystemInfoData = {
  identity: { deviceId: asDeviceId("device:ct1"), deviceType: "container", adapterId: "mdk-v2", macAddresses: [] },
  moduleModel: "ct1",
  controlBoard: { model: "Control Server", serialNumber: "CB-001", machineName: "Primary" },
  operatingSystem: { version: "2.0.0" },
};

describe("Container hardware settings", () => {
  test.each([
    { name: "Modules", Icon: Fleet },
    { name: "PSUs", Icon: LightningAlt },
    { name: "CDU", Icon: Speedometer },
    { name: "Lights", Icon: ThemeLight },
  ])("uses the Figma icon for $name", ({ name, Icon }) => {
    render(<ContainerHardwareView />);
    const expected = render(<Icon />);
    const card = screen.getByRole("button", { name: `${name} —` });
    expect(card.querySelector("svg")?.outerHTML).toBe(expected.container.querySelector("svg")?.outerHTML);
  });

  test("keeps unavailable inventory visible as dashes without a load-error message", () => {
    render(<ContainerHardwareView />);
    expect(screen.getAllByText("—")).toHaveLength(13);
    expect(screen.getByRole("button", { name: "Hashboards —" })).toBeDisabled();
    expect(screen.queryByText(/Could not load|try again/i)).not.toBeInTheDocument();
  });
  test("counts the entire container and opens a scrollable hashboard inventory", () => {
    const { hardware } = tanksFixture(6, 16);
    render(<ContainerHardwareView hardware={hardware} />);
    expect(screen.getByRole("button", { name: "Tanks 6 units" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Modules 96 units" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Hashboards 288 units" }));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getAllByRole("row")).toHaveLength(289);
    expect(within(dialog).getByText("T1-M01-1")).toBeInTheDocument();
    expect(within(dialog).getByText("T6-M16-3")).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Close dialog" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  test("does not invent inventory counts from the design or plant readings", () => {
    const { hardware, telemetry } = tanksFixture(1, 1, true);
    hardware.psus.clear();
    telemetry.psus.clear();
    for (const module of hardware.topology!.modules.values()) module.psuIds = [];
    render(<ContainerHardwareView hardware={hardware} />);
    for (const name of [
      "PSUs",
      "Controllers",
      "CDU",
      "Coolant pumps",
      "Dry cooler fans",
      "PDUs",
      "A/C",
      "Lights",
      "Control cabinet",
      "Alarm",
    ]) {
      expect(screen.getByRole("button", { name: `${name} —` })).toBeDisabled();
    }
  });

  test("shows the responding controller identity without claiming a second controller", () => {
    const { hardware } = tanksFixture(1, 1);
    render(<ContainerHardwareView hardware={hardware} systemInfo={systemInfo} />);
    fireEvent.click(screen.getByRole("button", { name: "Controllers 1 unit" }));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).queryByText("MAC address")).not.toBeInTheDocument();
    expect(within(dialog).getByText("CB-001")).toBeInTheDocument();
    expect(within(dialog).getByText("2.0.0")).toBeInTheDocument();
    expect(within(dialog).getAllByRole("row")).toHaveLength(2);
  });

  test("uses reported serial numbers, never a MAC address in the serial-number column", () => {
    const { hardware } = tanksFixture(1, 1);
    const board = hardware.hashboards.values().next().value!;
    const node = hardware.topology!.hashboards.get(board.ref.id)!;
    board.identity = node.identity = { kind: "mac", value: "aa:bb:cc:dd:ee:ff" };
    board.serialNumber = "HB-001";
    board.firmware = { version: "0.12.4" };
    const rows = () => containerInventory(hardware).find((group) => group.name === "Hashboards")!.items!;
    render(<ContainerHardwareView hardware={hardware} />);
    fireEvent.click(screen.getByRole("button", { name: "Hashboards 3 units" }));
    const dialog = within(screen.getByRole("dialog"));
    expect(dialog.getByRole("columnheader", { name: "MAC address" })).toBeInTheDocument();
    const row = within(dialog.getByRole("row", { name: /T1-M01-1/ }));
    expect(row.getByText("aa:bb:cc:dd:ee:ff")).toBeInTheDocument();
    expect(row.getByText("HB-001")).toBeInTheDocument();
    expect(row.getByText("0.12.4")).toBeInTheDocument();
    expect(rows()[1].macAddress).toBeUndefined();
    delete board.serialNumber;
    expect(rows()[0].serialNumber).toBeUndefined();
  });
});
