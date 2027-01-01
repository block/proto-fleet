import { MemoryRouter, useLocation } from "react-router-dom";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import ContainerActionsMenu from "./ContainerActionsMenu";
import {
  ContainerSchema,
  type MiningGroupObservation,
  MiningGroupObservationSchema,
} from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { STATUSES } from "@/shared/features/toaster";

vi.mock("@/protoFleet/features/fleetManagement/components/MinerActionsMenu/FirmwareUpdateModal", () => ({
  default: ({ onConfirm }: { onConfirm: (id: string, component?: string) => void }) => (
    <>
      <button onClick={() => onConfirm("ct1-firmware")}>Confirm hashboard update</button>
      <button onClick={() => onConfirm("ct1-psu-firmware", "psu")}>Confirm PSU update</button>
    </>
  ),
}));

const state = vi.hoisted(() => ({
  permissions: [] as string[],
  deleteMiners: vi.fn(),
  pushToast: vi.fn(),
  getState: vi.fn(),
  getAssignments: vi.fn(),
  deactivate: vi.fn(),
  request: vi.fn(),
  setPowerTarget: vi.fn(),
  resumeMining: vi.fn(),
  statusRequest: vi.fn(),
  commandResult: vi.fn(),
  firmwareUpdate: vi.fn(),
}));
vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  usePermissions: () => state.permissions,
}));
vi.mock("@/protoFleet/api/clients", () => ({
  minerCommandClient: { firmwareUpdate: state.firmwareUpdate },
  fleetManagementClient: { deleteMiners: state.deleteMiners },
  miningGroupsClient: { getState: state.getState, deactivate: state.deactivate },
  containersClient: {
    getMiningStatus: state.statusRequest,
    getPowerTarget: state.request,
    setMining: state.request,
    resumeMining: state.resumeMining,
    setPowerTarget: state.setPowerTarget,
    getEquipmentCommandResult: state.commandResult,
  },
}));

const poolClient = { getAssignments: state.getAssignments };
vi.mock("@/protoFleet/features/poolConfigurations/api", () => ({
  usePoolConfigurationClient: () => ({ client: poolClient, accountId: "", readOnly: false }),
}));

vi.mock("@/protoFleet/features/poolConfigurations/ConfigurationSelector", () => ({
  ConfigurationSelector: ({
    deviceIdentifiers,
    selectionDescription,
    removalOnly,
    onDismiss,
  }: {
    deviceIdentifiers: string[];
    selectionDescription?: string;
    removalOnly?: boolean;
    onDismiss: () => void;
  }) => (
    <div role="dialog" aria-label="Pool configuration">
      <p>{deviceIdentifiers.join(",")}</p>
      <p>{selectionDescription}</p>
      {removalOnly ? <p>Remove assignment only</p> : null}
      <button onClick={onDismiss}>Cancel pool edit</button>
    </div>
  ),
}));

vi.mock("@/protoFleet/features/poolConfigurations/WorkerNameDialog", () => ({
  WorkerNameDialog: ({
    deviceSelector,
  }: {
    deviceSelector: { selectionType: { value: { deviceIdentifiers: string[] } } };
  }) => (
    <div role="dialog" aria-label="Update worker names">
      {deviceSelector.selectionType.value.deviceIdentifiers.join(",")}
    </div>
  ),
}));

vi.mock("./FrigateUpdateDialog", () => ({
  default: ({
    container: target,
    onClose,
    onStarted,
  }: {
    container: { deviceIdentifier: string };
    onClose: () => void;
    onStarted?: (job: unknown) => void;
  }) => (
    <div role="dialog" aria-label="Update controller software">
      <p>{target.deviceIdentifier}</p>
      <button onClick={() => onStarted?.({ jobId: "job-1" })}>Report started</button>
      <button onClick={onClose}>Close update</button>
    </div>
  ),
}));

vi.mock("@/shared/features/toaster", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/shared/features/toaster")>()),
  pushToast: state.pushToast,
}));

// JSDOM has no layout; keep the real menu and portal, bypassing only positioning.
vi.mock("@/shared/components/Popover/usePopoverPosition", () => ({
  default: () => ({ popoverRef: { current: null }, popoverStyle: {}, popoverAnimation: "" }),
}));

const observedAt = timestampFromDate(new Date());
let observation: MiningGroupObservation | undefined;
const observe = (value: Partial<MiningGroupObservation> & Record<string, unknown>) => {
  observation = create(MiningGroupObservationSchema, {
    supported: value.supported,
    enabled: value.enabled,
    observedAt: value.observedAt,
    status: value.status,
    canResumeDeactivation: value.canResumeDeactivation,
  });
  state.getState.mockResolvedValue(value);
};
const container = create(ContainerSchema, {
  deviceIdentifier: "ct1/board",
  name: "Container 1",
  embeddedWebViewAvailable: true,
});
const request = state.request;
const statusRequest = state.statusRequest;
const json = (data: Record<string, unknown>) => ({ batchIdentifier: "batch", ...data });
const openAction = async (name: string) => {
  fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
  const button = await screen.findByRole("button", { name });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
};
const LocationProbe = () => <output data-testid="location">{useLocation().pathname}</output>;
const renderMenu = (overrides = {}, onUnpaired = vi.fn()) =>
  render(
    <MemoryRouter>
      <ContainerActionsMenu
        container={{ ...container, miningGroups: observation, ...overrides }}
        onUnpaired={onUnpaired}
      />
      <LocationProbe />
    </MemoryRouter>,
  );

beforeEach(() => {
  state.pushToast.mockClear();
  state.getAssignments.mockReset().mockResolvedValue({ assignments: [], selectedCount: 1n });
  state.getState.mockReset().mockResolvedValue({ enabled: false });
  observation = create(MiningGroupObservationSchema, { enabled: false });
  state.deactivate.mockReset().mockResolvedValue({ operationId: "saved-deactivation" });
  state.permissions = [
    "miner:read",
    "miner:delete",
    "miner:stop_mining",
    "miner:start_mining",
    "miner:set_power_target",
    "miner:set_cooling_mode",
    "miner:blink_led",
    "miner:firmware_update",
    "miner:reboot",
    "miner:update_pools",
    "pool:read",
    "miner:update_worker_names",
  ];
  request.mockReset().mockResolvedValue(json({}));
  state.setPowerTarget.mockReset().mockImplementation((...args) => request(...args));
  state.deleteMiners.mockReset().mockResolvedValue({ deletedCount: 1 });
  statusRequest.mockReset().mockImplementation(async () => json({ mining: true }));
  state.commandResult
    .mockReset()
    .mockResolvedValue({ result: { status: "finished", successCount: 1, failureCount: 0, deviceResults: [] } });
  vi.stubGlobal(
    "fetch",
    vi.fn(() => {
      throw new Error("container menu must use Fleet commands");
    }),
  );
});
afterEach(() => vi.unstubAllGlobals());

describe("container command dispatch", () => {
  it("offers site assignment with a scoped capability and no org-wide grant", () => {
    state.permissions = [];
    renderMenu({ canAssignSite: true });
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.getByRole("button", { name: "Change site" })).toBeEnabled();
    expect(statusRequest).not.toHaveBeenCalled();
  });

  it("hides site assignment when the current site denies an org-wide manager", () => {
    state.permissions = ["miner:read", "site:manage"];
    renderMenu({ canAssignSite: false });
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Change site" })).not.toBeInTheDocument();
  });

  it("offers Rename with a site-scoped capability and no org-wide grant", async () => {
    state.permissions = [];
    renderMenu({ canRename: true });
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    fireEvent.click(await screen.findByRole("button", { name: "Rename" }));
    expect(await screen.findByText("Rename container")).toBeInTheDocument();
    expect(screen.getByRole("textbox")).toHaveValue("Container 1");
    expect(statusRequest).not.toHaveBeenCalled();
  });

  it("hides Rename when the current site denies an org-wide rename grant", () => {
    state.permissions = ["miner:read", "miner:rename"];
    renderMenu({ canRename: false });
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
  });

  it("hides Rename by default when canRename is false", () => {
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
  });

  it("hides Update controller software without the software update permission", () => {
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Update controller software" })).not.toBeInTheDocument();
  });

  it("offers Update controller software with only the software update permission", () => {
    state.permissions = ["controller:software_update"];
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.getByRole("button", { name: "Update controller software" })).toBeEnabled();
    expect(statusRequest).not.toHaveBeenCalled();
  });

  it("opens the update dialog for the container and reports a started update", () => {
    state.permissions = [...state.permissions, "controller:software_update"];
    const onFrigateUpdateStarted = vi.fn();
    render(
      <MemoryRouter>
        <ContainerActionsMenu container={container} onFrigateUpdateStarted={onFrigateUpdateStarted} />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    fireEvent.click(screen.getByRole("button", { name: "Update controller software" }));

    const dialog = screen.getByRole("dialog", { name: "Update controller software" });
    expect(dialog).toHaveTextContent("ct1/board");
    fireEvent.click(within(dialog).getByRole("button", { name: "Report started" }));
    expect(onFrigateUpdateStarted).toHaveBeenCalledWith({ jobId: "job-1" });
    fireEvent.click(within(dialog).getByRole("button", { name: "Close update" }));
    expect(screen.queryByRole("dialog", { name: "Update controller software" })).not.toBeInTheDocument();
  });

  it.each([
    ["Sleep container", "mining/stop"],
    ["Wake container", "mining/start"],
  ])("confirms %s and dispatches once to the controller", async (label, path) => {
    statusRequest.mockResolvedValueOnce(json({ mining: path === "mining/stop" }));
    renderMenu();
    await openAction(label);
    expect(request).not.toHaveBeenCalled();
    const dialog = screen.getByTestId("container-action-dialog");
    expect(dialog).toHaveTextContent("Container 1");
    expect(dialog).toHaveTextContent(
      "Applies to the whole container. Isolated boards keep their individual mining state.",
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
    expect(request).toHaveBeenCalledTimes(1);
    expect(request).toHaveBeenCalledWith(
      { deviceIdentifier: "ct1/board", mining: path === "mining/start" },
      expect.objectContaining({ timeoutMs: 10_000 }),
    );
  });

  it("cancels without issuing a command", async () => {
    renderMenu();
    await openAction("Sleep container");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(request).not.toHaveBeenCalled();
  });

  it.each([
    {
      source: "controller",
      body: { message: "Controller unavailable" },
      status: 503,
      detail: "Controller unavailable",
    },
    { source: "command authorization", body: { error: "Permission denied" }, status: 403, detail: "Permission denied" },
    {
      source: "node connection",
      body: { error: "Failed to connect to container" },
      status: 502,
      detail: "Failed to connect to container",
    },
  ])("shows $source errors and lets the operator retry", async ({ detail }) => {
    request.mockRejectedValueOnce(new Error(detail)).mockResolvedValueOnce(json({}));
    renderMenu();
    await openAction("Sleep container");
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(detail);
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
    expect(request).toHaveBeenCalledTimes(2);
  });

  it("prevents duplicate dispatch while a command is pending", async () => {
    statusRequest.mockResolvedValueOnce(json({ mining: false }));
    let finish!: (response: Record<string, unknown>) => void;
    request.mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    renderMenu();
    await openAction("Wake container");
    const confirm = screen.getByRole("button", { name: "Confirm" });
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    expect(confirm).toBeDisabled();
    expect(request).toHaveBeenCalledTimes(1);
    finish(json({}));
    await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
  });

  it("waits for controller acknowledgement after queue acceptance", async () => {
    let finish!: (response: unknown) => void;
    state.commandResult.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    renderMenu();
    await openAction("Sleep container");
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(state.commandResult).toHaveBeenCalledTimes(1));
    expect(screen.getByRole("button", { name: "Sending…" })).toBeDisabled();
    expect(state.pushToast).not.toHaveBeenCalled();
    expect(request).toHaveBeenCalledTimes(1);
    finish({ result: { status: "finished", successCount: 1, failureCount: 0, deviceResults: [] } });
    await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
    expect(request).toHaveBeenCalledTimes(1);
  });

  it("does not resend a write when its result cannot be read", async () => {
    state.commandResult.mockRejectedValueOnce(new Error("node disconnected"));
    renderMenu();
    await openAction("Sleep container");
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Command outcome unconfirmed");
    expect(state.pushToast).not.toHaveBeenCalled();
    expect(request).toHaveBeenCalledTimes(1);
  });

  it("validates power bounds and preserves other target settings", async () => {
    request
      .mockResolvedValueOnce(
        json({
          watts: 1000,
          minimumWatts: 500,
          maximumWatts: 2000,
          performanceMode: "PERFORMANCE_MODE_EFFICIENCY",
          balanceBays: true,
          hashOnDisconnect: true,
        }),
      )
      .mockResolvedValueOnce(json({ watts: 1500 }));
    renderMenu();
    await openAction("Manage power");
    const input = screen.getByLabelText("Container power target");
    await waitFor(() => expect(input).toHaveValue(1000));
    const confirm = screen.getByRole("button", { name: "Confirm" });
    for (const value of ["", "-1", "2001"]) {
      fireEvent.change(input, { target: { value } });
      expect(confirm).toBeDisabled();
    }
    fireEvent.change(input, { target: { value: "1500" } });
    fireEvent.click(confirm);
    await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
    expect(request).toHaveBeenNthCalledWith(
      2,
      {
        deviceIdentifier: "ct1/board",
        watts: 1500,
        performanceMode: "PERFORMANCE_MODE_EFFICIENCY",
        balanceBays: true,
        hashOnDisconnect: true,
      },
      expect.objectContaining({ timeoutMs: 10_000 }),
    );
  });

  it.each([0, undefined])("requires at least 1 W when the controller minimum is %s", async (minimumWatts) => {
    request
      .mockResolvedValueOnce(json({ watts: 0, minimumWatts, maximumWatts: 2000 }))
      .mockResolvedValueOnce(json({ watts: 1 }));
    renderMenu();
    await openAction("Manage power");
    const input = screen.getByLabelText("Container power target");
    await waitFor(() => expect(input).toBeEnabled());
    const confirm = screen.getByRole("button", { name: "Confirm" });
    for (const value of ["0", "0.5", "-1"]) {
      fireEvent.change(input, { target: { value } });
      expect(confirm).toBeDisabled();
      fireEvent.click(confirm);
      expect(request).toHaveBeenCalledTimes(1); // Only the target read; no write.
    }
    expect(screen.getByText("Minimum 1 W; maximum 2,000 W.")).toBeInTheDocument();
    fireEvent.change(input, { target: { value: "1" } });
    expect(confirm).toBeEnabled();
    fireEvent.click(confirm);
    await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
    expect(request).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ deviceIdentifier: "ct1/board", watts: 1 }),
      expect.objectContaining({ timeoutMs: 10_000 }),
    );
  });

  it.each([true, false])("offers only the applicable mining command when mining is %s", async (mining) => {
    statusRequest.mockResolvedValueOnce(json({ mining }));
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    const menu = await screen.findByTestId("container-ct1/board-actions-popover");
    await within(menu).findByRole("button", { name: mining ? "Sleep container" : "Wake container" });
    expect(
      within(menu)
        .getAllByRole("button")
        .map((button) => button.querySelector("span")?.textContent),
    ).toEqual([
      "View container",
      mining ? "Sleep container" : "Wake container",
      "Manage power",
      "Update firmware",
      "Unpair",
    ]);
    expect(statusRequest).toHaveBeenCalledWith(
      { deviceIdentifier: "ct1/board" },
      expect.objectContaining({ timeoutMs: 10_000 }),
    );
  });

  it("hides both commands while status is loading and refreshes after a command", async () => {
    let finish!: (response: Record<string, unknown>) => void;
    statusRequest.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Sleep container" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Wake container" })).not.toBeInTheDocument();
    finish(json({ mining: true }));
    fireEvent.click(await screen.findByRole("button", { name: "Sleep container" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
    statusRequest.mockResolvedValueOnce(json({ mining: false }));
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(await screen.findByRole("button", { name: "Wake container" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sleep container" })).not.toBeInTheDocument();
    expect(statusRequest).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["MINING_OPERATING_STATE_STOPPED", true, "Wake container", "Sleep container"],
    ["MINING_OPERATING_STATE_NO_POOLS", false, "Sleep container", "Wake container"],
  ] as const)(
    "uses explicit %s status ahead of aggregate board mining",
    async (operatingState, mining, shown, hidden) => {
      statusRequest.mockResolvedValueOnce(json({ mining, operatingState }));
      renderMenu();
      fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
      expect(await screen.findByRole("button", { name: shown })).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: hidden })).not.toBeInTheDocument();
    },
  );

  it("ignores an old status response after closing and reopening the menu", async () => {
    let finish!: (response: Record<string, unknown>) => void;
    statusRequest.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    renderMenu();
    const trigger = screen.getByRole("button", { name: "Actions for Container 1" });
    fireEvent.click(trigger);
    fireEvent.click(trigger);
    expect(statusRequest.mock.calls[0][1]?.signal?.aborted).toBe(true);
    statusRequest.mockResolvedValueOnce(json({ mining: false }));
    fireEvent.click(trigger);
    expect(await screen.findByRole("button", { name: "Wake container" })).toBeInTheDocument();
    finish(json({ mining: true }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Sleep container" })).not.toBeInTheDocument());
  });

  it("keeps permission-limited menus available for a later status refresh", async () => {
    state.permissions = ["miner:read", "miner:start_mining"];
    renderMenu();
    const trigger = screen.getByRole("button", { name: "Actions for Container 1" });
    fireEvent.click(trigger);
    await waitFor(() => expect(statusRequest).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "No applicable commands" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sleep container" })).not.toBeInTheDocument();
    fireEvent.click(trigger);
    statusRequest.mockResolvedValueOnce(json({ mining: false }));
    fireEvent.click(trigger);
    expect(await screen.findByRole("button", { name: "Wake container" })).toBeInTheDocument();
  });

  it("keeps power available when the controller responds without a mining state", async () => {
    statusRequest.mockResolvedValueOnce(json({}));
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await waitFor(() => expect(statusRequest).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "Container status unavailable" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sleep container" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Wake container" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Manage power" })).toBeEnabled();
  });

  it("opens the embedded container view using the controller identifier", async () => {
    renderMenu({ site: { id: 1n, label: "West site" } });
    await openAction("View container");
    expect(screen.getByTestId("location")).toHaveTextContent("/miners/ct1%2Fboard");
    expect(request).not.toHaveBeenCalled();
  });

  it("hides the view and log actions when Fleet cannot reach the controller", () => {
    state.permissions = ["miner:read", "miner:download_logs", "miner:set_power_target"];
    renderMenu({ embeddedWebViewAvailable: false });
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "View container" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Controller logs" })).not.toBeInTheDocument();
  });

  it("opens controller logs only with the log download permission", async () => {
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Controller logs" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));

    state.permissions = ["miner:read", "miner:download_logs"];
    await openAction("Controller logs");
    expect(screen.getByTestId("location")).toHaveTextContent("/miners/ct1%2Fboard/logs");
  });

  it("hides pool and worker actions with unknown readiness", async () => {
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await screen.findByRole("button", { name: "Sleep container" });
    for (const name of ["Edit pool configuration", "Update worker name"]) {
      expect(screen.queryByRole("button", { name: new RegExp(`^${name}`) })).not.toBeInTheDocument();
    }
    expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument();
    expect(request).not.toHaveBeenCalled();
  });

  it("offers readers only the container view", () => {
    state.permissions = ["miner:read"];
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    const menu = screen.getByTestId("container-ct1/board-actions-popover");
    expect(
      within(menu)
        .getAllByRole("button")
        .map((button) => button.querySelector("span")?.textContent),
    ).toEqual(["View container"]);
    expect(statusRequest).not.toHaveBeenCalled();
  });

  it.each([
    ["miner:reboot", "Update firmware"],
    ["miner:firmware_update", "Update firmware"],
    ["pool:read", "Edit pool configuration"],
    ["miner:update_pools", "Edit pool configuration"],
    ["miner:update_worker_names", "Update worker name"],
  ])("hides %s-dependent settings without that permission", async (permission, label) => {
    state.permissions = state.permissions.filter((key) => key !== permission);
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await screen.findByRole("button", { name: "Sleep container" });
    expect(screen.queryByRole("button", { name: label })).not.toBeInTheDocument();
  });

  it("hides the menu without permission to read the container", () => {
    state.permissions = state.permissions.filter((key) => key !== "miner:read");
    renderMenu();
    expect(screen.queryByRole("button", { name: "Actions for Container 1" })).not.toBeInTheDocument();
  });

  it.each([
    [404, "miner not found or cannot be proxied"],
    [502, "Failed to connect to container"],
    [403, "Permission denied"],
  ])("keeps native navigation available when the command API returns %s", async (_code, error) => {
    statusRequest.mockRejectedValueOnce(new Error(error));
    renderMenu();
    const trigger = screen.getByRole("button", { name: "Actions for Container 1" });
    expect(trigger).toBeEnabled();
    fireEvent.click(trigger);
    await waitFor(() => expect(statusRequest).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "Container status unavailable" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sleep container" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Wake container" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Manage power" })).toBeEnabled();
    expect(request).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "View container" }));
    expect(screen.getByTestId("location")).toHaveTextContent("/miners/ct1%2Fboard");
  });

  it("checks command availability for operators with only power permissions", async () => {
    state.permissions = ["miner:read", "miner:set_power_target"];
    statusRequest.mockRejectedValueOnce(new Error("container not found"));
    renderMenu();
    const trigger = screen.getByRole("button", { name: "Actions for Container 1" });
    fireEvent.click(trigger);
    expect(screen.getByRole("button", { name: "Manage power" })).toBeEnabled();
    await waitFor(() => expect(statusRequest).toHaveBeenCalledTimes(1));
    fireEvent.click(trigger);
    fireEvent.click(trigger);
    await waitFor(() => expect(screen.getByRole("button", { name: "Manage power" })).toBeEnabled());
    expect(statusRequest).toHaveBeenCalledTimes(2);
    expect(request).not.toHaveBeenCalled();
  });
});

describe("container unpair", () => {
  it("confirms and unpairs only the controller even when its controller is unavailable", async () => {
    statusRequest.mockRejectedValueOnce(new Error("Controller unavailable"));
    renderMenu();
    await openAction("Unpair");
    expect(state.deleteMiners).not.toHaveBeenCalled();
    const dialog = screen.getByTestId("container-unpair-dialog");
    expect(dialog).toHaveTextContent("Container 1");
    fireEvent.click(within(dialog).getByRole("button", { name: "Unpair" }));
    await waitFor(() => expect(screen.queryByTestId("container-unpair-dialog")).not.toBeInTheDocument());
    expect(state.pushToast).toHaveBeenCalledWith({
      message: "Container 1: container unpaired.",
      status: STATUSES.success,
    });
    expect(state.deleteMiners).toHaveBeenCalledExactlyOnceWith({
      deviceSelector: {
        selectionType: { case: "includeDevices", value: { deviceIdentifiers: ["ct1/board"] } },
      },
    });
    expect(request).not.toHaveBeenCalled();
    expect(screen.getByTestId("location")).toHaveTextContent("/");
  });

  it("cancels without unpairing", async () => {
    renderMenu();
    await openAction("Unpair");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByTestId("container-unpair-dialog")).not.toBeInTheDocument();
    expect(state.deleteMiners).not.toHaveBeenCalled();
  });

  it("hides Unpair without delete permission", async () => {
    state.permissions = ["miner:read"];
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Unpair" })).not.toBeInTheDocument();
  });

  it("does not require controller command permissions", async () => {
    state.permissions = ["miner:read", "miner:delete"];
    renderMenu();
    await openAction("Unpair");
    expect(screen.getByTestId("container-unpair-dialog")).toBeInTheDocument();
    expect(statusRequest).not.toHaveBeenCalled();
  });

  it("prevents duplicate submissions and dismissal while unpairing", async () => {
    let finish!: (result: { deletedCount: number }) => void;
    state.deleteMiners.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    renderMenu();
    await openAction("Unpair");
    const confirm = screen.getByRole("button", { name: "Unpair" });
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    expect(confirm).toBeDisabled();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    expect(state.deleteMiners).toHaveBeenCalledTimes(1);
    finish({ deletedCount: 1 });
    await waitFor(() => expect(screen.queryByTestId("container-unpair-dialog")).not.toBeInTheDocument());
  });

  it("shows errors and allows retry", async () => {
    state.deleteMiners.mockRejectedValueOnce(new Error("Unable to unpair container"));
    const onUnpaired = vi.fn();
    renderMenu({}, onUnpaired);
    await openAction("Unpair");
    fireEvent.click(screen.getByRole("button", { name: "Unpair" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Unable to unpair container");
    expect(onUnpaired).not.toHaveBeenCalled();
    expect(state.pushToast).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Unpair" }));
    await waitFor(() => expect(screen.queryByTestId("container-unpair-dialog")).not.toBeInTheDocument());
    expect(state.deleteMiners).toHaveBeenCalledTimes(2);
    expect(onUnpaired).toHaveBeenCalledExactlyOnceWith("ct1/board");
  });

  it("rechecks permission before confirmation", async () => {
    const view = renderMenu();
    await openAction("Unpair");
    state.permissions = ["miner:read"];
    view.rerender(
      <MemoryRouter>
        <ContainerActionsMenu container={container} />
      </MemoryRouter>,
    );
    expect(screen.getByRole("button", { name: "Unpair" })).toBeDisabled();
    expect(state.deleteMiners).not.toHaveBeenCalled();
  });
});

it.each([true, false])("confirms default-group-only scope after activation (mining=%s)", async (mining) => {
  observe({ enabled: true });
  state.getState.mockResolvedValue({ enabled: true, suspended: false, observedAt });
  statusRequest.mockImplementation(async () => json({ mining }));
  const verb = mining ? "Sleep" : "Wake";
  renderMenu();
  fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
  await screen.findByRole("button", { name: `${verb} default mining group` });
  expect(screen.queryByRole("button", { name: `${verb} container` })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: `${verb} default mining group` }));
  expect(screen.getByTestId("container-action-dialog")).toHaveTextContent(
    "Applies only to the default mining group. Other mining groups are unaffected.",
  );
  expect(screen.getByTestId("container-action-dialog")).not.toHaveTextContent("whole container");
});

it("resumes a paused container instead of waking only the default group", async () => {
  observe({ enabled: true });
  state.getState.mockResolvedValue({ enabled: true, suspended: true, observedAt });
  state.resumeMining.mockResolvedValue({ batchIdentifier: "resume-1" });
  statusRequest.mockImplementation(async () => json({ mining: false }));
  renderMenu();
  await openAction("Resume container mining");
  const dialog = screen.getByTestId("container-action-dialog");
  expect(dialog).toHaveTextContent("Container mining is paused. Each mining group returns to its own mining state.");
  fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));
  await waitFor(() => expect(screen.queryByTestId("container-action-dialog")).not.toBeInTheDocument());
  expect(state.resumeMining).toHaveBeenCalledExactlyOnceWith(
    { deviceIdentifier: "ct1/board" },
    expect.objectContaining({ timeoutMs: 10_000 }),
  );
  expect(request).not.toHaveBeenCalled();
});

it.each([
  ["the read fails", () => Promise.reject(new Error("Controller unavailable"))],
  ["Fleet returns only its saved state", () => Promise.resolve({ enabled: true, suspended: false })],
])("offers no start command when %s", async (_, answer) => {
  observe({ enabled: true });
  state.getState.mockImplementation(answer);
  statusRequest.mockImplementation(async () => json({ mining: false }));
  renderMenu();
  fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
  expect(await screen.findByTitle("Container controls are unavailable through Fleet.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Wake|Resume container mining/ })).not.toBeInTheDocument();
});

it.each([true, false])("keeps legacy controls available when group observation fails (mining=%s)", async (mining) => {
  state.getState.mockRejectedValue(new Error("Fleet Node requires protocol v6"));
  observation = undefined;
  statusRequest.mockImplementation(async () => json({ mining }));
  renderMenu();
  fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
  expect(await screen.findByRole("button", { name: mining ? "Sleep" : "Wake" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "Manage power" })).toBeEnabled();
  expect(
    screen.queryByRole("button", { name: /default mining group|Sleep container|Wake container/ }),
  ).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: mining ? "Sleep" : "Wake" }));
  expect(screen.getByTestId("container-action-dialog")).toHaveTextContent(
    "If mining groups are enabled, this affects only the default mining group.",
  );
  expect(screen.getByTestId("container-action-dialog")).not.toHaveTextContent("whole container");
});

it("does not wait for group observation before enabling legacy controls", async () => {
  state.getState.mockReturnValue(new Promise(() => {}));
  observation = undefined;
  renderMenu();
  fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
  expect(await screen.findByRole("button", { name: "Sleep" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "Manage power" })).toBeEnabled();
});

it.each([
  { supported: false, enabled: false, visible: false },
  { supported: true, enabled: false, visible: true },
  { supported: true, enabled: true, visible: false },
])("gates activation on controller support and state: %j", async ({ supported, enabled, visible }) => {
  state.permissions = ["miner:read", "miner:activate_mining_groups", "miner:start_mining", "miner:stop_mining"];
  observe({ supported, enabled });
  renderMenu();
  fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
  expect(state.getState).not.toHaveBeenCalled();
  await waitFor(() => expect(!!screen.queryByRole("button", { name: "Enable mining groups" })).toBe(visible));
});

it("opens deactivation recovery after a lost reply without activation permission", async () => {
  state.permissions = ["miner:read", "miner:deactivate_mining_groups", "miner:start_mining", "miner:stop_mining"];
  observe({
    enabled: false,
    supported: true,
    status: "blocked",
    canResumeDeactivation: true,
    operationId: "saved-deactivation",
    observedAt: timestampFromDate(new Date()),
  });
  renderMenu();
  await openAction("Resume disabling mining groups");
  const dialog = screen.getByRole("dialog", { name: "Disable mining groups" });
  const resume = await within(dialog).findByRole("button", { name: "Resume disabling" });
  expect(resume).toBeEnabled();
  expect(screen.queryByRole("button", { name: "Enable mining groups" })).not.toBeInTheDocument();
  fireEvent.click(resume);
  await waitFor(() =>
    expect(state.deactivate).toHaveBeenCalledExactlyOnceWith({
      deviceIdentifier: "ct1/board",
      requestId: "saved-deactivation",
      acknowledgeInterruption: true,
    }),
  );
});

it.each(["miner:start_mining", "miner:stop_mining"])("hides activation without %s", async (missing) => {
  state.permissions = ["miner:read", "miner:activate_mining_groups", "miner:start_mining", "miner:stop_mining"].filter(
    (permission) => permission !== missing,
  );
  observe({ supported: true, enabled: false });
  renderMenu();
  fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
  expect(state.getState).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "Enable mining groups" })).not.toBeInTheDocument();
});

describe("whole-container pool configuration", () => {
  const ready = () => ({ supported: true, enabled: false, observedAt: timestampFromDate(new Date()), status: "idle" });

  it("opens the shared picker for the whole container without activation or start/stop permissions", async () => {
    state.permissions = ["miner:read", "pool:read", "miner:update_pools"];
    observe(ready());
    renderMenu();
    await openAction("Edit pool configuration");
    const dialog = await screen.findByRole("dialog", { name: "Pool configuration" });
    expect(dialog).toHaveTextContent("ct1/board");
    expect(dialog).toHaveTextContent("Applies to the whole container.");
    expect(request).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Cancel pool edit" }));
    expect(screen.queryByRole("dialog", { name: "Pool configuration" })).not.toBeInTheDocument();
  });

  it("opens worker-name review for only the selected container when groups are disabled", async () => {
    observe(ready());
    renderMenu();
    await openAction("Update worker name");
    expect(await screen.findByRole("dialog", { name: "Update worker names" })).toHaveTextContent("ct1/board");
  });

  it.each(["miner:read", "miner:update_worker_names", "miner:update_pools", "pool:read"])(
    "hides worker-name updates without %s even when groups are ready",
    async (missing) => {
      state.permissions = state.permissions.filter((permission) => permission !== missing);
      observe(ready());
      renderMenu({ canAssignSite: true });
      fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
      await screen.findByRole("button", { name: "Change site" });
      expect(screen.queryByRole("button", { name: "Update worker name" })).not.toBeInTheDocument();
    },
  );

  it.each([
    { suspended: true },
    { observedAt: undefined },
    { observedAt: timestampFromDate(new Date(Date.now() - 180_000)) },
    { status: "pending" },
    { status: "applying" },
    { status: "blocked" },
  ])("keeps whole-container editing available through transient readiness state %#", async (mode) => {
    observe({ ...ready(), ...mode });
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await screen.findByRole("button", { name: /Sleep/ });
    expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Update worker name" })).toBeEnabled();
  });

  it("hides whole-container editing on unsupported firmware", async () => {
    observe({ ...ready(), supported: false });
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await screen.findByRole("button", { name: /Sleep/ });
    expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update worker name" })).not.toBeInTheDocument();
  });

  it("offers only assignment removal for a retained whole-container assignment with groups enabled", async () => {
    observe({ ...ready(), enabled: true });
    state.getAssignments.mockResolvedValue({ assignments: [{ configurationId: "retained" }], selectedCount: 1n });
    renderMenu();
    await openAction("Remove container pool assignment");
    expect(screen.getByRole("dialog", { name: "Pool configuration" })).toHaveTextContent("Remove assignment only");
    expect(screen.getByRole("dialog", { name: "Pool configuration" })).toHaveTextContent("ct1/board");
    expect(state.getAssignments).toHaveBeenCalledWith(
      { accountId: "", deviceIdentifiers: ["ct1/board"] },
      expect.anything(),
    );
    expect(request).not.toHaveBeenCalled();
  });

  it("invalidates retained assignment data when the removal dialog closes", async () => {
    observe({ ...ready(), enabled: true });
    state.getAssignments.mockResolvedValue({ assignments: [{ configurationId: "retained" }], selectedCount: 1n });
    renderMenu();
    await openAction("Remove container pool assignment");
    let finish!: (value: unknown) => void;
    state.getAssignments.mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Cancel pool edit" }));
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: "Remove container pool assignment" })).not.toBeInTheDocument();
    await act(async () => finish({ assignments: [], selectedCount: 1n }));
    expect(screen.queryByRole("button", { name: "Remove container pool assignment" })).not.toBeInTheDocument();
  });

  it("clears retained-assignment visibility when changing containers", async () => {
    observe({ ...ready(), enabled: true });
    state.getAssignments.mockResolvedValue({ assignments: [{ configurationId: "retained" }], selectedCount: 1n });
    const { rerender } = renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await screen.findByRole("button", { name: "Remove container pool assignment" });
    state.getAssignments.mockReturnValue(new Promise(() => {}));
    rerender(
      <MemoryRouter>
        <ContainerActionsMenu container={{ ...container, deviceIdentifier: "other" }} />
      </MemoryRouter>,
    );
    expect(screen.queryByRole("button", { name: "Remove container pool assignment" })).not.toBeInTheDocument();
  });

  it.each(["pool:read", "miner:update_pools", "miner:read"])(
    "does not expose assignment recovery without %s",
    async (permission) => {
      state.permissions = state.permissions.filter((value) => value !== permission);
      observe({ ...ready(), enabled: true });
      renderMenu({ canAssignSite: true });
      fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
      await screen.findByRole("button", { name: "Change site" });
      expect(state.getAssignments).not.toHaveBeenCalled();
      expect(screen.queryByRole("button", { name: "Remove container pool assignment" })).not.toBeInTheDocument();
    },
  );

  it("hides pool and worker actions when mining groups are enabled", async () => {
    observe({ ...ready(), enabled: true });
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await screen.findByRole("button", { name: "Sleep default mining group" });
    expect(screen.queryByRole("button", { name: "Remove container pool assignment" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Container pool assignment" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update worker name" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update worker name" })).not.toBeInTheDocument();
  });

  it("hides editing if group observation fails", async () => {
    state.getState.mockRejectedValue(new Error("Controller unavailable"));
    observation = undefined;
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    await screen.findByRole("button", { name: "Sleep" });
    expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update worker name" })).not.toBeInTheDocument();
  });

  it("hides editing until group mode is known", async () => {
    state.getState.mockReturnValue(new Promise(() => {}));
    observation = undefined;
    renderMenu();
    fireEvent.click(screen.getByRole("button", { name: "Actions for Container 1" }));
    expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update worker name" })).not.toBeInTheDocument();
  });
});

describe("container firmware update", () => {
  beforeEach(() => {
    state.firmwareUpdate.mockReset();
  });

  it("queues firmware for exactly the selected container", async () => {
    state.firmwareUpdate.mockResolvedValue({ batchIdentifier: "batch-fw" });
    renderMenu();
    await openAction("Update firmware");
    fireEvent.click(screen.getByRole("button", { name: "Confirm hashboard update" }));
    await waitFor(() =>
      expect(state.firmwareUpdate).toHaveBeenCalledWith(
        expect.objectContaining({
          firmwareFileId: "ct1-firmware",
          deviceSelector: expect.objectContaining({
            selectionType: {
              case: "includeDevices",
              value: expect.objectContaining({ deviceIdentifiers: [container.deviceIdentifier] }),
            },
          }),
        }),
      ),
    );
    await waitFor(() =>
      expect(state.pushToast).toHaveBeenCalledWith({
        message: "Hashboard firmware update queued. Board progress is available in module details.",
        status: STATUSES.success,
      }),
    );
  });

  it("queues PSU firmware through the same command and says where its progress is", async () => {
    state.firmwareUpdate.mockResolvedValue({ batchIdentifier: "batch-psu" });
    renderMenu();
    await openAction("Update firmware");
    fireEvent.click(screen.getByRole("button", { name: "Confirm PSU update" }));
    await waitFor(() =>
      expect(state.firmwareUpdate).toHaveBeenCalledWith(
        expect.objectContaining({ firmwareFileId: "ct1-psu-firmware" }),
      ),
    );
    await waitFor(() =>
      expect(state.pushToast).toHaveBeenCalledWith({
        message: "PSU firmware update queued. PSU progress is available in module details.",
        status: STATUSES.success,
      }),
    );
  });

  it("shows the server's message without the protocol code", async () => {
    state.firmwareUpdate.mockImplementation(async () => {
      throw new ConnectError("firmware targets another model", Code.FailedPrecondition);
    });
    renderMenu();
    await openAction("Update firmware");
    fireEvent.click(screen.getByRole("button", { name: "Confirm hashboard update" }));
    await waitFor(() =>
      expect(state.pushToast).toHaveBeenCalledWith({
        message: "firmware targets another model",
        status: STATUSES.error,
      }),
    );
  });
});

it("blocks power submission when status and power-target reads fail", async () => {
  statusRequest.mockRejectedValue(new Error("status unavailable"));
  request.mockRejectedValue(new Error("power target unavailable"));
  renderMenu();
  await openAction("Manage power");
  expect(await screen.findByRole("alert")).toHaveTextContent("power target unavailable");
  const confirm = screen.getByRole("button", { name: "Confirm" });
  expect(confirm).toBeDisabled();
  fireEvent.click(confirm);
  expect(state.setPowerTarget).not.toHaveBeenCalled();
  expect(request).toHaveBeenCalledTimes(1);
});
