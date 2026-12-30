import { renderHook, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { useContainerSettings } from "./containerSettings";

const hosting = vi.hoisted(() => ({
  adapter: { getContainerSettings: vi.fn() },
  isFleetHosted: true,
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: () => hosting }));

test("clears a settings error when the new Fleet adapter reads settings", async () => {
  hosting.adapter.getContainerSettings.mockRejectedValue(new Error("Controller unavailable"));
  const { result, rerender } = renderHook(useContainerSettings);
  await waitFor(() => expect(result.current.error).toContain("Controller unavailable"));

  const settings = { supported: true, controls: [{ name: "dry_cooler", enabled: true }], setpoints: [] };
  hosting.adapter = { getContainerSettings: vi.fn().mockResolvedValue(settings) };
  rerender();

  await waitFor(() => expect(result.current.loaded?.settings).toEqual(settings));
  expect(result.current.error).toBeUndefined();
});
