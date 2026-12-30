import { MemoryRouter } from "react-router-dom";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampDate, TimestampSchema } from "@bufbuild/protobuf/wkt";
import { type Client, Code, ConnectError } from "@connectrpc/connect";
import userEvent from "@testing-library/user-event";
import { PoolAssignmentsContext } from "./assignmentContext";
import { trackPoolOperation, usePoolAssignmentProgress } from "./assignmentProgress";
import { BoardPoolConfigurationCell } from "./BoardPoolConfigurationCell";
import { OperationResults } from "./OperationResults";
import { PoolAssignmentFeedback } from "./PoolAssignmentFeedback";
import { PoolConfigurationCell } from "./PoolConfigurationCell";
import { PoolStatus } from "./PoolStatus";
import {
  CheckConfigurationResponseSchema,
  ConfigurationSchema,
  EquipmentAssignmentSchema,
  GetAssignmentsResponseSchema,
  GetOperationResponseSchema,
  type PoolConfigurationService,
  ReviewedEquipmentSchema,
} from "@/protoFleet/api/generated/poolconfigurations/v1/poolconfigurations_pb";

const mocks = vi.hoisted(() => ({
  getAssignments: vi.fn(),
  getOperation: vi.fn(),
  checkConfiguration: vi.fn(),
  readDevicePools: vi.fn(),
  reviewRetry: vi.fn(),
  accountId: "",
  read: true,
  manage: true,
}));
vi.mock("./api", () => ({
  usePoolConfigurationClient: () => ({ client: mocks, accountId: mocks.accountId, readOnly: false }),
  usePoolConfigurationPermissions: () => ({ read: mocks.read, change: true, manage: mocks.manage }),
}));
beforeEach(() => {
  vi.clearAllMocks();
  mocks.accountId = "";
  mocks.read = true;
  mocks.manage = true;
  usePoolAssignmentProgress.setState({ jobs: [], detailsJobId: undefined, detailsSelection: undefined });
});
const operation = (state: string, resultCode: string) =>
  create(GetOperationResponseSchema, {
    configurationId: "config",
    configurationName: "default 2",
    operationId: "operation",
    targets: [{ kind: "device", targetId: 38n, state, resultCode, label: "02:42:11:0F:91:B3" }],
  });
const show = () => render(<OperationResults operationId="operation" onOperationChange={vi.fn()} onDismiss={vi.fn()} />);
it.each([
  ["miner", true],
  ["module", true],
  ["hashboard", true],
  ["miner", false],
  ["module", false],
  ["hashboard", false],
] as const)(
  "explains an out-of-scope %s with read permission %s without claiming it has no pools",
  async (kind, readable) => {
    mocks.read = readable;
    mocks.getAssignments.mockResolvedValue(create(GetAssignmentsResponseSchema));
    render(
      <>
        <PoolAssignmentsContext.Provider
          value={{
            byIdentifier: new Map(),
            byId: new Map(),
            boards: [],
            readable,
            loading: false,
            error: null,
            refresh: vi.fn(),
          }}
        >
          {kind === "miner" ? (
            <PoolConfigurationCell deviceId={38n} />
          ) : kind === "module" ? (
            <BoardPoolConfigurationCell moduleId={10n} />
          ) : (
            <BoardPoolConfigurationCell hashboardId={11n} />
          )}
        </PoolAssignmentsContext.Provider>
        <PoolAssignmentFeedback />
      </>,
    );
    await userEvent.setup().click(screen.getByRole("button", { name: "Unavailable" }));
    await waitFor(() =>
      expect(screen.getByText(/You don’t have access to view this hardware’s pool configuration/)).toBeVisible(),
    );
    expect(screen.queryByText(/No saved pool configuration is assigned/)).not.toBeInTheDocument();
    expect(mocks.readDevicePools).not.toHaveBeenCalled();
    if (!readable) expect(mocks.getAssignments).not.toHaveBeenCalled();
  },
);

it("keeps assignment lookup failures separate from allocation access", async () => {
  mocks.getAssignments.mockRejectedValue(new ConnectError("offline", Code.Unavailable));
  usePoolAssignmentProgress.setState({ detailsSelection: { accountId: "", deviceIds: [38n] } });
  render(<PoolAssignmentFeedback />);
  expect(
    await screen.findByText("Fleet could not load the update status. The update may still be running."),
  ).toBeVisible();
  expect(
    screen.queryByText(/You don’t have access to view this hardware’s pool configuration/),
  ).not.toBeInTheDocument();
});

it("explains denied assignment access without implying an update failed", async () => {
  mocks.getAssignments.mockRejectedValue(new ConnectError("denied", Code.PermissionDenied));
  usePoolAssignmentProgress.setState({ detailsSelection: { accountId: "", deviceIds: [38n] } });
  render(<PoolAssignmentFeedback />);
  expect(await screen.findByText(/You don’t have access to view this hardware’s pool configuration/)).toBeVisible();
  expect(screen.queryByText(/The update may still be running/)).not.toBeInTheDocument();
});

it("explains uncertainty without offering a blind retry", async () => {
  mocks.getOperation.mockResolvedValue(operation("failed", "write_uncertain"));
  show();
  expect((await screen.findByText("default 2", { exact: true })).parentElement).toHaveTextContent(
    "Configuration: default 2",
  );
  expect(screen.getByText("Not verified")).toBeVisible();
  expect(screen.getByText("Fleet couldn’t confirm that an earlier device update finished.")).toBeVisible();
  expect(
    screen.getByText(
      "Fleet cannot confirm that an earlier command finished. Contact an administrator to recover the operation before another pool change.",
    ),
  ).toBeVisible();
  expect(screen.getByRole("button", { name: "Reapply" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Check configuration" })).toBeVisible();
});
it("shows the concrete failure reason with Retry", async () => {
  mocks.getOperation.mockResolvedValue(operation("failed", "unavailable"));
  show();
  await waitFor(() =>
    expect(screen.getByText("Fleet could not access the equipment to apply this configuration.")).toBeVisible(),
  );
  expect(screen.getByRole("button", { name: "Retry" })).toBeVisible();
});
it("reads actual settings to show differences and never submits a mutation", async () => {
  mocks.getOperation.mockResolvedValue(operation("different", "settings_differ"));
  mocks.checkConfiguration.mockResolvedValue(
    create(CheckConfigurationResponseSchema, {
      state: "different",
      resultCode: "settings_differ",
      expected: [{ url: "stratum+tcp://expected", username: "expected.worker" }],
      reported: [{ url: "stratum+tcp://actual", username: "actual.worker" }],
    }),
  );
  const user = userEvent.setup();
  show();
  await user.click(await screen.findByRole("button", { name: "Check configuration" }));
  expect(await screen.findByRole("table", { name: "Primary pool settings" })).toBeVisible();
  expect(screen.getByRole("cell", { name: /stratum\+tcp:\/\/actual/ })).toBeVisible();
  expect(mocks.checkConfiguration).toHaveBeenCalledWith(
    expect.objectContaining({ configurationId: "config", target: { kind: "device", targetId: 38n } }),
    expect.anything(),
  );
  expect(mocks.reviewRetry).not.toHaveBeenCalled();
});
it("keeps a failed status read separate from a failed device update", async () => {
  mocks.getOperation.mockRejectedValue(new Error("network unavailable"));
  show();
  await waitFor(() =>
    expect(screen.getByText("Fleet could not load the update status. The update may still be running.")).toBeVisible(),
  );
  expect(screen.getByRole("button", { name: "Refresh status" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
});
it("refreshes an accepted operation with unavailable progress without offering a local resubmit", async () => {
  mocks.getOperation.mockRejectedValue(new ConnectError("temporarily missing", Code.NotFound));
  await trackPoolOperation(
    mocks as unknown as Client<typeof PoolConfigurationService>,
    "",
    create(ConfigurationSchema, { name: "default 2", configurationId: "config" }),
    "operation",
    [create(ReviewedEquipmentSchema, { kind: "device", targetId: 38n })],
  );
  const job = usePoolAssignmentProgress.getState().jobs[0];
  expect(job.phase).toBe("unknown");
  usePoolAssignmentProgress.setState({ detailsJobId: job.id });
  render(<PoolAssignmentFeedback />);
  await waitFor(() =>
    expect(screen.getByText("Fleet could not load the update status. The update may still be running.")).toBeVisible(),
  );
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  mocks.getOperation.mockResolvedValue(operation("verified", ""));
  await userEvent.setup().click(screen.getByRole("button", { name: "Refresh status" }));
  expect(await screen.findByText("Verified")).toBeVisible();
  expect(mocks.getOperation).toHaveBeenLastCalledWith({ accountId: "", operationId: "operation" }, expect.anything());
  expect(mocks.reviewRetry).not.toHaveBeenCalled();
});

it("keeps problem details open when a table refresh removes its row", async () => {
  const a = create(EquipmentAssignmentSchema, {
    deviceId: 38n,
    deviceIdentifier: "miner-a",
    configurationId: "config",
    name: "default 2",
    operationId: "operation",
    state: "failed",
    resultCode: "unavailable",
  });
  mocks.getAssignments.mockResolvedValue(create(GetAssignmentsResponseSchema, { assignments: [a] }));
  mocks.getOperation.mockResolvedValue(operation("failed", "unavailable"));
  const host = <PoolAssignmentFeedback />;
  const view = render(
    <>
      <PoolAssignmentsContext.Provider
        value={{
          byIdentifier: new Map([["miner-a", a]]),
          byId: new Map([["38", a]]),
          readable: true,
          loadedAt: 3000,
          loading: false,
          error: null,
          refresh: vi.fn(),
        }}
      >
        <PoolConfigurationCell deviceIdentifier="miner-a" />
      </PoolAssignmentsContext.Provider>
      {host}
    </>,
  );
  await userEvent.setup().click(screen.getByRole("button", { name: "Not verified" }));
  await waitFor(() =>
    expect(screen.getByText("Fleet could not access the equipment to apply this configuration.")).toBeVisible(),
  );
  view.rerender(
    <>
      {null}
      {host}
    </>,
  );
  await waitFor(() => expect(screen.getByRole("dialog", { name: "Pool configuration" })).toBeVisible());
  await waitFor(() => expect(screen.getByRole("button", { name: "Retry" })).toBeVisible());
});

it("shows a known mismatch separately from a blocked reapply", async () => {
  mocks.getOperation.mockResolvedValue(operation("different", "write_uncertain"));
  mocks.checkConfiguration.mockResolvedValue(
    create(CheckConfigurationResponseSchema, {
      state: "different",
      resultCode: "write_uncertain",
      readbackAvailable: true,
      expected: [{ url: "stratum+tcp://expected", username: "wanted" }],
      reported: [{ url: "stratum+tcp://actual", username: "actual" }],
    }),
  );
  show();
  await userEvent.setup().click(await screen.findByRole("button", { name: "Check configuration" }));
  expect(await screen.findByRole("table", { name: "Primary pool settings" })).toBeVisible();
  expect(screen.getByRole("heading", { name: "Settings differ" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Reapply" })).toBeDisabled();
  expect(screen.queryByText("Not verified")).not.toBeInTheDocument();
});

it.each([
  ["miner", "device_configuration", "Device configuration"],
  ["module", "device_configuration", "Device configuration"],
  ["hashboard", "device_configuration", "Device configuration"],
  ["module", "container_configuration", "Container configuration"],
  ["hashboard", "container_configuration", "Container configuration"],
])("opens reported settings from a %s row with %s", async (kind, state, label) => {
  const board = kind !== "miner";
  const assignment = create(EquipmentAssignmentSchema, {
    deviceId: 38n,
    deviceIdentifier: "miner-a",
    deviceName: "Device Alpha",
    state,
    ...(board ? { installationId: 101n, moduleId: 10n, hashboardId: 11n } : {}),
  });
  mocks.getAssignments.mockResolvedValue(create(GetAssignmentsResponseSchema, { assignments: [assignment] }));
  mocks.readDevicePools.mockResolvedValue({
    readings: [
      {
        target: { kind: board ? "hashboard_installation" : "device", targetId: board ? 101n : 38n },
        reading: create(CheckConfigurationResponseSchema, {
          state,
          readbackAvailable: true,
          reported: [
            { url: "stratum+tcp://primary.example:3333", username: "primary.worker" },
            { url: "stratum+tcp://backup.example:3333", username: "backup.worker", priority: 1 },
          ],
        }),
      },
    ],
  });
  render(
    <>
      <PoolAssignmentsContext.Provider
        value={{
          byIdentifier: new Map([["miner-a", assignment]]),
          byId: new Map([["38", assignment]]),
          boards: board ? [assignment] : [],
          readable: true,
          loading: false,
          error: null,
          refresh: vi.fn(),
        }}
      >
        {kind === "miner" ? (
          <PoolConfigurationCell deviceIdentifier="miner-a" />
        ) : kind === "module" ? (
          <BoardPoolConfigurationCell moduleId={10n} />
        ) : (
          <BoardPoolConfigurationCell hashboardId={11n} />
        )}
      </PoolAssignmentsContext.Provider>
      <PoolAssignmentFeedback />
    </>,
    { wrapper: MemoryRouter },
  );
  const link = screen.getByRole("button", { name: label });
  expect(link).toHaveClass("hover:underline");
  expect(link).not.toHaveClass("underline");
  const user = userEvent.setup();
  await user.click(link);
  const dialog = within(await screen.findByRole("dialog", { name: "Pool configuration" }));
  await waitFor(() => expect(dialog.getByText("primary.worker")).toBeVisible());
  expect(dialog.getByText("stratum+tcp://primary.example:3333")).toBeVisible();
  if (state === "container_configuration")
    expect(
      dialog.getByText(
        "Mining groups are not enabled on this container. These hashboards use the whole container’s pool configuration.",
      ),
    ).toBeVisible();
  expect(dialog.queryByText("Details")).not.toBeInTheDocument();
  expect(dialog.getByRole("heading", { name: "Backup pool 1" })).toBeVisible();
  expect(dialog.getByText("stratum+tcp://backup.example:3333")).toBeVisible();
  expect(dialog.getByText("backup.worker")).toBeVisible();
  expect(dialog.queryByRole("button", { name: "Save to library" })).not.toBeInTheDocument();
  expect(mocks.readDevicePools).toHaveBeenCalledWith(
    { accountId: "", targets: [{ kind: board ? "hashboard_installation" : "device", targetId: board ? 101n : 38n }] },
    expect.anything(),
  );
  expect(mocks.getOperation).not.toHaveBeenCalled();
  expect(mocks.reviewRetry).not.toHaveBeenCalled();
});

it.each(["tcp://", "ssl://", "datum://", "stratum+tcp://", ""])(
  "shows the pool address for a %s endpoint",
  (scheme) => {
    const endpoint = scheme + "pool.example:3333";
    render(<PoolStatus status="Device configuration" primaryPoolUrl={endpoint} onDetails={vi.fn()} />);
    expect(screen.getByRole("button", { name: "pool.example:3333" })).toHaveAttribute("title", endpoint);
  },
);

it("blocks saving an incomplete URL from both device readings and manual checks", async () => {
  mocks.accountId = "client";
  const assignment = create(EquipmentAssignmentSchema, { deviceId: 38n });
  const reading = (username: string) =>
    create(CheckConfigurationResponseSchema, {
      state: "device_configuration",
      readbackAvailable: true,
      reportedUrlRedacted: true,
      reported: [
        { url: "stratum+tcp://primary.example", username: "primary" },
        { url: "stratum+tcp://backup.example", username },
      ],
    });
  mocks.readDevicePools.mockResolvedValue({
    readings: [{ target: { kind: "device", targetId: 38n }, reading: reading("batch.worker") }],
  });
  mocks.checkConfiguration.mockResolvedValue(reading("manual.worker"));
  render(<OperationResults assignments={[assignment]} onOperationChange={vi.fn()} onDismiss={vi.fn()} />);
  expect(await screen.findByText("batch.worker")).toBeVisible();
  expect(screen.getByText(/Fleet hid part of a pool URL/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Save to library" })).toBeDisabled();
  await userEvent.setup().click(screen.getByRole("button", { name: "Check again" }));
  expect(await screen.findByText("manual.worker")).toBeVisible();
  await waitFor(() => expect(screen.getByRole("button", { name: "Check again" })).toBeEnabled());
  expect(screen.getByRole("button", { name: "Save to library" })).toBeDisabled();
});

it("requires client library permission and copies only the selected board's pool settings", async () => {
  mocks.accountId = "client";
  mocks.manage = false;
  const assignments = [101n, 102n].map((installationId) =>
    create(EquipmentAssignmentSchema, { deviceId: 5n, installationId, deviceName: `Board ${installationId}` }),
  );
  mocks.readDevicePools.mockResolvedValue({
    readings: assignments.map(({ installationId }) => ({
      target: { kind: "hashboard_installation", targetId: installationId },
      reading: create(CheckConfigurationResponseSchema, {
        state: "device_configuration",
        readbackAvailable: true,
        unsupportedPoolSettings: installationId === 101n,
        reportedUrlRedacted: installationId === 101n,
        reported: [{ url: "stratum+tcp://pool.example", username: `client.${installationId}` }],
      }),
    })),
  });
  const results = (unavailable = false) => (
    <OperationResults
      unavailable={unavailable}
      assignments={assignments}
      onOperationChange={vi.fn()}
      onDismiss={vi.fn()}
    />
  );
  const view = render(results());
  expect(await screen.findByText("client.102")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Save to library" })).not.toBeInTheDocument();
  expect(screen.queryByText(/cannot save disabled pools/)).not.toBeInTheDocument();
  expect(screen.queryByText(/Fleet hid part/)).not.toBeInTheDocument();
  mocks.manage = true;
  view.rerender(results());
  const unsupported = within(screen.getByRole("region", { name: "Board 101" }));
  expect(unsupported.getByText("client.101")).toBeVisible();
  expect(unsupported.getByText(/cannot save disabled pools, share weights/)).toBeVisible();
  expect(unsupported.getByRole("button", { name: "Save to library" })).toBeDisabled();
  const board = within(screen.getByRole("region", { name: "Board 102" }));
  const user = userEvent.setup();
  await user.click(board.getByRole("button", { name: "Save to library" }));
  expect(screen.getByLabelText("Username")).toHaveValue("client.102");
  expect(screen.getByLabelText("Pool password (optional)")).toHaveValue("");
  expect(screen.getByText(/default for future allocations/)).toBeVisible();
  await user.type(screen.getByLabelText("Name"), "My copy");
  view.rerender(results(true));
  expect(screen.getByRole("alert")).toHaveTextContent(/could not refresh the assignment/);
  expect(screen.getByLabelText("Name")).toHaveValue("My copy");
  expect(screen.getByRole("button", { name: "Save configuration" })).toBeDisabled();
  view.rerender(results());
  expect(screen.getByRole("button", { name: "Save configuration" })).toBeEnabled();
  expect(screen.getByLabelText("Name")).toHaveValue("My copy");
  await user.click(screen.getByRole("button", { name: "Cancel" }));
  expect(await screen.findByText("client.101")).toBeVisible();
});

it("shows each board only under its current assignment's operation", async () => {
  const earlier = create(GetOperationResponseSchema, {
    operationId: "module-operation",
    configurationId: "config",
    configurationName: "Original",
    targets: [101n, 102n, 103n, 999n].map((targetId) => ({
      kind: "hashboard_installation",
      targetId,
      label: `Board ${targetId}`,
      state: "verified",
    })),
  });
  const latest = create(GetOperationResponseSchema, {
    operationId: "board-operation",
    configurationId: "replacement",
    configurationName: "Replacement",
    targets: [
      {
        kind: "hashboard_installation",
        targetId: 101n,
        label: "Board 101",
        state: "failed",
        resultCode: "unavailable",
      },
    ],
  });
  mocks.getOperation.mockImplementation(({ operationId }) =>
    Promise.resolve(operationId === earlier.operationId ? earlier : latest),
  );
  const assignments = [101n, 102n, 103n].map((installationId) =>
    create(EquipmentAssignmentSchema, {
      installationId,
      deviceId: 38n,
      moduleId: 10n,
      deviceName: `Board ${installationId}`,
      operationId: installationId === 101n ? latest.operationId : earlier.operationId,
      configurationId: installationId === 101n ? latest.configurationId : earlier.configurationId,
      state: installationId === 101n ? "failed" : "verified",
      resultCode: installationId === 101n ? "unavailable" : "",
    }),
  );
  render(<OperationResults assignments={assignments} onOperationChange={vi.fn()} onDismiss={vi.fn()} />);
  await screen.findByRole("heading", { name: "Not verified" });
  expect(screen.getAllByRole("region", { name: "Board 101" })).toHaveLength(1);
  expect(
    within(screen.getByRole("region", { name: "Board 101" })).getByRole("heading", { name: "Not verified" }),
  ).toBeVisible();
  expect(screen.getAllByRole("heading", { name: "Verified" })).toHaveLength(2);
  expect(screen.queryByRole("region", { name: "Board 999" })).not.toBeInTheDocument();
});

it("preserves all operation targets when viewing explicit history", async () => {
  mocks.getOperation.mockResolvedValue(
    create(GetOperationResponseSchema, {
      operationId: "original",
      configurationId: "config",
      configurationName: "Original",
      targets: [101n, 102n].map((targetId) => ({
        kind: "hashboard_installation",
        targetId,
        label: `Board ${targetId}`,
        state: "verified",
      })),
    }),
  );
  render(
    <OperationResults
      operationId="original"
      assignments={[
        create(EquipmentAssignmentSchema, {
          installationId: 101n,
          configurationId: "new-config",
          operationId: "new-operation",
          state: "failed",
        }),
      ]}
      onOperationChange={vi.fn()}
      onDismiss={vi.fn()}
    />,
  );
  expect(await screen.findAllByRole("heading", { name: "Verified" })).toHaveLength(2);
  expect(screen.getByRole("region", { name: "Board 101" })).toBeVisible();
  expect(screen.getByRole("region", { name: "Board 102" })).toBeVisible();
});

it("invalidates a cached mismatch when the operation is superseded by another update", async () => {
  const initial = operation("different", "settings_differ");
  mocks.getOperation.mockResolvedValue(initial);
  mocks.checkConfiguration.mockResolvedValue(
    create(CheckConfigurationResponseSchema, {
      state: "different",
      resultCode: "settings_differ",
      checkedAt: { seconds: 3n, nanos: 0 },
      reported: [{ url: "stratum+tcp://old.example:3333", username: "old.worker" }],
    }),
  );
  const setIntervalSpy = vi.spyOn(window, "setInterval");
  try {
    show();
    await userEvent.setup().click(await screen.findByRole("button", { name: "Check configuration" }));
    expect(await screen.findByRole("button", { name: "Reapply" })).toBeVisible();
    mocks.getOperation.mockResolvedValue(operation("superseded", "write_uncertain"));
    // Run the 3 s poll now. Fake timers stop the modal animation in jsdom.
    const poll = setIntervalSpy.mock.calls.find(([, ms]) => ms === 3000)?.[0] as () => void;
    act(() => poll());
    await waitFor(() => expect(screen.getByRole("heading", { name: "Replaced by a newer update" })).toBeVisible());
    expect(screen.queryByRole("button", { name: "Reapply" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Check again" })).not.toBeInTheDocument();
    expect(screen.queryByText("old.worker")).not.toBeInTheDocument();
  } finally {
    setIntervalSpy.mockRestore();
  }
});

it("keeps a fresh check over older polls but discards it for newer assignment evidence", async () => {
  mocks.getOperation.mockResolvedValue(operation("failed", "unavailable"));
  const assignment = create(EquipmentAssignmentSchema, {
    deviceId: 38n,
    configurationId: "config",
    operationId: "operation",
    state: "failed",
    resultCode: "unavailable",
    updatedAt: { seconds: 1n, nanos: 0 },
  });
  mocks.checkConfiguration.mockResolvedValue(
    create(CheckConfigurationResponseSchema, {
      state: "verified",
      checkedAt: { seconds: 3n, nanos: 0 },
      reported: [{ url: "stratum+tcp://pool.example:3333", username: "verified.worker" }],
    }),
  );
  const props = { onOperationChange: vi.fn(), onDismiss: vi.fn() };
  const view = render(<OperationResults {...props} assignments={[assignment]} />);
  await userEvent.setup().click(await screen.findByRole("button", { name: "Check configuration" }));
  expect(await screen.findByRole("heading", { name: "Verified" })).toBeVisible();
  view.rerender(
    <OperationResults
      {...props}
      assignments={[
        create(EquipmentAssignmentSchema, {
          ...assignment,
          updatedAt: create(TimestampSchema, { seconds: 2n, nanos: 0 }),
        }),
      ]}
    />,
  );
  expect(screen.getByRole("heading", { name: "Verified" })).toBeVisible();
  view.rerender(
    <OperationResults
      {...props}
      assignments={[
        create(EquipmentAssignmentSchema, {
          ...assignment,
          state: "verified",
          resultCode: "",
          updatedAt: create(TimestampSchema, { seconds: 3n, nanos: 0 }),
        }),
      ]}
    />,
  );
  expect(screen.getByText("verified.worker")).toBeVisible();
  view.rerender(
    <OperationResults
      {...props}
      assignments={[
        create(EquipmentAssignmentSchema, {
          ...assignment,
          updatedAt: create(TimestampSchema, { seconds: 3n, nanos: 1 }),
        }),
      ]}
    />,
  );
  expect(screen.getByRole("heading", { name: "Not verified" })).toBeVisible();
  expect(screen.queryByText("verified.worker")).not.toBeInTheDocument();
});

it("opens verified configs with the current assignment name and latest verification time", async () => {
  const originalVerifiedAt = create(TimestampSchema, { seconds: 1700000000n });
  const lastVerifiedAt = create(TimestampSchema, { seconds: 1700003600n });
  const assignment = create(EquipmentAssignmentSchema, {
    deviceId: 38n,
    deviceIdentifier: "miner-a",
    deviceName: "Device Alpha",
    configurationId: "config",
    name: "Current production",
    operationId: "operation",
    state: "verified",
    updatedAt: lastVerifiedAt,
  });
  const original = operation("verified", "");
  original.targets[0].updatedAt = originalVerifiedAt;
  mocks.getAssignments.mockResolvedValue(create(GetAssignmentsResponseSchema, { assignments: [assignment] }));
  mocks.getOperation.mockResolvedValue(original);
  render(
    <>
      <PoolAssignmentsContext.Provider
        value={{
          byIdentifier: new Map([["miner-a", assignment]]),
          byId: new Map([["38", assignment]]),
          readable: true,
          loading: false,
          error: null,
          refresh: vi.fn(),
        }}
      >
        <PoolConfigurationCell deviceIdentifier="miner-a" />
      </PoolAssignmentsContext.Provider>
      <PoolAssignmentFeedback />
    </>,
    { wrapper: MemoryRouter },
  );
  await userEvent.click(screen.getByRole("button", { name: "Current production" }));
  const dialog = within(await screen.findByRole("dialog", { name: "Pool configuration" }));
  await waitFor(() => expect(dialog.getByRole("heading", { name: "Verified" })).toBeVisible());
  expect(dialog.getByText("Current production").parentElement).toHaveTextContent("Configuration: Current production");
  expect(dialog.getByText("Last verified").nextElementSibling).toHaveTextContent(
    timestampDate(lastVerifiedAt).toLocaleString(),
  );
  expect(dialog.queryByText("default 2", { exact: true })).not.toBeInTheDocument();
  expect(mocks.getAssignments).toHaveBeenCalledWith(
    expect.objectContaining({ deviceIdentifiers: ["miner-a"] }),
    expect.anything(),
  );
  expect(mocks.checkConfiguration).not.toHaveBeenCalled();
  expect(dialog.queryByRole("button", { name: "View miner" })).not.toBeInTheDocument();
  expect(dialog.queryByRole("link", { name: "View container" })).not.toBeInTheDocument();
  expect(dialog.getByRole("button", { name: "Check configuration" })).toBeVisible();
});

it("updates Last verified after a successful configuration check", async () => {
  const result = operation("verified", "");
  result.targets[0].updatedAt = create(TimestampSchema, { seconds: 1700000000n });
  const checkedAt = create(TimestampSchema, { seconds: 1700007200n });
  mocks.getOperation.mockResolvedValue(result);
  mocks.checkConfiguration.mockResolvedValue(
    create(CheckConfigurationResponseSchema, { state: "verified", checkedAt }),
  );
  show();
  await userEvent.click(await screen.findByRole("button", { name: "Check configuration" }));
  await waitFor(() =>
    expect(screen.getByText("Last verified").nextElementSibling).toHaveTextContent(
      timestampDate(checkedAt).toLocaleString(),
    ),
  );
});

it("keeps Last verified at the earlier success when a newer check reports different settings", async () => {
  const verifiedAt = create(TimestampSchema, { seconds: 1700000000n });
  const checkedAt = create(TimestampSchema, { seconds: 1700007200n });
  const result = operation("verified", "");
  result.targets[0].updatedAt = verifiedAt;
  mocks.getOperation.mockResolvedValue(result);
  mocks.checkConfiguration.mockResolvedValue(
    create(CheckConfigurationResponseSchema, { state: "different", resultCode: "settings_differ", checkedAt }),
  );
  show();
  expect(await screen.findByRole("heading", { name: "Verified" })).toBeVisible();
  await userEvent.click(screen.getByRole("button", { name: "Check configuration" }));
  expect(await screen.findByRole("heading", { name: "Settings differ" })).toBeVisible();
  expect(screen.getByText("Last verified").nextElementSibling).toHaveTextContent(
    timestampDate(verifiedAt).toLocaleString(),
  );
});

it.each([
  ["clear", "completed", "—", "Device pools cleared and Fleet assignment removed."],
  ["unassign", "completed", "Assignment removed", "Fleet assignment removed. Device pool settings were preserved."],
  [
    "clear",
    "failed",
    "Removal failed",
    "Removal failed. The Fleet assignment was kept. Review the device’s settings before trying again.",
  ],
  [
    "clear",
    "uncertain",
    "Removal not confirmed",
    "Fleet has not confirmed removal. Check its result before another pool change.",
  ],
])("shows %s/%s history without reapplying the old configuration", async (kind, state, status, explanation) => {
  mocks.getOperation.mockResolvedValue(create(GetOperationResponseSchema, { ...operation(state, ""), kind }));
  show();
  expect(await screen.findByText(status)).toBeInTheDocument();
  expect(screen.getByText(explanation)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Reapply" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Check configuration" })).not.toBeInTheDocument();
});

it.each([
  ["operator_recovery_required", "Administrator recovery required"],
  ["runtime_pools_remain", "Runtime pools still present"],
  ["clear_verification_unavailable", "Waiting for verification"],
])("explains removal recovery result %s in operation history", async (code, label) => {
  mocks.getOperation.mockResolvedValue(
    create(GetOperationResponseSchema, { ...operation("uncertain", code), kind: "clear" }),
  );
  show();
  expect(await screen.findByRole("heading", { name: label })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Reapply" })).not.toBeInTheDocument();
});

it.each(["pending", "verified"])("shows a whole-container %s operation from selected board rows", async (state) => {
  const assignments = [101n, 102n].map((installationId) =>
    create(EquipmentAssignmentSchema, {
      deviceId: 38n,
      installationId,
      operationId: "operation",
      configurationId: "config",
      name: "default 2",
      state,
    }),
  );
  mocks.getOperation.mockResolvedValue(operation(state, ""));
  render(
    <OperationResults
      assignments={assignments}
      selectedTargets={assignments.map((a) => ({ kind: "hashboard_installation", targetId: a.installationId }))}
      onOperationChange={vi.fn()}
      onDismiss={vi.fn()}
    />,
  );
  expect(await screen.findByRole("heading", { name: state === "verified" ? "Verified" : "Updating…" })).toBeVisible();
  expect(screen.getAllByRole("region")).toHaveLength(1);
  if (state === "verified") {
    mocks.checkConfiguration.mockResolvedValue(create(CheckConfigurationResponseSchema, { state: "verified" }));
    await userEvent.setup().click(screen.getByRole("button", { name: "Check configuration" }));
    expect(mocks.checkConfiguration).toHaveBeenCalledWith(
      expect.objectContaining({ target: { kind: "device", targetId: 38n } }),
      expect.anything(),
    );
  }
});

it("does not display a container operation for a board with a different current operation", async () => {
  mocks.getOperation.mockResolvedValue(operation("verified", ""));
  render(
    <OperationResults
      operationId="operation"
      assignments={[create(EquipmentAssignmentSchema, { deviceId: 38n, installationId: 101n, operationId: "newer" })]}
      selectedTargets={[{ kind: "hashboard_installation", targetId: 101n }]}
      onOperationChange={vi.fn()}
      onDismiss={vi.fn()}
    />,
  );
  await waitFor(() => expect(screen.queryByRole("progressbar")).not.toBeInTheDocument());
  expect(mocks.getOperation).toHaveBeenCalled();
  expect(screen.queryByRole("heading", { name: "Verified" })).not.toBeInTheDocument();
});

it("shows administrator recovery for a whole-container automatic clear selected through a board", async () => {
  const assignment = create(EquipmentAssignmentSchema, {
    deviceId: 38n,
    installationId: 101n,
    operationId: "operation",
    state: "uncertain",
  });
  mocks.getOperation.mockResolvedValue(
    create(GetOperationResponseSchema, {
      ...operation("uncertain", "operator_recovery_required"),
      kind: "clear",
      configurationId: "",
      configurationName: "",
    }),
  );
  render(
    <OperationResults
      assignments={[assignment]}
      selectedTargets={[{ kind: "hashboard_installation", targetId: 101n }]}
      onOperationChange={vi.fn()}
      onDismiss={vi.fn()}
    />,
  );
  expect(await screen.findByRole("heading", { name: "Administrator recovery required" })).toBeVisible();
  expect(screen.getByText(/Contact an administrator to recover this operation/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Check configuration" })).not.toBeInTheDocument();
});

it("explains a retained assignment that can be recovered", async () => {
  mocks.getAssignments.mockResolvedValue(
    create(GetAssignmentsResponseSchema, {
      assignments: [{ deviceId: 38n, configurationId: "config", name: "Retained pools", state: "recoverable" }],
    }),
  );
  usePoolAssignmentProgress.setState({ detailsSelection: { accountId: "", deviceIds: [38n] } });
  render(<PoolAssignmentFeedback />);
  expect(await screen.findByText("Recovery available")).toBeVisible();
  expect(screen.getByText(/Remove assignment.*Keep device settings/)).toBeVisible();
  expect(screen.queryByText(/may still be running/)).not.toBeInTheDocument();
});

it.each([0n, 101n])(
  "shows pending board intent without offering device actions (installation %s)",
  async (installationId) => {
    render(
      <OperationResults
        assignments={[
          create(EquipmentAssignmentSchema, {
            deviceId: 38n,
            hashboardId: 11n,
            installationId,
            configurationId: "config-a",
            name: "Default",
            state: "placement_pending",
          }),
        ]}
        onOperationChange={vi.fn()}
        onDismiss={vi.fn()}
      />,
    );
    await waitFor(() => expect(screen.getByRole("heading", { name: "Assignment pending" })).toBeVisible());
    expect(screen.getByText(/Other mapped boards can be updated/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Check configuration" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
    expect(mocks.checkConfiguration).not.toHaveBeenCalled();
    expect(mocks.readDevicePools).not.toHaveBeenCalled();
  },
);

it("expires an equal-timestamp manual check without offering Retry", async () => {
  mocks.getOperation.mockResolvedValue(operation("verified", ""));
  const assignment = create(EquipmentAssignmentSchema, {
    deviceId: 38n,
    configurationId: "config",
    operationId: "operation",
    state: "verified",
    updatedAt: { seconds: 1n, nanos: 0 },
  });
  mocks.checkConfiguration.mockResolvedValue(
    create(CheckConfigurationResponseSchema, {
      state: "verified",
      checkedAt: { seconds: 3n, nanos: 0 },
      readbackAvailable: true,
    }),
  );
  const props = { onOperationChange: vi.fn(), onDismiss: vi.fn() };
  const view = render(<OperationResults {...props} assignments={[assignment]} />);
  await userEvent.click(await screen.findByRole("button", { name: "Check configuration" }));
  expect(await screen.findByRole("button", { name: "Check again" })).toBeVisible();
  view.rerender(
    <OperationResults
      {...props}
      assignments={[
        create(EquipmentAssignmentSchema, {
          ...assignment,
          state: "applied_unverified",
          resultCode: "check_expired",
          updatedAt: create(TimestampSchema, { seconds: 3n, nanos: 0 }),
        }),
      ]}
    />,
  );
  expect(screen.getByRole("heading", { name: "Not verified" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Check configuration" })).toBeVisible();
});

it("shows unmanaged recovery without claiming that settings match", async () => {
  mocks.readDevicePools.mockResolvedValue({
    readings: [
      {
        target: { kind: "device", targetId: 38n },
        configurationId: "",
        operationId: "",
        reading: create(CheckConfigurationResponseSchema, {
          state: "device_configuration",
          resultCode: "write_uncertain",
          readbackAvailable: true,
          reported: [{ url: "stratum+tcp://pool.example", username: "worker" }],
        }),
      },
    ],
  });
  render(
    <OperationResults
      assignments={[create(EquipmentAssignmentSchema, { deviceId: 38n })]}
      onOperationChange={vi.fn()}
      onDismiss={vi.fn()}
    />,
  );
  expect(await screen.findByText("Pool changes blocked")).toBeVisible();
  expect(screen.queryByText(/The reported settings match/)).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Reapply" })).toBeDisabled();
});
