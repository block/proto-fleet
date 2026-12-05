import { MemoryRouter } from "react-router-dom";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import FleetHealthMetrics from "./FleetHealthMetrics";
import { DeviceStatus } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { parseFilterFromURL } from "@/protoFleet/features/fleetManagement/utils/filterUrlParams";
import { type ActiveSite, DEFAULT_ACTIVE_SITE } from "@/protoFleet/store/types/activeSite";

const decodeLink = (name: string) => {
  const url = new URL(screen.getByRole("link", { name }).getAttribute("href") ?? "", "https://fleet.test");
  return { pathname: url.pathname, deviceStatus: parseFilterFromURL(url.searchParams)?.deviceStatus };
};

const renderScoped = (activeSite: ActiveSite, counts?: Partial<Parameters<typeof FleetHealthMetrics>[0]>) =>
  render(
    <MemoryRouter>
      <FleetHealthMetrics
        fleetSize={100}
        healthyMiners={70}
        needsAttentionMiners={18}
        offlineMiners={8}
        sleepingMiners={4}
        activeSite={activeSite}
        {...counts}
      />
    </MemoryRouter>,
  );

describe("FleetHealthMetrics", () => {
  it("renders fleet size and per-status percentages with counts", () => {
    render(
      <FleetHealthMetrics
        fleetSize={200}
        healthyMiners={170}
        needsAttentionMiners={18}
        offlineMiners={8}
        sleepingMiners={4}
      />,
    );

    expect(screen.getByText("Your fleet")).toBeInTheDocument();
    expect(screen.getByText("200 miners")).toBeInTheDocument();

    expect(screen.getByText("85%")).toBeInTheDocument(); // 170/200
    expect(screen.getByText("9%")).toBeInTheDocument(); // 18/200
    expect(screen.getByText("4%")).toBeInTheDocument(); // 8/200
    expect(screen.getByText("2%")).toBeInTheDocument(); // 4/200

    expect(screen.getByText("170 miners")).toBeInTheDocument();
    expect(screen.getByText("18 miners")).toBeInTheDocument();
  });

  it("renders no card chrome or health bar — only the metric tiles", () => {
    const { container } = render(
      <FleetHealthMetrics
        fleetSize={50}
        healthyMiners={30}
        needsAttentionMiners={10}
        offlineMiners={7}
        sleepingMiners={3}
      />,
    );

    // The simplified list drops the CompositionBar that FleetHealth renders.
    expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
    expect(container.querySelector(".bg-surface-base")).not.toBeInTheDocument();
  });

  it("avoids division by zero when the fleet is empty", () => {
    render(
      <FleetHealthMetrics
        fleetSize={0}
        healthyMiners={0}
        needsAttentionMiners={0}
        offlineMiners={0}
        sleepingMiners={0}
      />,
    );

    expect(screen.getAllByText("0%")).toHaveLength(4);
  });

  it("shows skeletons while loading (any count undefined)", () => {
    render(<FleetHealthMetrics fleetSize={100} healthyMiners={70} needsAttentionMiners={10} />);

    expect(screen.getByText("Your fleet")).toBeInTheDocument();
    expect(screen.getAllByTestId("skeleton-bar")).toHaveLength(5);
    expect(screen.queryByText("70%")).not.toBeInTheDocument();
  });

  it("renders em-dashes for null counts (loaded but no data)", () => {
    render(
      <FleetHealthMetrics
        fleetSize={null}
        healthyMiners={null}
        needsAttentionMiners={null}
        offlineMiners={null}
        sleepingMiners={null}
      />,
    );

    expect(screen.getAllByText("—")).toHaveLength(5);
    expect(screen.queryByTestId("skeleton-bar")).not.toBeInTheDocument();
  });

  describe("status links", () => {
    it.each<[string, ActiveSite, string]>([
      ["all sites", DEFAULT_ACTIVE_SITE, ""],
      ["a single site", { kind: "site", id: "7", slug: "austin" }, "/austin"],
    ])("links the needs attention, offline and sleeping counts in %s scope", (_scope, activeSite, prefix) => {
      renderScoped(activeSite);

      expect(decodeLink("18 miners")).toEqual({
        pathname: `${prefix}/fleet/miners`,
        deviceStatus: [
          DeviceStatus.ERROR,
          DeviceStatus.NEEDS_MINING_POOL,
          DeviceStatus.UPDATING,
          DeviceStatus.REBOOT_REQUIRED,
        ],
      });
      expect(decodeLink("8 miners")).toEqual({
        pathname: `${prefix}/fleet/miners`,
        deviceStatus: [DeviceStatus.OFFLINE],
      });
      expect(decodeLink("4 miners")).toEqual({
        pathname: `${prefix}/fleet/miners`,
        deviceStatus: [DeviceStatus.INACTIVE, DeviceStatus.MAINTENANCE],
      });
    });

    it("does not link the healthy count or a zero count", () => {
      renderScoped(DEFAULT_ACTIVE_SITE, {
        healthyMiners: 92,
        needsAttentionMiners: 0,
        offlineMiners: 8,
        sleepingMiners: 0,
      });

      expect(screen.getByText("92 miners")).toBeInTheDocument();
      expect(screen.getAllByText("0 miners")).toHaveLength(2);
      expect(screen.getAllByRole("link").map((link) => link.textContent)).toEqual(["8 miners"]);
    });

    it("renders plain counts without a site scope", () => {
      render(
        <FleetHealthMetrics
          fleetSize={100}
          healthyMiners={70}
          needsAttentionMiners={18}
          offlineMiners={8}
          sleepingMiners={4}
        />,
      );

      expect(screen.getByText("18 miners")).toBeInTheDocument();
      expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });
  });
});
