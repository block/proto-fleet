import { MemoryRouter } from "react-router-dom";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import AppLayout from "./AppLayout";
import {
  toCanonicalContainer,
  toCanonicalNetworkInfo,
  toCanonicalSystemInfo,
} from "@/protoOS/api/adapters/mdkV2/normalize";
import DefaultContentLayout from "@/protoOS/components/ContentLayout/DefaultContentLayout";
import FullScreenContentLayout from "@/protoOS/components/ContentLayout/FullScreenContentLayout";
import ListContentLayout from "@/protoOS/components/ContentLayout/ListContentLayout";
import SettingsContentLayout from "@/protoOS/components/ContentLayout/SettingsContentLayout";

import { navigationMenuTypes } from "@/protoOS/components/NavigationMenu";
import { MinerHostingProvider } from "@/protoOS/contexts/MinerHostingContext";
import { FeedMappingProvider } from "@/protoOS/features/feedMapping/FeedMappingProvider";
import { asDeviceId } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

describe("AppLayout", () => {
  beforeEach(() => {
    useMinerStore.getState().resetDeviceData();
    useMinerStore.getState().systemInfo.setSystemInfo({
      identity: {
        deviceId: asDeviceId("device:test"),
        deviceType: "rig",
        adapterId: "mdk-v1",
        productName: "Proto Rig",
        macAddresses: [],
      },
      moduleModel: "r2",
      operatingSystem: { version: "1.8.0" },
    });
    useMinerStore
      .getState()
      .networkInfo.setNetworkInfo(
        new Map([
          ["primary", { id: "primary", ipAddress: "192.168.2.14", macAddress: "02:00:00:07:3A:11", isPrimary: true }],
        ]),
      );
  });

  const renderDirect = () =>
    render(
      <MemoryRouter>
        <MinerHostingProvider mode="direct">
          <AppLayout title="Home" type={navigationMenuTypes.app} customHeaderButtons={<div />}>
            <div>Content</div>
          </AppLayout>
        </MinerHostingProvider>
      </MemoryRouter>,
    );

  it("shows the miner label, product name, and MAC address for a directly connected miner", () => {
    renderDirect();

    const nameItem = within(screen.getByTestId("miner-name-info-item"));
    expect(nameItem.getByText("Miner")).toBeInTheDocument();
    expect(nameItem.getByText("Proto Rig")).toBeInTheDocument();
    expect(within(screen.getByTestId("mac-address-info-item")).getByText("02:00:00:07:3A:11")).toBeInTheDocument();
  });

  it("names a directly connected container and omits its MAC address row", () => {
    const wire = { info: { id: "ct1", product: "CT1", ipAddresses: ["10.0.0.5"] } };
    useMinerStore.getState().systemInfo.setSystemInfo(toCanonicalSystemInfo(wire));
    useMinerStore.getState().networkInfo.setNetworkInfo(toCanonicalNetworkInfo(wire).interfaces);

    renderDirect();

    const nameItem = within(screen.getByTestId("miner-name-info-item"));
    expect(nameItem.getByText("Container")).toBeInTheDocument();
    expect(nameItem.getByText("Proto Container")).toBeInTheDocument();
    expect(nameItem.queryByText("CT1")).not.toBeInTheDocument();
    expect(nameItem.queryByText("Miner")).not.toBeInTheDocument();
    expect(within(screen.getByTestId("ip-address-info-item")).getByText("10.0.0.5")).toBeInTheDocument();
    expect(screen.queryByTestId("mac-address-info-item")).not.toBeInTheDocument();
  });

  it("does not show the container MAC row again while network info refetches", () => {
    const wire = { info: { id: "ct1", product: "CT1", ipAddresses: ["10.0.0.5"] } };
    useMinerStore.getState().systemInfo.setSystemInfo(toCanonicalSystemInfo(wire));
    useMinerStore.getState().networkInfo.setNetworkInfo(toCanonicalNetworkInfo(wire).interfaces);

    renderDirect();
    act(() => useMinerStore.getState().networkInfo.setPending(true));

    expect(useMinerStore.getState().networkInfo.resource.status).toBe("loading");
    expect(screen.queryByTestId("mac-address-info-item")).not.toBeInTheDocument();
  });

  it("shows the MAC row as loading until the first network info response", () => {
    useMinerStore.getState().networkInfo.reset();
    useMinerStore.getState().networkInfo.setPending(true);

    renderDirect();

    expect(screen.getByTestId("mac-address-info-item")).toBeInTheDocument();
  });

  it("keeps the device label neutral in fleet-hosted mode until the device type is known", () => {
    useMinerStore.getState().resetDeviceData();
    render(
      <MemoryRouter>
        <MinerHostingProvider mode="fleet" metadata={{ minerName: "CT1 West" }}>
          <AppLayout title="Home" type={navigationMenuTypes.app} customHeaderButtons={<div />}>
            <div>Content</div>
          </AppLayout>
        </MinerHostingProvider>
      </MemoryRouter>,
    );

    const nameItem = within(screen.getByTestId("miner-name-info-item"));
    expect(nameItem.getByText("Device")).toBeInTheDocument();
    expect(nameItem.getByText("CT1 West")).toBeInTheDocument();
    expect(nameItem.queryByText("Miner")).not.toBeInTheDocument();

    act(() =>
      useMinerStore.getState().systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } })),
    );

    expect(nameItem.getByText("Container")).toBeInTheDocument();
    expect(nameItem.getByText("CT1 West")).toBeInTheDocument();
  });

  it("uses host metadata for the navigation info panel in fleet-hosted mode", () => {
    render(
      <MemoryRouter>
        <MinerHostingProvider
          mode="fleet"
          metadata={{
            minerName: "Antminer S21",
            ipAddress: "10.0.0.42",
            firmwareVersion: "2026.1",
            macAddress: "AA:BB:CC:DD:EE:FF",
            site: "Rockdale",
            building: "Building A",
            rack: "Rack 12",
          }}
        >
          <AppLayout title="Home" type={navigationMenuTypes.app} customHeaderButtons={<div />}>
            <div>Content</div>
          </AppLayout>
        </MinerHostingProvider>
      </MemoryRouter>,
    );

    expect(within(screen.getByTestId("miner-name-info-item")).getByText("Antminer S21")).toBeInTheDocument();
    expect(within(screen.getByTestId("miner-name-info-item")).getByText("Miner")).toBeInTheDocument();
    expect(within(screen.getByTestId("ip-address-info-item")).getByText("10.0.0.42")).toBeInTheDocument();
    expect(within(screen.getByTestId("version-info-item")).getByText("2026.1")).toBeInTheDocument();
    expect(within(screen.getByTestId("mac-address-info-item")).getByText("AA:BB:CC:DD:EE:FF")).toBeInTheDocument();

    const locationItem = within(screen.getByTestId("location-info-item"));
    expect(locationItem.getByText("Rockdale")).toBeInTheDocument();
    expect(locationItem.getByText("Building A")).toBeInTheDocument();
    expect(locationItem.getByText("Rack 12")).toBeInTheDocument();

    expect(within(screen.getByTestId("miner-name-info-item")).queryByText("Proto Rig")).not.toBeInTheDocument();
  });

  it("omits placement levels the miner is not assigned to", () => {
    render(
      <MemoryRouter>
        <MinerHostingProvider mode="fleet" metadata={{ minerName: "Antminer S21", site: "Rockdale" }}>
          <AppLayout title="Home" type={navigationMenuTypes.app} customHeaderButtons={<div />}>
            <div>Content</div>
          </AppLayout>
        </MinerHostingProvider>
      </MemoryRouter>,
    );

    expect(within(screen.getByTestId("location-info-item")).getByText("Rockdale")).toBeInTheDocument();
  });

  it("hides the location row when fleet-hosted with no placement", () => {
    render(
      <MemoryRouter>
        <MinerHostingProvider mode="fleet" metadata={{ minerName: "Antminer S21" }}>
          <AppLayout title="Home" type={navigationMenuTypes.app} customHeaderButtons={<div />}>
            <div>Content</div>
          </AppLayout>
        </MinerHostingProvider>
      </MemoryRouter>,
    );

    expect(screen.queryByTestId("location-info-item")).not.toBeInTheDocument();
  });

  it("hides the location row when not fleet-hosted", () => {
    render(
      <MemoryRouter>
        <MinerHostingProvider mode="direct" metadata={{ site: "Rockdale", building: "Building A", rack: "Rack 12" }}>
          <AppLayout title="Home" type={navigationMenuTypes.app} customHeaderButtons={<div />}>
            <div>Content</div>
          </AppLayout>
        </MinerHostingProvider>
      </MemoryRouter>,
    );

    expect(screen.queryByTestId("location-info-item")).not.toBeInTheDocument();
  });

  it.each([
    ["default", DefaultContentLayout],
    ["list", ListContentLayout],
    ["full screen", FullScreenContentLayout],
    ["settings", SettingsContentLayout],
  ] as const)("places one combined callout above the %s page header", async (_, ContentLayout) => {
    const snapshot = toCanonicalContainer(
      {
        containerMap: {
          tanks: [{ id: 0, modules: [{ id: 0, slots: [{ hashboard: { macAddress: "aa:bb:cc:00:00:01" } }] }] }],
        },
      },
      {},
      {},
      "ct1",
      NaN,
    );
    seedHardware(snapshot.hardware);
    const mapping = {
      assess: vi.fn().mockResolvedValue({
        mode: "manual",
        hardMappingAvailable: true,
        configurationReasons: [],
        changes: [],
        boards: [],
      }),
      active: vi.fn().mockResolvedValue(null),
      get: vi.fn(),
      plan: vi.fn(),
      start: vi.fn(),
      cancel: vi.fn(),
      verify: vi.fn(),
    };
    render(
      <MemoryRouter>
        <FeedMappingProvider mapping={mapping} deviceId="ct1">
          <AppLayout
            title="Review"
            type={navigationMenuTypes.app}
            customHeaderButtons={<div />}
            ContentLayout={ContentLayout}
          >
            <h1>Page heading</h1>
          </AppLayout>
        </FeedMappingProvider>
      </MemoryRouter>,
    );
    const refresh = await screen.findByRole("button", { name: "Refresh mapping" });
    const callout = screen.getByTestId("callout");
    expect(
      callout.compareDocumentPosition(screen.getByRole("heading", { name: "Page heading" })) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    fireEvent.click(refresh);
    const dialog = await screen.findByRole("dialog", { name: "Hashboard mapping" });
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    fireEvent.click(screen.getByRole("button", { name: "View hashboards" }));
    expect(await screen.findByRole("dialog", { name: "Unlocated hashboards" })).toBeInTheDocument();
    expect(mapping.start).not.toHaveBeenCalled();
  });
});
