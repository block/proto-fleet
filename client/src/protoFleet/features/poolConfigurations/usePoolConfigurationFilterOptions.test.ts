import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { usePoolConfigurationFilterOptions } from "./usePoolConfigurationFilterOptions";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";

const mocks = vi.hoisted(() => ({ client: { listConfigurations: vi.fn() }, read: true }));
vi.mock("./api", () => ({
  usePoolConfigurationClient: () => ({ client: mocks.client, accountId: "" }),
  usePoolConfigurationPermissions: () => ({ read: mocks.read }),
}));
beforeEach(() => {
  vi.clearAllMocks();
  mocks.read = true;
});

it("loads all catalog pages and orders choices alphabetically", async () => {
  mocks.client.listConfigurations.mockResolvedValueOnce({
    configurations: [{ configurationId: "z", name: "Zebra" }],
    nextPageToken: "next",
  });
  mocks.client.listConfigurations.mockResolvedValueOnce({
    configurations: [{ configurationId: "a", name: "alpha" }],
    nextPageToken: "",
  });
  const { result } = renderHook(() => usePoolConfigurationFilterOptions(true));
  await waitFor(() =>
    expect(result.current).toEqual([
      { id: "a", label: "alpha" },
      { id: "z", label: "Zebra" },
    ]),
  );
  expect(mocks.client.listConfigurations.mock.calls[1][0]).toMatchObject({ pageToken: "next" });
});
it("does not fetch or expose choices without pool-read access", () => {
  mocks.read = false;
  const { result } = renderHook(() => usePoolConfigurationFilterOptions(true));
  expect(result.current).toBeUndefined();
  expect(mocks.client.listConfigurations).not.toHaveBeenCalled();
});

afterEach(() => vi.useRealTimers());

it("retries a failed catalog load on the next poll", async () => {
  vi.useFakeTimers();
  mocks.client.listConfigurations.mockRejectedValueOnce(new Error("Temporary failure"));
  mocks.client.listConfigurations.mockResolvedValue({
    configurations: [{ configurationId: "a", name: "alpha" }],
    nextPageToken: "",
  });
  const { result } = renderHook(() => usePoolConfigurationFilterOptions(true));
  await act(async () => {});
  expect(result.current).toEqual([]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
  });
  expect(result.current).toEqual([{ id: "a", label: "alpha" }]);
});
