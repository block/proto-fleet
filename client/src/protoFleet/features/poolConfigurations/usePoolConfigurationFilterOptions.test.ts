import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { usePoolConfigurationFilterOptions } from "./usePoolConfigurationFilterOptions";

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
