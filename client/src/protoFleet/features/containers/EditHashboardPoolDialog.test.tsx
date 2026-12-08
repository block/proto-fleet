import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import HashboardPoolAction from "./HashboardPoolAction";
import MiningActionsMenu from "./MiningActionsMenu";
import {
  EntityKind,
  HashboardSlotSchema,
  InventoryItemSchema,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import {
  type GetStateResponse,
  GetStateResponseSchema,
} from "@/protoFleet/api/generated/mininggroups/v1/mininggroups_pb";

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
beforeEach(() => {
  vi.spyOn(Math, "random").mockReturnValue(0.5);
  vi.clearAllMocks();
  mocks.permissions = ["miner:update_pools", "pool:read", "miner:start_mining", "miner:stop_mining"];
  mocks.options.mockResolvedValue({ canStart: false, canStop: false, unavailableReason: "" });
  mocks.verify.mockResolvedValue({});
  mocks.editor.mockResolvedValue({ assignments: [], selectedCount: 1n });
  mocks.groups.mockReset().mockResolvedValue({
    supported: true,
    enabled: true,
    observedAt: timestampFromDate(new Date()),
    status: "complete",
  });
});

async function mountAction(kind: "module" | "hashboard") {
  await act(async () => {
    if (kind === "module") {
      render(
        <MiningActionsMenu
          kind="module"
          items={[
            create(InventoryItemSchema, {
              ref: { kind: EntityKind.MODULE, id: 11n },
              name: "Module 11",
              workerNameSummary: "rack-one",
              deviceIdentifier: "ct1",
            }),
          ]}
        />,
      );
    } else {
      render(
        <HashboardPoolAction
          deviceIdentifier="ct1"
          slot={create(HashboardSlotSchema, {
            position: 1,
            occupancy: "occupied",
            observedAt: timestampFromDate(new Date()),
            board: { hashboardId: 101n, workerName: "rack-one", workerNameMode: "custom" },
          })}
        />,
      );
    }
  });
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
    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "operator" } });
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
  mocks.groups.mockResolvedValue({ supported: true, enabled: false });
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  await waitFor(() => expect(mocks.groups).toHaveBeenCalled());
  expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
  await waitFor(() => expect(screen.queryByTestId("pool-readiness-spinner")).not.toBeInTheDocument());
  expect(screen.queryByTestId("mining-pools-icon")).not.toBeInTheDocument();
  expect(screen.queryByText("Log in to update your pool settings")).not.toBeInTheDocument();
  expect(mocks.editor).not.toHaveBeenCalled();
});

it.each(["module", "hashboard"] as const)("hides %s Edit pool on unsupported firmware", async (kind) => {
  mocks.groups.mockResolvedValue({ supported: false, enabled: false });
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  await waitFor(() => expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument());
  expect(mocks.editor).not.toHaveBeenCalled();
});

it.each(["module", "hashboard"] as const)(
  "loads %s mode without an empty trigger and retains it on reopen",
  async (kind) => {
    let finish!: (value: GetStateResponse) => void;
    mocks.groups.mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    await mountAction(kind);
    expect(screen.queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();
    await act(async () => finish(create(GetStateResponseSchema, { supported: true, enabled: true })));
    fireEvent.click(screen.getByRole("button", { name: /Actions for/ }));
    expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: /Actions for/ }));
    mocks.groups.mockReturnValue(new Promise(() => {}));
    fireEvent.click(screen.getByRole("button", { name: /Actions for/ }));
    expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
  },
);

it.each(["module", "hashboard"] as const)("hides %s pool actions after a failed check", async (kind) => {
  mocks.groups.mockRejectedValue(new Error("controller unavailable"));
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  await waitFor(() => expect(screen.queryByTestId("pool-readiness-spinner")).not.toBeInTheDocument());
  expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
  expect(screen.queryByTestId("mining-pools-icon")).not.toBeInTheDocument();
});

it.each(["module", "hashboard"] as const)(
  "keeps %s pool review available while an operation is applying",
  async (kind) => {
    mocks.groups.mockResolvedValue({
      supported: true,
      enabled: true,
      status: "applying",
      observedAt: timestampFromDate(new Date()),
    });
    await mountAction(kind);
    const trigger = screen.queryByRole("button", { name: /Actions for/ });
    if (trigger) fireEvent.click(trigger);
    await waitFor(() => expect(mocks.groups).toHaveBeenCalled());
    expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
  },
);

it("preserves the selected hashboard and credentials across inventory changes", async () => {
  const slot = create(HashboardSlotSchema, {
    position: 1,
    occupancy: "occupied",
    observedAt: timestampFromDate(new Date()),
    board: { hashboardId: 101n, workerName: "rack-one", workerNameMode: "custom" },
  });
  const { rerender } = render(<HashboardPoolAction deviceIdentifier="ct1" slot={slot} />);
  await openEditor();
  fireEvent.change(screen.getByLabelText("Username"), { target: { value: "operator" } });
  fireEvent.change(screen.getByLabelText("Password"), { target: { value: "password" } });

  rerender(
    <HashboardPoolAction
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
  fireEvent.change(screen.getByLabelText("Username"), { target: { value: "operator" } });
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

it.each(["module", "hashboard"] as const)(
  "does not show pending again when a disabled %s pool action refreshes",
  async (kind) => {
    vi.useFakeTimers();
    try {
      mocks.groups.mockResolvedValue({ supported: true, enabled: false });
      await mountAction(kind);
      await act(async () => {
        const trigger = screen.queryByRole("button", { name: /Actions for/ });
        if (trigger) fireEvent.click(trigger);
      });
      expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
      expect(screen.queryByTestId("pool-readiness-spinner")).not.toBeInTheDocument();
      mocks.groups.mockReturnValue(new Promise(() => {}));
      await act(async () => vi.advanceTimersByTime(4000));
      expect(mocks.groups).toHaveBeenCalledTimes(2);
      expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
      expect(screen.queryByTestId("pool-readiness-spinner")).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  },
);

it.each(["module", "hashboard"] as const)(
  "retains %s pool availability during refresh and applies changed state and errors",
  async (kind) => {
    vi.useFakeTimers();
    try {
      const ready = { supported: true, enabled: true, observedAt: timestampFromDate(new Date()), status: "complete" };
      mocks.groups.mockResolvedValue(ready);
      await mountAction(kind);
      await act(async () => {
        const trigger = screen.queryByRole("button", { name: /Actions for/ });
        if (trigger) fireEvent.click(trigger);
      });
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      let finish!: (value: unknown) => void;
      mocks.groups.mockReturnValue(
        new Promise((resolve) => {
          finish = resolve;
        }),
      );
      await act(async () => vi.advanceTimersByTime(4000));
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      expect(screen.queryByTestId("pool-readiness-spinner")).not.toBeInTheDocument();
      await act(async () => finish({ ...ready, status: "applying" }));
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      mocks.groups.mockResolvedValue(ready);
      await act(async () => vi.advanceTimersByTime(4000));
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      for (const changed of [
        { status: "pending" },
        { status: "blocked" },
        { suspended: true },
        { enabled: false },
        { observedAt: timestampFromDate(new Date(Date.now() - 120_000)) },
      ]) {
        mocks.groups.mockResolvedValue({ ...ready, ...changed });
        await act(async () => vi.advanceTimersByTime(4000));
        if ("enabled" in changed) expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
        else expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
        mocks.groups.mockResolvedValue(ready);
        await act(async () => vi.advanceTimersByTime(4000));
        if ("enabled" in changed) {
          const trigger = screen.getByRole("button", { name: /Actions for/ });
          expect(trigger).toHaveAttribute("aria-expanded", "false");
          expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
          await act(async () => fireEvent.click(trigger));
        }
        expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      }
      mocks.groups.mockRejectedValue(new Error("controller unavailable"));
      await act(async () => vi.advanceTimersByTime(4000));
      expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled();
      mocks.groups.mockResolvedValue({ ...ready, supported: false });
      await act(async () => vi.advanceTimersByTime(4000));
      expect(screen.queryByRole("button", { name: /^Edit pool/ })).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  },
);

it.each(["module", "hashboard"] as const)("groups %s actions by operator intent", async (kind) => {
  mocks.permissions.push("miner:read", "site:read", "fleet:read", "miner:blink_led", "miner:update_worker_names");
  mocks.options.mockResolvedValue({ canStart: true, canStop: true, unavailableReason: "" });
  await mountAction(kind);
  const trigger = screen.queryByRole("button", { name: /Actions for/ });
  if (trigger) fireEvent.click(trigger);
  await waitFor(() => expect(screen.getByRole("button", { name: /^Edit pool/ })).toBeEnabled());
  const menu = screen.getByTestId(kind === "module" ? "module-11-actions-popover" : "row-actions-menu-popover");
  expect(Array.from(menu.querySelectorAll("button")).map((button) => button.textContent)).toEqual([
    ...(kind === "module" ? ["Stop mining", "Start mining"] : ["View ASIC readings"]),
    "Blink LEDs",
    "Stop blinking LEDs",
    "Edit pool configuration",
    kind === "module" ? "Update worker names" : "Update worker name",
  ]);
});

it("keeps known hashboard actions available with stale inventory and group observations", async () => {
  mocks.permissions.push("miner:read", "site:read", "fleet:read", "miner:blink_led", "miner:update_worker_names");
  mocks.groups.mockResolvedValue({ supported: true, enabled: true, status: "complete" });
  render(
    <HashboardPoolAction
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
      deviceIdentifier="ct1"
      slot={create(HashboardSlotSchema, {
        position: 1,
        occupancy: "empty",
      })}
    />,
  );
  expect(screen.queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();
});
