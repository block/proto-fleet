import { MemoryRouter, Route, Routes, useLocation, useNavigate, useParams } from "react-router-dom";
import { act, render, screen, within } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import HashboardTemperature from "./HashboardTemperature";
import { toCanonicalHardware } from "@/protoOS/api/adapters/mdkV1/normalize";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { toCanonicalContainer, toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import MinerHostingContext from "@/protoOS/contexts/MinerHostingContext/MinerHostingContext";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

vi.mock("@/protoOS/api", () => ({ useTelemetry: vi.fn() }));
vi.mock("./Asic/AsicTableWrapper", () => ({ default: () => <div>ASIC grid</div> }));
const id = getHashboardId("T1-M1-HB1");
const setReadings = (power: number, hashrate: number, efficiency?: number) =>
  useMinerStore.setState((state) => {
    state.telemetry.hashboards.set(id, {
      hashboardId: id,
      power: { latest: { value: power, units: "W" } },
      hashrate: { latest: { value: hashrate, units: "TH/s" } },
      efficiency: efficiency === undefined ? undefined : { latest: { value: efficiency, units: "J/TH" } },
    });
  });
function BoardPage({ readingsStale }: { readingsStale?: boolean }) {
  const { serial } = useParams();
  return <HashboardTemperature serial={serial!} readingsStale={readingsStale} />;
}
function Location() {
  const location = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <p data-testid="location">
        {location.pathname}
        {location.search}
      </p>
      <button onClick={() => navigate(-1)}>History back</button>
    </>
  );
}
function showPage(readingsStale = false) {
  return render(
    <MemoryRouter initialEntries={["/modules/1/1", "/modules/1/1/T1-M1-HB1"]}>
      <Location />
      <Routes>
        <Route path="/modules/:tankId/:moduleId/:serial" element={<BoardPage readingsStale={readingsStale} />} />
        <Route path="/modules/:tankId/:moduleId" element={<p>Module modal</p>} />
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  const store = useMinerStore.getState();
  store.resetDeviceData();
  store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } }));
  seedHardware(moduleFixture().hardware);
  setReadings(1500, 100);
});

test("CT1 shows five ordered stats with live calculated or reported efficiency", () => {
  showPage();
  const stats = screen.getAllByTestId("stats-item");
  expect(stats).toHaveLength(5);
  expect(stats.map((item) => item.textContent)).toEqual([
    expect.stringContaining("High ASIC temp"),
    expect.stringContaining("Avg ASIC temp"),
    expect.stringContaining("Power usage"),
    expect.stringContaining("Efficiency15.0"),
    expect.stringContaining("Total board hashrate"),
  ]);
  act(() => setReadings(2000, 100, 17));
  expect(stats[3]).toHaveTextContent("17.0");
  act(() => setReadings(2000, 0));
  expect(stats[3]).toHaveTextContent("—");
});

test("offers performance tests for one physical board and hides them if another MAC reports the same serial", () => {
  const mac = "02:00:00:00:00:01";
  const inventory = (neighborSerial: string, serial = "HB-1") =>
    toCanonicalContainer(
      {
        containerMap: {
          tanks: [
            {
              id: 1,
              modules: [
                {
                  id: 1,
                  slots: [
                    { occupied: true, hashboard: { macAddress: mac, serial } },
                    { occupied: true, hashboard: { macAddress: "02:00:00:00:00:02", serial: neighborSerial } },
                  ],
                },
              ],
            },
          ],
        },
      },
      {},
      {},
      "ct1",
      Date.now(),
    ).hardware;
  seedHardware(inventory("HB-2"));
  const adapter = { performanceTests: {} } as MinerAdapter;
  render(
    <MemoryRouter>
      <MinerHostingContext.Provider
        value={{
          adapter,
          resolution: { status: "ready", adapterId: "mdk-v2", adapter },
          minerRoot: "",
          closeButton: null,
          mode: "direct",
          metadata: {},
        }}
      >
        <HashboardTemperature serial={mac} />
      </MinerHostingContext.Provider>
    </MemoryRouter>,
  );
  expect(screen.getByText(mac)).toHaveTextContent(`${mac} · S/N HB-1`);
  expect(screen.getByText("Performance tests")).toBeVisible();
  act(() => useMinerStore.getState().hardware.batchAddHashboards([{ serial: mac }]));
  expect(screen.getByText("Performance tests")).toBeVisible();
  act(() => seedHardware(inventory(" hb-1 ")));
  expect(screen.queryByText("Performance tests")).toBeNull();
  expect(screen.getByText(mac)).toHaveTextContent(`${mac} · S/N HB-1`);
  act(() => seedHardware(inventory("HB-2", "")));
  expect(screen.getByText(mac)).toBeVisible();
  expect(screen.queryByText(/S\/N HB-1/)).toBeNull();
});

test("switches boards within the module route using replace, and returns to the module", async () => {
  const user = userEvent.setup();
  showPage();
  expect(screen.getByRole("navigation", { name: "Breadcrumb" })).toHaveTextContent("Tank 1/Module 1");
  await user.click(screen.getByRole("button", { name: "Board 1" }));
  await user.click(screen.getByText("Board 2"));
  expect(screen.getByTestId("location")).toHaveTextContent("/modules/1/1/T1-M1-HB2");
  expect(screen.getByText("ASIC grid")).toBeInTheDocument();
  expect(screen.getByRole("navigation", { name: "Breadcrumb" })).toHaveTextContent("Tank 1/Module 1");
  await user.click(screen.getByRole("button", { name: "History back" }));
  expect(screen.getByText("Module modal")).toBeInTheDocument();
});

test.each(["Back to module", "Done"])("%s returns to the module", async (name) => {
  showPage();
  await userEvent.click(screen.getByRole("button", { name }));
  expect(screen.getByText("Module modal")).toBeInTheDocument();
});

test("rig keeps its four stats and dismissal icon", () => {
  useMinerStore
    .getState()
    .systemInfo.setSystemInfo({ ...toCanonicalSystemInfo({ info: { id: "r2", product: "R2" } }), moduleModel: "r2" });
  seedHardware(
    toCanonicalHardware({ "hashboards-info": [{ hb_sn: "T1-M1-HB1", slot: 1 }] }, { deviceId: "r2", profile: "r2" }),
  );
  showPage();
  expect(within(screen.getByTestId("stats-container")).getAllByTestId("stats-item")).toHaveLength(4);
  expect(screen.getByRole("button", { name: "Close hashboards" })).toBeInTheDocument();
  expect(screen.queryByRole("navigation", { name: "Breadcrumb" })).not.toBeInTheDocument();
});

test.each(["/modules/1/2", "/miners/ct1/modules/1/2", "/systems"])(
  "resolves board location on direct entry at %s and when topology arrives later",
  (root) => {
    useMinerStore.getState().resetDeviceData();
    render(
      <MemoryRouter initialEntries={[`${root}/T1-M2-HB3`]}>
        <Routes>
          <Route path={`${root}/:serial`} element={<BoardPage />} />
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.queryByRole("navigation", { name: "Breadcrumb" })).not.toBeInTheDocument();
    act(() => seedHardware(moduleFixture().hardware));
    expect(screen.getByRole("navigation", { name: "Breadcrumb" })).toHaveTextContent("Tank 1/Module 2");
  },
);

test("a failed refresh shows below the fixed page header and dims the last readings", () => {
  showPage(true);
  const alert = screen.getByRole("alert");
  expect(alert).toHaveTextContent("Could not refresh ASIC readings.");
  // The header is fixed over the top of the page, so the alert must sit in
  // the page content after it rather than ahead of the page.
  expect(screen.getByText("Hashboards").compareDocumentPosition(alert) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.getByTestId("hashboard-stats")).toHaveClass("opacity-50");
  expect(screen.getByTestId("hashboard-readings")).toHaveClass("opacity-50");
});

test("current readings show no alert and are not dimmed", () => {
  showPage();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.getByTestId("hashboard-stats")).not.toHaveClass("opacity-50");
  expect(screen.getByTestId("hashboard-readings")).not.toHaveClass("opacity-50");
});
