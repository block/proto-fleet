import { useLocation } from "react-router-dom";
import { render, within } from "@testing-library/react";
import { beforeEach, describe, expect, type Mock, test, vi } from "vitest";

import { navigationMenuTypes } from "./constants";
import Navigation from "./Navigation";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useDeviceType, useReportedDeviceType } from "@/protoOS/store";
import { buildVersionInfo } from "@/shared/utils/version";

vi.mock("react-router-dom", async () => {
  const actual = await vi.importActual("react-router-dom");
  return {
    ...actual,
    Link: vi.fn(({ children, to }) => <a href={to}>{children}</a>),
    useLocation: vi.fn(),
    useNavigate: () => ({
      Navigation: vi.fn(),
    }),
  };
});

vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: vi.fn() }));

vi.mock("@/protoOS/store", () => ({
  useDeviceType: vi.fn(),
  useReportedDeviceType: vi.fn(),
}));

// Navigation reads the reported type; its navigation items read the type with the "rig" fallback.
const setDeviceType = (deviceType: "rig" | "container" | undefined) => {
  (useReportedDeviceType as Mock).mockReturnValue(deviceType);
  (useDeviceType as Mock).mockReturnValue(deviceType ?? "rig");
};

describe("Navigation", () => {
  const macValue = "00:11:22:33:44:55";
  const versionValue = "1.2.3";

  beforeEach(() => {
    vi.clearAllMocks();
    setDeviceType("rig");
    (useLocation as Mock).mockReturnValue({ pathname: "/example/path" });
    (useMinerHosting as Mock).mockReturnValue({ minerRoot: "", isFleetHosted: false });
  });

  test("renders mac info", () => {
    const { getByTestId } = render(
      <Navigation macInfo={{ loading: false, value: macValue }} type={navigationMenuTypes.app} />,
    );
    const { getByText } = within(getByTestId("mac-address-info-item"));

    // Assert that the controller MAC is rendered correctly
    expect(getByText(macValue)).toBeInTheDocument();
  });

  test("omits the mac row when no address is reported", () => {
    const { queryByTestId } = render(
      <Navigation macInfo={{ loading: false, value: undefined }} type={navigationMenuTypes.app} />,
    );

    expect(queryByTestId("mac-address-info-item")).not.toBeInTheDocument();
  });

  test("keeps the mac row while the address loads", () => {
    const { getByTestId } = render(<Navigation macInfo={{ loading: true }} type={navigationMenuTypes.app} />);

    expect(getByTestId("mac-address-info-item")).toBeInTheDocument();
  });

  test("keeps only the name, IP address and firmware available to copy during a device refresh", () => {
    setDeviceType("container");
    const { getByRole, getByTestId } = render(
      <Navigation
        type={navigationMenuTypes.app}
        minerNameInfo={{ loading: true, value: "Unit 7" }}
        ipAddressInfo={{ loading: true, value: "10.0.0.42" }}
        versionInfo={{ loading: true, value: versionValue }}
        macInfo={{ loading: true, value: macValue }}
        locationInfo={{ loading: true, values: ["Rack 14"] }}
      />,
    );
    expect(getByRole("button", { name: "Copy Container Unit 7" })).toBeInTheDocument();
    expect(getByRole("button", { name: "Copy IP Address 10.0.0.42" })).toBeInTheDocument();
    expect(getByRole("button", { name: "Copy Firmware Version 1.2.3" })).toBeInTheDocument();
    expect(within(getByTestId("mac-address-info-item")).queryByRole("button")).not.toBeInTheDocument();
    expect(within(getByTestId("location-info-item")).queryByRole("button")).not.toBeInTheDocument();
  });

  test.each<["rig" | "container" | undefined, string]>([
    ["rig", "Miner"],
    ["container", "Container"],
    [undefined, "Device"],
  ])("labels the device name for device type %s", (deviceType, label) => {
    setDeviceType(deviceType);
    const { getByTestId } = render(<Navigation minerNameInfo={{ value: "Unit 7" }} type={navigationMenuTypes.app} />);

    expect(within(getByTestId("miner-name-info-item")).getByText(label)).toBeInTheDocument();
  });

  test("renders version info", () => {
    const { getByTestId } = render(
      <Navigation versionInfo={{ loading: false, value: versionValue }} type={navigationMenuTypes.app} />,
    );
    const { getByText } = within(getByTestId("version-info-item"));

    expect(getByText(versionValue)).toBeInTheDocument();
  });

  test("renders the web client's build version separately from the firmware version", () => {
    const { getByTestId } = render(
      <Navigation versionInfo={{ loading: false, value: versionValue }} type={navigationMenuTypes.app} />,
    );
    const { getByText } = within(getByTestId("protoos-version-info-item"));

    expect(getByText("ProtoOS Version")).toBeInTheDocument();
    expect(getByText(buildVersionInfo.version)).toBeInTheDocument();
  });

  test("uses the container index route for the app logo in container mode", () => {
    setDeviceType("container");

    const { container } = render(<Navigation type={navigationMenuTypes.app} />);

    expect(container.querySelector('a[href="/"]')).toBeInTheDocument();
  });

  test.each(["", "hashrate", "efficiency", "power-usage", "temperature"])(
    "highlights Home on container route /%s",
    (route) => {
      setDeviceType("container");
      (useLocation as Mock).mockReturnValue({ pathname: `/${route}` });
      const { getByRole } = render(<Navigation type={navigationMenuTypes.app} />);
      expect(getByRole("button", { name: "Home" })).toHaveAttribute("aria-current", "page");
      expect(getByRole("button", { name: "Home" })).toHaveClass("bg-core-primary-5");
      expect(getByRole("button", { name: "Settings" })).not.toHaveAttribute("aria-current");
    },
  );

  test.each(["/miners/ct1", "/miners/ct1/", "/miners/ct1/power-usage"])(
    "highlights Home for Fleet-hosted route %s",
    (pathname) => {
      setDeviceType("container");
      (useLocation as Mock).mockReturnValue({ pathname });
      (useMinerHosting as Mock).mockReturnValue({ minerRoot: "/miners/ct1", isFleetHosted: true });
      const { getByRole } = render(<Navigation type={navigationMenuTypes.app} />);
      expect(getByRole("button", { name: "Home" })).toHaveAttribute("aria-current", "page");
    },
  );

  test("selects the current destination instead of Home outside the Home routes", () => {
    setDeviceType("container");
    (useLocation as Mock).mockReturnValue({ pathname: "/modules" });
    const { getByRole } = render(<Navigation type={navigationMenuTypes.app} />);
    expect(getByRole("button", { name: "Home" })).not.toHaveAttribute("aria-current");
    expect(getByRole("button", { name: "Modules" })).toHaveAttribute("aria-current", "page");
  });
});
