import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import MiningActionsMenu from "./MiningActionsMenu";
import { MiningGroupObservationSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";
import { createDeferred } from "@/tests/deferred";

const mocks = vi.hoisted(() => ({
  options: vi.fn(),
  groups: vi.fn(),
  reviewGroups: vi.fn(),
  submitGroups: vi.fn(),
  submit: vi.fn(),
  results: vi.fn(),
  permissions: [] as string[],
  toast: vi.fn(),
  updateToast: vi.fn(),
}));
vi.mock("@/protoFleet/api/clients", () => ({
  miningGroupsClient: { getState: mocks.groups, reviewMining: mocks.reviewGroups, setMining: mocks.submitGroups },
  containersClient: {
    getModuleMiningOptions: mocks.options,
    setModuleMining: mocks.submit,
    getEquipmentCommandResult: mocks.results,
  },
}));
vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  usePermissions: () => mocks.permissions,
}));
vi.mock("@/shared/features/toaster", () => ({
  pushToast: mocks.toast,
  updateToast: mocks.updateToast,
  STATUSES: { loading: "loading", success: "success", error: "error" },
}));
vi.mock("@/shared/components/Popover/usePopoverPosition", () => ({
  default: () => ({ popoverRef: { current: null }, popoverStyle: {}, popoverAnimation: "" }),
}));
const modules = [
  create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 11n },
    name: "North T1 M2",
    deviceIdentifier: "north",
  }),
  create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 12n },
    name: "South T2 M2",
    deviceIdentifier: "south",
  }),
];
beforeEach(() => {
  vi.clearAllMocks();
  useFleetStore.getState().auth.setPermissions([], {});
  mocks.permissions = [];
  mocks.groups.mockResolvedValue({ enabled: false, supported: true, status: "idle" });
  vi.spyOn(Math, "random").mockReturnValue(0.5);
  mocks.toast.mockReturnValue(1);
  mocks.options.mockResolvedValue({ canStart: true, canStop: true, unavailableReason: "" });
  mocks.submit.mockResolvedValue({
    commands: [
      { deviceIdentifier: "north", moduleIds: [11n], batchIdentifier: "a" },
      { deviceIdentifier: "south", moduleIds: [12n], batchIdentifier: "b" },
    ],
  });
  mocks.results.mockImplementation(async ({ deviceIdentifier }) => ({
    result: {
      status: "finished",
      successCount: deviceIdentifier === "north" ? 1 : 0,
      failureCount: deviceIdentifier === "south" ? 1 : 0,
    },
  }));
});
it("confirms named modules and preserves exact selection and known successes across controllers", async () => {
  const refresh = vi.fn();
  render(<MiningActionsMenu kind="module" items={modules} onRefresh={refresh} />);
  fireEvent.click(await screen.findByRole("button", { name: "Actions for 2 selected modules" }));
  const stop = await screen.findByRole("button", { name: "Stop mining" });
  await waitFor(() => expect(stop).toBeEnabled());
  fireEvent.click(stop);
  const dialog = screen.getByTestId("module-mining-dialog");
  expect(dialog).toHaveTextContent("North T1 M2");
  expect(dialog).toHaveTextContent("South T2 M2");
  expect(mocks.submit).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: "Stop mining" }));
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(mocks.submit).toHaveBeenCalledExactlyOnceWith({ moduleIds: [11n, 12n], mining: false }, expect.anything());
  expect(mocks.updateToast).toHaveBeenLastCalledWith(
    1,
    expect.objectContaining({
      status: "error",
      message: expect.stringContaining("Stopped mining on 1 out of 2 modules"),
    }),
  );
});
it("disables unsafe module controls without rendering identity diagnostics as menu items", async () => {
  mocks.options.mockResolvedValue({
    canStart: false,
    canStop: false,
    unavailableReason: "Module identity unavailable",
  });
  render(<MiningActionsMenu kind="module" items={[modules[0]]} onRefresh={vi.fn()} />);
  expect(screen.queryByRole("button", { name: "Actions for North T1 M2" })).not.toBeInTheDocument();
  await waitFor(() => expect(mocks.options).toHaveBeenCalled());
  expect(screen.queryByRole("button", { name: "Module identity unavailable" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Checking module controls…" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Start mining" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Stop mining" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Reboot" })).not.toBeInTheDocument();
  expect(mocks.submit).not.toHaveBeenCalled();
});
it("hides mining operations that are not authorized", async () => {
  mocks.options.mockResolvedValue({ canStart: true, canStop: false, unavailableReason: "" });
  render(<MiningActionsMenu kind="module" items={[modules[0]]} onRefresh={vi.fn()} />);
  fireEvent.click(await screen.findByRole("button", { name: "Actions for North T1 M2" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "Start mining" })).toBeEnabled());
  expect(screen.queryByRole("button", { name: "Stop mining" })).not.toBeInTheDocument();
});

it("refreshes mining actions when the same module moves between sites", async () => {
  const reads = ["site:read", "fleet:read", "miner:read"];
  useFleetStore.getState().auth.setPermissions([], {
    "7": { permissions: [...reads, "miner:start_mining"] },
    "8": { permissions: [...reads, "miner:stop_mining"] },
  });
  const menu = (siteId: bigint) => <MiningActionsMenu kind="module" items={[{ ...modules[0], siteId }]} />;
  mocks.options.mockResolvedValue({ canStart: true, canStop: false });
  const { rerender } = render(menu(7n));
  const trigger = { name: "Actions for North T1 M2" };
  fireEvent.click(await screen.findByRole("button", trigger));
  expect(await screen.findByRole("button", { name: "Start mining" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", trigger));
  const pending = createDeferred<{ canStart: boolean; canStop: boolean }>();
  mocks.options.mockClear().mockReturnValue(pending.promise);
  rerender(menu(8n));
  await waitFor(() => expect(mocks.options).toHaveBeenCalledWith({ moduleIds: [11n] }, expect.anything()));
  expect(screen.queryByRole("button", trigger)).not.toBeInTheDocument();
  await act(async () => pending.resolve({ canStart: false, canStop: true }));
  fireEvent.click(await screen.findByRole("button", trigger));
  expect(await screen.findByRole("button", { name: "Stop mining" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: "Start mining" })).not.toBeInTheDocument();
});

it("requires a group mining grant at every selected module site", () => {
  mocks.permissions = ["miner:start_mining"];
  useFleetStore
    .getState()
    .auth.setPermissions(mocks.permissions, { "7": { permissions: ["site:read", "fleet:read", "miner:read"] } });
  const items = modules.map((item, i) => ({
    ...item,
    siteId: i === 0 ? 7n : 8n,
    miningGroups: create(MiningGroupObservationSchema, { supported: true, enabled: true }),
  }));
  render(<MiningActionsMenu kind="module" items={items} />);
  expect(screen.queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();
  expect(mocks.options).not.toHaveBeenCalled();
});

it("retains an open confirmation but prevents submission when the module becomes unavailable", async () => {
  const { rerender } = render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
  fireEvent.click(await screen.findByRole("button", { name: "Actions for North T1 M2" }));
  const stop = await screen.findByRole("button", { name: "Stop mining" });
  await waitFor(() => expect(stop).toBeEnabled());
  fireEvent.click(stop);
  rerender(<MiningActionsMenu kind="module" items={[modules[0]]} unavailable />);
  const dialog = screen.getByTestId("module-mining-dialog");
  expect(dialog).toHaveTextContent("Controls unavailable");
  const confirm = within(dialog).getByRole("button", { name: "Stop mining" });
  expect(confirm).toBeDisabled();
  fireEvent.click(confirm);
  expect(mocks.submit).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(await screen.findByRole("button", { name: "Actions for North T1 M2" })).toHaveFocus();
});

it.each([true, false])("limits closed module retries when LED action exists=%s", async (led) => {
  vi.useFakeTimers();
  try {
    mocks.permissions = ["miner:start_mining", ...(led ? ["miner:blink_led"] : [])];
    mocks.options.mockResolvedValue({ canStart: false, canStop: false });
    const { unmount } = render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
    await act(async () => {});
    await act(async () => vi.advanceTimersByTimeAsync(60_000));
    expect(mocks.options).toHaveBeenCalledTimes(led ? 1 : 5);
    unmount();
  } finally {
    vi.useRealTimers();
  }
});

it("does not retry mining options when the server denies the viewer", async () => {
  vi.useFakeTimers();
  try {
    mocks.options.mockRejectedValue(new ConnectError("actions denied", Code.PermissionDenied));
    const { unmount } = render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
    await act(async () => vi.advanceTimersByTimeAsync(120_000));
    expect(mocks.options).toHaveBeenCalledTimes(1);
    unmount();
  } finally {
    vi.useRealTimers();
  }
});

it("stops closed module polling when pool editing is available without LED permission", async () => {
  vi.useFakeTimers();
  try {
    mocks.permissions = ["miner:start_mining", "miner:stop_mining", "miner:update_pools", "pool:read"];
    mocks.options.mockResolvedValue({ canStart: false, canStop: false });
    mocks.groups.mockResolvedValue({ supported: true, enabled: true });
    const { unmount } = render(
      <MiningActionsMenu
        kind="module"
        items={[
          {
            ...modules[0],
            deviceIdentifier: "ct1",
            miningGroups: create(MiningGroupObservationSchema, { supported: true, enabled: true }),
          },
        ]}
      />,
    );
    await act(async () => {});
    expect(screen.getByRole("button", { name: /Actions for/ })).toBeInTheDocument();
    const optionReads = mocks.options.mock.calls.length;
    await act(async () => vi.advanceTimersByTimeAsync(120_000));
    expect(mocks.groups).not.toHaveBeenCalled();
    expect(mocks.options).toHaveBeenCalledTimes(optionReads);
    unmount();
  } finally {
    vi.useRealTimers();
  }
});

it.each(["pending", "failure"])("recovers site-scoped module actions after %s without org grants", async (initial) => {
  vi.useFakeTimers();
  try {
    mocks.permissions = [];
    mocks.groups.mockResolvedValue({ enabled: false, supported: true, status: "idle" });
    if (initial === "pending") mocks.options.mockResolvedValueOnce({ canStart: false, canStop: false });
    else mocks.options.mockRejectedValueOnce(new ConnectError("offline", Code.Unavailable));
    const { unmount } = render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
    await act(async () => {});
    expect(screen.queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();
    await act(async () => vi.advanceTimersByTimeAsync(4000));
    expect(screen.getByRole("button", { name: /Actions for/ })).toBeInTheDocument();
    unmount();
  } finally {
    vi.useRealTimers();
  }
});

it("uses group confirmation for group-enabled modules with site-scoped access", async () => {
  mocks.permissions = [];
  mocks.groups.mockResolvedValue({ enabled: false, supported: true, status: "idle" });
  mocks.reviewGroups.mockResolvedValue({
    groups: [
      {
        deviceIdentifier: "north",
        groupId: "g",
        reviewToken: "review",
        mining: false,
        boards: [{ hashboardId: 1n, name: "Outside board" }],
      },
    ],
  });
  mocks.submitGroups.mockResolvedValue({ operationId: "op" });
  mocks.groups.mockResolvedValue({ operationId: "op", status: "complete" });
  render(
    <MiningActionsMenu
      kind="module"
      items={[
        { ...modules[0], miningGroups: create(MiningGroupObservationSchema, { supported: true, enabled: true }) },
      ]}
    />,
  );
  fireEvent.click(await screen.findByRole("button", { name: /Actions for/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Start mining group" }));
  await screen.findByText("Outside board");
  expect(mocks.submitGroups).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Start mining group" }));
  await waitFor(() => expect(mocks.submitGroups).toHaveBeenCalledOnce());
  expect(mocks.submit).not.toHaveBeenCalled();
});

it.each(["enabled", "unavailable", "missing identity"])(
  "refuses direct mining when current mode is %s",
  async (scenario) => {
    const items =
      scenario === "missing identity"
        ? modules.map((item) => create(InventoryItemSchema, { ...item, deviceIdentifier: "" }))
        : modules;
    render(<MiningActionsMenu kind="module" items={items} />);
    fireEvent.click(await screen.findByRole("button", { name: "Actions for 2 selected modules" }));
    fireEvent.click(await screen.findByRole("button", { name: "Stop mining" }));
    // Mode changes after the confirmation was opened; the saved selection is unchanged.
    if (scenario === "enabled") mocks.groups.mockResolvedValue({ enabled: true, status: "idle" });
    if (scenario === "unavailable") mocks.groups.mockRejectedValue(new Error("Controller offline"));
    fireEvent.click(within(screen.getByTestId("module-mining-dialog")).getByRole("button", { name: "Stop mining" }));
    await waitFor(() =>
      expect(mocks.updateToast).toHaveBeenCalledWith(1, expect.objectContaining({ status: "error" })),
    );
    expect(mocks.submit).not.toHaveBeenCalled();
    if (scenario === "enabled") {
      expect(mocks.updateToast).toHaveBeenCalledWith(
        1,
        expect.objectContaining({ message: expect.stringContaining("review the affected group") }),
      );
    }
  },
);
