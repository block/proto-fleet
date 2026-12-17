import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import HashboardPoolAction from "./HashboardPoolAction";
import MiningActionsMenu from "./MiningActionsMenu";
import {
  type MiningGroupObservation,
  MiningGroupObservationSchema,
} from "@/protoFleet/api/generated/containers/v1/containers_pb";
import {
  EntityKind,
  HashboardSlotSchema,
  InventoryItemSchema,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { type GetStateResponse } from "@/protoFleet/api/generated/mininggroups/v1/mininggroups_pb";

const mocks = vi.hoisted(() => ({
  permissions: [] as string[],
  verify: vi.fn(),
  options: vi.fn(),
  editor: vi.fn(),
  groups: vi.fn(),
}));
vi.mock("@/protoFleet/api/clients", () => ({
  miningGroupsClient: { getState: mocks.groups },
  authClient: { verifyCredentials: mocks.verify },
  containersClient: { getModuleMiningOptions: mocks.options },
}));
vi.mock("@/protoFleet/store", async (original) => ({
  ...(await original<typeof import("@/protoFleet/store")>()),
  usePermissions: () => mocks.permissions,
}));
vi.mock("@/protoFleet/features/poolConfigurations/api", () => ({
  usePoolConfigurationClient: () => ({
    accountId: "",
    readOnly: false,
    client: {
      listConfigurations: async () => ({ configurations: [], nextPageToken: "" }),
      getAssignments: mocks.editor,
    },
  }),
  usePoolConfigurationPermissions: () => ({
    read: true,
    manage: false,
    change: mocks.permissions.includes("miner:update_pools"),
  }),
}));
vi.mock("@/shared/components/Popover/usePopoverPosition", () => ({
  default: () => ({ popoverRef: { current: null }, popoverStyle: {}, popoverAnimation: "" }),
}));
let observation: MiningGroupObservation;
const observe = (value: Partial<GetStateResponse>) => {
  observation = create(MiningGroupObservationSchema, {
    supported: value.supported,
    enabled: value.enabled,
    observedAt: value.observedAt,
    status: value.status,
    canResumeDeactivation: value.canResumeDeactivation,
  });
  mocks.groups.mockResolvedValue(value);
};
beforeEach(() => {
  vi.spyOn(Math, "random").mockReturnValue(0.5);
  vi.clearAllMocks();
  mocks.permissions = ["miner:update_pools", "pool:read", "miner:start_mining", "miner:stop_mining"];
  mocks.options.mockResolvedValue({ canStart: false, canStop: false, unavailableReason: "" });
  mocks.verify.mockResolvedValue({});
  mocks.editor.mockResolvedValue({ assignments: [], selectedCount: 1n });
  mocks.groups.mockReset();
  observe({
    supported: true,
    enabled: true,
    observedAt: timestampFromDate(new Date()),
    status: "complete",
  });
});

function action(kind: "module" | "hashboard", groups: MiningGroupObservation | undefined = observation) {
  if (kind === "module")
    return (
      <MiningActionsMenu
        kind="module"
        items={[
          create(InventoryItemSchema, {
            ref: { kind: EntityKind.MODULE, id: 11n },
            name: "Module 11",
            workerNameSummary: "rack-one",
            deviceIdentifier: "ct1",
            miningGroups: groups,
          }),
        ]}
      />
    );
  return (
    <HashboardPoolAction
      groups={groups}
      deviceIdentifier="ct1"
      slot={create(HashboardSlotSchema, {
        position: 1,
        occupancy: "occupied",
        observedAt: timestampFromDate(new Date()),
        board: { hashboardId: 101n, moduleId: 11n, workerName: "rack-one", workerNameMode: "custom" },
      })}
    />
  );
}
async function mountAction(kind: "module" | "hashboard") {
  let view!: ReturnType<typeof render>;
  await act(async () => {
    view = render(action(kind));
  });
  return view;
}
async function openEditor() {
  fireEvent.click(await screen.findByRole("button", { name: /Actions for/ }));
  const edit = await screen.findByRole("button", { name: /^Edit pool/ });
  await waitFor(() => expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled());
  fireEvent.click(edit);
  await screen.findByText("Log in to update your pool settings");
}

it.each(["module", "hashboard"] as const)(
  "requires a successful login before opening the %s pool editor",
  async (kind) => {
    await mountAction(kind);
    await openEditor();
    expect(mocks.editor).not.toHaveBeenCalled();
    mocks.verify.mockRejectedValueOnce(new Error("invalid password"));
    fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "operator" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "password" } });
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    await screen.findByText("Invalid credentials entered.");
    expect(mocks.editor).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    await screen.findByRole("dialog", { name: /^Edit pool/ });
    expect(mocks.verify).toHaveBeenLastCalledWith({ username: "operator", password: "password" });
    expect(mocks.editor).toHaveBeenLastCalledWith(
      expect.objectContaining({
        boards: expect.objectContaining(kind === "module" ? { moduleIds: [11n] } : { hashboardIds: [101n] }),
      }),
      expect.any(Object),
    );
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await openEditor();
    expect(screen.getByLabelText("Username")).toHaveValue("");
    expect(screen.getByLabelText("Password")).toHaveValue("");
  },
);

it.each(["module", "hashboard"] as const)("canceling %s login does not open the editor", async (kind) => {
  await mountAction(kind);
  await openEditor();
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByText("Log in to update your pool settings")).not.toBeInTheDocument());
  expect(mocks.editor).not.toHaveBeenCalled();
  expect(mocks.verify).not.toHaveBeenCalled();
});

it.each(["module", "hashboard"] as const)("hides %s Edit pool until activation completes", async (kind) => {
  observe({ supported: true, enabled: false });
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  expect(mocks.groups).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
  await waitFor(() => expect(screen.queryByTestId("pool-readiness-spinner")).not.toBeInTheDocument());
  expect(screen.queryByTestId("mining-pools-icon")).not.toBeInTheDocument();
  expect(screen.queryByText("Log in to update your pool settings")).not.toBeInTheDocument();
  expect(mocks.editor).not.toHaveBeenCalled();
});

it.each(["module", "hashboard"] as const)("hides %s Edit pool on unsupported firmware", async (kind) => {
  observe({ supported: false, enabled: false });
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  await waitFor(() => expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument());
  expect(mocks.editor).not.toHaveBeenCalled();
});

it.each(["module", "hashboard"] as const)(
  "keeps %s pool review available while an operation is applying",
  async (kind) => {
    observe({
      supported: true,
      enabled: true,
      status: "applying",
      observedAt: timestampFromDate(new Date()),
    });
    await mountAction(kind);
    const trigger = screen.queryByRole("button", { name: /Actions for/ });
    if (trigger) fireEvent.click(trigger);
    expect(mocks.groups).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
  },
);

it("preserves the selected hashboard and credentials across inventory changes", async () => {
  const slot = create(HashboardSlotSchema, {
    position: 1,
    occupancy: "occupied",
    observedAt: timestampFromDate(new Date()),
    board: { hashboardId: 101n, moduleId: 11n, workerName: "rack-one", workerNameMode: "custom" },
  });
  const { rerender } = render(<HashboardPoolAction groups={observation} deviceIdentifier="ct1" slot={slot} />);
  await openEditor();
  fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "operator" } });
  fireEvent.change(screen.getByLabelText("Password"), { target: { value: "password" } });

  rerender(
    <HashboardPoolAction
      groups={observation}
      deviceIdentifier="ct1"
      slot={create(HashboardSlotSchema, { position: 1, occupancy: "unknown" })}
    />,
  );
  expect(screen.getByLabelText("Username")).toHaveValue("operator");
  expect(screen.getByLabelText("Password")).toHaveValue("password");
  fireEvent.click(screen.getByRole("button", { name: "Continue" }));
  await screen.findByRole("dialog", { name: /^Edit pool/ });

  rerender(
    <HashboardPoolAction
      groups={observation}
      deviceIdentifier="ct1"
      slot={create(HashboardSlotSchema, {
        position: slot.position,
        occupancy: slot.occupancy,
        observedAt: slot.observedAt,
        board: { hashboardId: 102n },
      })}
    />,
  );
  expect(mocks.editor).toHaveBeenLastCalledWith(
    expect.objectContaining({
      boards: expect.objectContaining({ hashboardIds: [101n] }),
    }),
    expect.any(Object),
  );
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  await openEditor();
  expect(screen.getByLabelText("Username")).toHaveValue("");
});

it.each([
  { kind: "module", missing: "miner:start_mining" },
  { kind: "module", missing: "miner:stop_mining" },
  { kind: "hashboard", missing: "miner:start_mining" },
  { kind: "hashboard", missing: "miner:stop_mining" },
] as const)("hides $kind pool assignment without $missing", async ({ kind, missing }) => {
  mocks.permissions = mocks.permissions.filter((permission) => permission !== missing);
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
  expect(mocks.editor).not.toHaveBeenCalled();
});

it.each(["module", "hashboard"] as const)("initializes worker names from the %s action", async (kind) => {
  mocks.permissions.push("miner:read", "miner:update_worker_names");
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  const update = await screen.findByRole("button", {
    name: kind === "module" ? "Update worker names" : "Update worker name",
  });
  await waitFor(() => expect(update).toBeEnabled());
  fireEvent.click(update);
  fireEvent.change(await screen.findByLabelText("Username"), { target: { value: "operator" } });
  fireEvent.change(screen.getByLabelText("Password"), { target: { value: "password" } });
  fireEvent.click(screen.getByRole("button", { name: "Continue" }));
  await screen.findByRole("dialog", { name: "Update worker names" });
  const selection = screen.getByRole("button", { name: "Worker name" });
  if (kind === "module") {
    expect(selection).toHaveTextContent("Select worker name");
    expect(screen.getByRole("button", { name: "Review changes" })).toBeDisabled();
  } else {
    expect(selection).toHaveTextContent("Custom worker name");
    expect(screen.getByLabelText("Custom worker name")).toHaveValue("rack-one");
  }
});

it.each(["module", "hashboard"] as const)("groups %s actions by operator intent", async (kind) => {
  mocks.permissions.push("miner:read", "site:read", "fleet:read", "miner:blink_led", "miner:update_worker_names");
  mocks.options.mockResolvedValue({ canStart: true, canStop: true, unavailableReason: "" });
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  await waitFor(() => expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled());
  const menu = screen.getByTestId(kind === "module" ? "module-11-actions-popover" : "row-actions-menu-popover");
  expect(Array.from(menu.querySelectorAll("button")).map((button) => button.textContent)).toEqual([
    "Stop mining group",
    "Start mining group",
    ...(kind === "hashboard" ? ["View ASIC readings"] : []),
    "Blink LEDs",
    "Stop blinking LEDs",
    "Edit pool configuration",
    kind === "module" ? "Update worker names" : "Update worker name",
  ]);
});

it("keeps known hashboard actions available with stale inventory and group observations", async () => {
  mocks.permissions.push("miner:read", "site:read", "fleet:read", "miner:blink_led", "miner:update_worker_names");
  observe({ supported: true, enabled: true, status: "complete" });
  render(
    <HashboardPoolAction
      groups={observation}
      deviceIdentifier="ct1"
      slot={create(HashboardSlotSchema, {
        position: 1,
        occupancy: "occupied",
        unavailableReason: "Controller offline",
        board: { hashboardId: 101n, installationId: 10n },
      })}
    />,
  );
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  await waitFor(() => expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled());
  for (const name of ["View ASIC readings", "Blink LEDs", "Stop blinking LEDs", "Update worker name"]) {
    expect(screen.getByRole("button", { name })).toBeEnabled();
  }
});

it("hides the hashboard trigger when no board identity is available", () => {
  mocks.permissions.push("miner:read", "site:read", "fleet:read", "miner:blink_led");
  render(
    <HashboardPoolAction
      groups={observation}
      deviceIdentifier="ct1"
      slot={create(HashboardSlotSchema, {
        position: 1,
        occupancy: "empty",
      })}
    />,
  );
  expect(screen.queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();
});

it.each(["module", "hashboard"] as const)(
  "uses list observations for %s menus without controller reads",
  async (kind) => {
    vi.useFakeTimers();
    try {
      const view = await mountAction(kind);
      fireEvent.click(screen.getByRole("button", { name: /Actions for/ }));
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      mocks.groups.mockRejectedValue(new Error("offline"));
      await act(async () => vi.advanceTimersByTimeAsync(120_000));
      expect(mocks.groups).not.toHaveBeenCalled();
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      view.rerender(action(kind, create(MiningGroupObservationSchema, { ...observation, enabled: false })));
      expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
      view.rerender(action(kind));
      const trigger = screen.getByRole("button", { name: /Actions for/ });
      expect(trigger).toHaveAttribute("aria-expanded", "false");
      fireEvent.click(trigger);
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      expect(mocks.groups).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  },
);

it.each(["module", "hashboard"] as const)("checks live mode only after selecting the %s action", async (kind) => {
  await mountAction(kind);
  expect(mocks.groups).not.toHaveBeenCalled();
  mocks.groups.mockResolvedValue({ supported: true, enabled: false, observedAt: timestampFromDate(new Date()) });
  fireEvent.click(screen.getByRole("button", { name: /Actions for/ }));
  fireEvent.click(screen.getByRole("button", { name: /^Edit pool/ }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Enable mining groups");
  expect(mocks.groups).toHaveBeenCalledTimes(1);
  expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
  expect(mocks.editor).not.toHaveBeenCalled();
});
