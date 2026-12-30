import { MemoryRouter, Route, Routes } from "react-router-dom";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import EmbeddedDeviceWrapper from "@/protoFleet/components/EmbeddedDeviceWrapper/EmbeddedDeviceWrapper";
import { useContainerSettings } from "@/protoOS/features/diagnostic/components/ContainerSystem/containerSettings";
import ContainerSystemControls from "@/protoOS/features/diagnostic/components/ContainerSystem/ContainerSystemControls";

const jsonResponse = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

const renderEmbeddedCooling = () =>
  render(
    <MemoryRouter initialEntries={["/miners/ct-1/systems"]}>
      <Routes>
        <Route
          path="/miners/:id/*"
          element={
            <EmbeddedDeviceWrapper>
              <HostedCooling />
            </EmbeddedDeviceWrapper>
          }
        />
      </Routes>
    </MemoryRouter>,
  );

const HostedCooling = () => {
  const { loaded } = useContainerSettings();
  return loaded ? (
    <ContainerSystemControls
      sections={["cooler", "fanReversal"]}
      settings={loaded.settings}
      settingsRequestedAtMs={loaded.requestedAtMs}
    />
  ) : null;
};

describe("EmbeddedDeviceWrapper fan reversal", () => {
  const container = "/api-proxy/containers.v1.ContainerService/GetContainer";
  const procedure = "/api-proxy/containers.v1.ContainerService/RunDryCoolerFanReversal";
  const readback = "/api-proxy/miners/ct-1/api/v2/power/container/controls";
  const start = vi.fn<(input: unknown) => void>();
  let recheckFanReversal: boolean;
  let capabilities: string[];

  beforeEach(() => {
    start.mockClear();
    recheckFanReversal = false;
    capabilities = [];
    let state = "STOPPED";
    vi.stubGlobal(
      "fetch",
      vi.fn<typeof fetch>(async (input, options) => {
        const url = String(input);
        if (url.endsWith(container) && options?.method === "POST") {
          return jsonResponse({ container: { id: "7", embeddedCapabilities: capabilities }, recheckFanReversal });
        }
        if (url.endsWith("/api/v2/system/info")) {
          return jsonResponse({ info: { id: "ct", version: "v2", product: "CT1" } });
        }
        if (url.endsWith(readback) && (options?.method ?? "GET") === "GET") {
          return jsonResponse({
            supported: true,
            controls: [{ name: "dry_cooler", enabled: true }],
            dryCoolerFanReverseSupported: true,
            dryCoolerFanReverse: { state: `DRY_COOLER_FAN_REVERSE_STATE_${state}`, durationMinutes: 7 },
          });
        }
        if (url.endsWith(procedure) && options?.method === "POST") {
          start(await new Response(options.body).json());
          state = "FINISHED";
          return jsonResponse({ result: "FAN_REVERSAL_RESULT_FINISHED" });
        }
        return jsonResponse({}, 404);
      }),
    );
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("shows the command without reloading when the Fleet Node reports support later", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    recheckFanReversal = true;
    renderEmbeddedCooling();
    await screen.findByRole("region", { name: "Dry cooler controls" });
    expect(screen.queryByRole("button", { name: "Run fan reversal" })).not.toBeInTheDocument();
    recheckFanReversal = false;
    capabilities = ["EMBEDDED_CAPABILITY_FAN_REVERSAL"];
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(await screen.findByRole("button", { name: "Run fan reversal" })).toBeEnabled();
    expect(start).not.toHaveBeenCalled();
  });

  it("sends one Fleet request and shows the controller readback", async () => {
    capabilities = ["EMBEDDED_CAPABILITY_FAN_REVERSAL"];
    renderEmbeddedCooling();

    fireEvent.click(await screen.findByRole("button", { name: "Run fan reversal" }));
    const dialog = await screen.findByRole("dialog", { name: "Fan reversal" });
    expect(dialog).toHaveTextContent("Reverse all dry cooler fans for 7 minutes?");
    fireEvent.click(within(dialog).getByRole("button", { name: "Reverse fans" }));

    expect(await screen.findByText("Finished, on standby")).toBeInTheDocument();
    expect(start).toHaveBeenCalledExactlyOnceWith({ deviceIdentifier: "ct-1", durationMinutes: 7 });
    expect(fetch).not.toHaveBeenCalledWith(expect.stringMatching(/\/fan-reverse$/), expect.anything());
  });

  it("hides the command when Fleet withholds the permission", async () => {
    renderEmbeddedCooling();

    await screen.findByRole("region", { name: "Dry cooler controls" });
    expect(screen.queryByRole("button", { name: "Run fan reversal" })).not.toBeInTheDocument();
    expect(start).not.toHaveBeenCalled();
  });
});
