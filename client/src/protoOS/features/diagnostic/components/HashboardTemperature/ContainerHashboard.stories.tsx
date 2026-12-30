// Container-module hashboard stories.
//
// These render the REAL production components for a container module
// (26x12 serpentine ASIC grid) so the module-specific layout can be reviewed
// alongside the rig path. The seeded `moduleModel: "ct1"` selects the container
// module layout descriptor, as in production:
//   - HashboardStatusCard / AsicTablePreview → 3-slot indicator, 16px rows
//   - AsicTable / AsicButton                 → cells that fill the row
//   - AsicPopover                            → serpentine ASIC label (on click)
//
// The seed decorator resets the store on unmount so sibling rig stories start
// clean and fall back to the rig layout.
import { type ReactNode, useEffect } from "react";
import { MemoryRouter } from "react-router-dom";
import type { Meta, StoryObj } from "@storybook/react-vite";

import ComponentSection from "../ComponentSection";
import HashboardStatusCard from "../HashboardStatusCard/HashboardStatusCard";
import HashboardTemperature from "./HashboardTemperature";
import { toCanonicalContainer } from "@/protoOS/api/adapters/mdkV2/normalize";
import { CONTAINER_HASHBOARD_COLUMNS, CONTAINER_HASHBOARD_ROWS, getHashboardId } from "@/protoOS/store";
import { asAsicId, asDeviceId } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware, seedHashboard, seedHashboardTemperatures } from "@/protoOS/tests/seedMinerStore";

const N = CONTAINER_HASHBOARD_COLUMNS; // 26
const ROWS = CONTAINER_HASHBOARD_ROWS; // 12

const BOARDS = [
  { macAddress: "02:00:00:00:00:01", serial: "CT1HB00000000001", slot: 1, profile: "cool" as const },
  { macAddress: undefined, serial: "CT1HB00000000002", slot: 2, profile: "cool" as const },
  { macAddress: "02:00:00:00:00:03", serial: "CT1HB00000000003", slot: 3, profile: "warm" as const },
];

// Deterministic pseudo-temperature so the heatmap is stable across renders.
// "cool" boards sit in the blue band; the "warm" board has a soft central
// cluster that ramps through orange into a few red cells — a realistic spread,
// not a stress test.
function temp(profile: "cool" | "warm", row: number, col: number): number {
  if (profile === "cool") {
    return 28 + ((row * 5 + col * 2) % 8); // ~28–36°C
  }
  const rowHeat = 1 - Math.abs(row - ROWS / 2) / (ROWS / 2);
  const colHeat = 1 - Math.abs(col - N / 2) / (N / 2);
  const peak = Math.max(0, rowHeat) * Math.max(0, colHeat); // 0 (edge) → 1 (center)
  return Math.round(40 + peak * 48); // ~40°C edges → ~88°C center
}

function clusterTemp(row: number, col: number): number {
  const number = row % 2 === 0 ? col + 1 : 52 - col;
  const warning =
    (row === 2 && number >= 10 && number <= 14) ||
    (row === 3 && number >= 38 && number <= 44) ||
    (row === 4 && number >= 9 && number <= 15) ||
    (row === 5 && number >= 39 && number <= 43);
  const critical = (row === 3 && number >= 40 && number <= 42) || (row === 4 && number >= 11 && number <= 13);
  return critical ? 85 : warning ? 70 : 40;
}

const SeedStore = ({ children, hotCluster = false }: { children: ReactNode; hotCluster?: boolean }) => {
  useEffect(() => {
    const store = useMinerStore.getState();

    // Module identity. `moduleModel` selects the layout descriptor, so seeding it
    // is what puts these stories on the container path.
    store.systemInfo.setSystemInfo({
      identity: {
        deviceId: asDeviceId("device:CU1-CB-0001"),
        deviceType: "container",
        adapterId: "mdk-v2",
        manufacturer: "Proto",
        model: "CU1",
        productName: "Proto CU1",
        serialNumber: "CU1-CB-0001",
        macAddresses: [],
      },
      moduleModel: "ct1",
    });

    const slots = BOARDS.map(({ macAddress, serial, slot }) => ({
      occupied: true,
      hashboard: { macAddress, serial, location: { hashboardPosition: slot } },
    }));
    const tanks = [{ id: 1, modules: [{ id: 1, slots }] }];
    seedHardware(toCanonicalContainer({ containerMap: { tanks } }, {}, {}, "ct1", Date.now()).hardware);
    BOARDS.forEach(({ macAddress, serial, slot, profile }) => {
      const identifier = macAddress ?? serial;
      const asicIds: string[] = [];
      const asics: { id: string; hashboardSerial: string; row: number; column: number; index: number }[] = [];
      const telemetry = new Map<string, { temperature: { latest: { value: number; units: "°C" } } }>();

      let index = 0;
      for (let row = 0; row < ROWS; row++) {
        for (let col = 0; col < N; col++) {
          const id = `${identifier}-asic-${index}`;
          asicIds.push(id);
          asics.push({ id, hashboardSerial: identifier, row, column: col, index });
          telemetry.set(id, {
            temperature: {
              latest: { value: hotCluster ? clusterTemp(row, col) : temp(profile, row, col), units: "°C" },
            },
          });
          index++;
        }
      }

      seedHashboard({ serial: identifier, slot, bay: 0, asicIds });
      store.hardware.batchAddAsics(asics);

      useMinerStore.setState((state) => {
        telemetry.forEach((t, id) => {
          const asicId = asAsicId(id);
          state.telemetry.asics.set(asicId, {
            asicId,
            ...state.telemetry.asics.get(asicId),
            ...t,
            hashrate: { latest: { value: 283.3, units: "GH/s" } },
            voltage: { latest: { value: 0.85, units: "V" } },
            frequency: { latest: { value: 525, units: "MHz" } },
          });
        });
      });

      useMinerStore.setState((state) => {
        const hashboardId = getHashboardId(identifier);
        state.telemetry.hashboards.set(hashboardId, {
          hashboardId,
          power: { latest: { value: 1370.2, units: "W" } },
          hashrate: { latest: { value: 88.4, units: "TH/s" } },
        });
      });
      seedHashboardTemperatures(
        identifier,
        { value: profile === "warm" ? 59.5 : 41.2, units: "°C" },
        { value: profile === "warm" ? 62.1 : 43.8, units: "°C" },
        { value: profile === "warm" ? 55.2 : 30.1, units: "°C" },
        { value: hotCluster ? 85 : profile === "warm" ? 88.0 : 35.7, units: "°C" },
      );
    });

    // Clear the seeded module data so sibling stories start clean.
    return () => {
      useMinerStore.getState().resetDeviceData();
    };
  }, [hotCluster]);

  return <>{children}</>;
};

const meta: Meta = {
  title: "Proto OS/Diagnostic/Container Hashboard",
  decorators: [
    (Story, context) => (
      <MemoryRouter>
        <SeedStore hotCluster={context.parameters.hotCluster === true}>
          <Story />
        </SeedStore>
      </MemoryRouter>
    ),
  ],
  parameters: { withRouter: false, layout: "fullscreen" },
};

export default meta;
type Story = StoryObj<typeof meta>;

// Board-card heatmaps framed in the real Diagnostics "Hashboards" section
// (ComponentSection + HashboardStatusCard + AsicTablePreview): cards with a
// 3-slot indicator and 16px ASIC rows.
export const BoardCards: Story = {
  render: () => (
    <div className="min-h-screen bg-surface-base p-8">
      <div className="mx-auto max-w-[1100px]">
        {/* Mirror of DiagnosticView's page header + HashboardsSection */}
        <div className="flex flex-col items-start gap-3 pb-6 tablet:flex-row tablet:items-center">
          <div className="grow text-heading-300">Systems</div>
        </div>
        <ComponentSection title="Hashboards">
          <div className="grid grid-cols-1 gap-2 laptop:grid-cols-3">
            {BOARDS.map(({ macAddress, serial }) => (
              <HashboardStatusCard key={serial} identifier={macAddress ?? serial} />
            ))}
          </div>
        </ComponentSection>
      </div>
    </div>
  ),
};

// Expanded grid framed in the real module-detail chrome: the full-screen
// HashboardTemperature screen (header, hashboard selector, Stats, metric
// SegmentedControl, top and bottom rails) wrapping the AsicTable grid.
// Click any cell to see the serpentine ASIC label in the popover.
export const ExpandedGrid: Story = {
  render: () => <HashboardTemperature serial={BOARDS[2].macAddress ?? BOARDS[2].serial} />,
};

export const HotCluster: Story = {
  parameters: { hotCluster: true },
  render: () => <HashboardTemperature serial={BOARDS[2].macAddress ?? BOARDS[2].serial} />,
};
