import { MemoryRouter } from "react-router-dom";
import { act, render, screen } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";

import HashboardStatusCard from "./HashboardStatusCard";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { toCanonicalContainer, toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import { seedHardware, seedHashboards } from "@/protoOS/tests/seedMinerStore";

vi.mock("@/protoOS/components/StatusModal", () => ({ ProtoOSStatusModal: () => null }));

const boardId = getHashboardId("HB-1");

beforeEach(() => {
  const store = useMinerStore.getState();
  store.resetDeviceData();
  store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } }));
  seedHashboards([{ serial: "HB-1", slot: 1 }]);
});

const renderCard = () =>
  render(
    <MemoryRouter>
      <HashboardStatusCard identifier="HB-1" />
    </MemoryRouter>,
  );

const setReadings = (power?: number, hashrate?: number, efficiency?: number | null) =>
  useMinerStore.setState((state) => {
    state.telemetry.hashboards.set(boardId, {
      hashboardId: boardId,
      power: power === undefined ? undefined : { latest: { value: power, units: "W" } },
      hashrate: hashrate === undefined ? undefined : { latest: { value: hashrate, units: "TH/s" } },
      efficiency: efficiency === undefined ? undefined : { latest: { value: efficiency, units: "J/TH" } },
    });
  });

const efficiencyText = () => screen.getByText("Efficiency").parentElement;

test("shows the board MAC and clears the serial when the controller stops reporting it", () => {
  const macAddress = "02:00:00:00:00:01";
  const inventory = (serial?: string) => {
    const slots = [{ occupied: true, hashboard: { macAddress, serial, location: { hashboardPosition: 1 } } }];
    const tanks = [{ id: 1, modules: [{ id: 1, slots }] }];
    return toCanonicalContainer({ containerMap: { tanks } }, {}, {}, "ct1", Date.now()).hardware;
  };
  seedHardware(inventory("HB-123"));
  render(
    <MemoryRouter>
      <HashboardStatusCard identifier={macAddress} />
    </MemoryRouter>,
  );
  expect(screen.getByText("MAC address").parentElement).toHaveTextContent(macAddress);
  expect(screen.getByText("Serial number").parentElement).toHaveTextContent("HB-123");
  act(() => seedHardware(inventory()));
  expect(screen.getByText(macAddress)).toBeVisible();
  expect(screen.queryByText("Serial number")).toBeNull();
  expect(screen.queryByText("HB-123")).toBeNull();
});

test.each([undefined, null])("calculates card efficiency when the stored value is %s", (efficiency) => {
  setReadings(1500, 100, efficiency);
  renderCard();
  expect(efficiencyText()).toHaveTextContent("15.0 J/TH");
  act(() => setReadings(1600, 100, efficiency));
  expect(efficiencyText()).toHaveTextContent("16.0 J/TH");
  act(() => setReadings(1600, 0, efficiency));
  expect(efficiencyText()).toHaveTextContent("—");
});

test("preserves reported efficiency and real zero power", () => {
  setReadings(1500, 100, 16);
  renderCard();
  expect(efficiencyText()).toHaveTextContent("16.0 J/TH");
  act(() => setReadings(0, 100));
  expect(efficiencyText()).toHaveTextContent("0.0 J/TH");
});

test.each([
  [undefined, 100],
  [1500, undefined],
  [1500, 0],
  [1500, -1],
  [-1, 100],
  [Infinity, 100],
  [1500, NaN],
])("keeps a dash when efficiency cannot be calculated from %s W and %s TH/s", (power, hashrate) => {
  setReadings(power, hashrate);
  renderCard();
  expect(efficiencyText()).toHaveTextContent("—");
});

test("shows a serial-only CU1 board and keeps its full preview when the outer rows have no readings", () => {
  const fixture = moduleFixture();
  const board = fixture.hardware.topology!.hashboards.get(getHashboardId("T1-M1-HB1"))!;
  board.asicIds = board.asicIds.slice(52, 286);
  seedHardware(fixture.hardware);
  useMinerStore.getState().telemetry.mergeTelemetry(fixture.telemetry);
  render(
    <MemoryRouter>
      <HashboardStatusCard identifier="T1-M1-HB1" />
    </MemoryRouter>,
  );
  expect(screen.getAllByTestId(/^asic-/)).toHaveLength(312);
  expect(screen.getByText("Serial Number").parentElement).toHaveTextContent("T1-M1-HB1");
  expect(screen.queryByText("MAC address")).not.toBeInTheDocument();
  expect(screen.getByTestId("asic-0-0")).not.toHaveAttribute("data-value");
  expect(screen.getByTestId("asic-2-0")).toHaveAttribute("data-value", "32");
  expect(screen.getByTestId("asic-11-25")).not.toHaveAttribute("data-value");
});

test("CT1 attention previews keep their temperature fault colors", () => {
  const fixture = moduleFixture("attention");
  const store = useMinerStore.getState();
  seedHardware(fixture.hardware);
  store.telemetry.mergeTelemetry(fixture.telemetry);
  render(
    <MemoryRouter>
      <HashboardStatusCard identifier="T1-M1-HB3" />
    </MemoryRouter>,
  );
  const cells = screen.getAllByTestId(/^asic-/);
  expect(cells).toHaveLength(312);
  const hotCells = cells.filter((cell) => Number(cell.dataset.value) === 85);
  expect(hotCells).toHaveLength(19);
  hotCells.forEach((cell) => expect(cell).toHaveStyle({ backgroundColor: "var(--color-intent-critical-fill)" }));
});
