import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { ConfigurationSelector } from "./ConfigurationSelector";

const api = vi.hoisted(() => ({ listConfigurations: vi.fn(), getAssignments: vi.fn(), removal: vi.fn() }));
vi.mock("./api", () => ({
  usePoolConfigurationClient: () => ({ client: api, accountId: "", readOnly: false }),
  usePoolConfigurationPermissions: () => ({ read: true, manage: true, change: true }),
}));
vi.mock("@/protoFleet/features/auth/components/AuthenticateFleetModal", () => ({
  default: ({ onAuthenticated }: { onAuthenticated: (username: string, password: string) => void }) => (
    <button onClick={() => onAuthenticated("operator", "password")}>Authenticate</button>
  ),
}));
vi.mock("./RemoveConfigurationDialog", () => ({
  RemoveConfigurationDialog: (props: unknown) => {
    api.removal(props);
    return <div>Review assignment removal</div>;
  },
}));
beforeEach(() => {
  vi.clearAllMocks();
  api.listConfigurations.mockResolvedValue({ configurations: [], nextPageToken: "" });
  api.getAssignments.mockResolvedValue({
    assignments: [{ configurationId: "original", deviceId: 1n, deviceIdentifier: "ct1" }],
    selectedCount: 1n,
  });
});
it("offers reviewed removal instead of a new whole-container assignment after activation", async () => {
  render(<ConfigurationSelector deviceIdentifiers={["ct1"]} removalOnly onDismiss={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "Authenticate" }));
  await screen.findByText("Review assignment removal");
  expect(api.removal).toHaveBeenCalledWith(
    expect.objectContaining({
      assignments: [expect.objectContaining({ configurationId: "original" })],
      password: "password",
      assignmentOnly: true,
    }),
  );
  expect(api.listConfigurations).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "Assign" })).not.toBeInTheDocument();
});
it("does not offer removal or assignment when the container assignment is already retired", async () => {
  api.getAssignments.mockResolvedValue({ assignments: [{ configurationId: "", deviceId: 1n }], selectedCount: 1n });
  render(<ConfigurationSelector deviceIdentifiers={["ct1"]} removalOnly onDismiss={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "Authenticate" }));
  await screen.findByText(
    "No whole-container pool assignment remains. Manage pool configurations from the hashboards.",
  );
  expect(api.removal).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "Assign" })).not.toBeInTheDocument();
});

it("shows Stratum V2 translation bridge notice only when selecting an SV2 pool for SV1 firmware", async () => {
  const sv2Config = {
    configurationId: "cfg-sv2",
    name: "SV2 Pool",
    version: 1n,
    pools: [
      {
        slotId: "s1",
        url: "stratum2+tcp://v2.pool.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72",
        username: "alice",
        workerTemplate: "{miner_name}",
        hasPassword: false,
      },
    ],
  };
  const sv1Config = {
    configurationId: "cfg-sv1",
    name: "SV1 Pool",
    version: 1n,
    pools: [{ slotId: "s2", url: "stratum+tcp://pool.example.com:3333", username: "alice", workerTemplate: "" }],
  };
  api.listConfigurations.mockResolvedValue({ configurations: [sv2Config, sv1Config], nextPageToken: "" });
  api.getAssignments.mockResolvedValue({
    assignments: [
      { configurationId: "cfg-sv2", deviceId: 1n, deviceIdentifier: "miner-1", sv2BridgeEligible: true },
      { configurationId: "cfg-sv2", deviceId: 2n, deviceIdentifier: "miner-2", sv2BridgeEligible: false },
    ],
    selectedCount: 2n,
  });

  render(<ConfigurationSelector deviceIdentifiers={["miner-1", "miner-2"]} onDismiss={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "Authenticate" }));

  const callout = await screen.findByTestId("sv2-bridge-callout");
  expect(callout).toHaveTextContent("1 miner without native Stratum V2 firmware");

  // Switching to an SV1 configuration hides the bridge notice.
  fireEvent.click(screen.getByText("SV1 Pool"));
  expect(screen.queryByTestId("sv2-bridge-callout")).not.toBeInTheDocument();
});
