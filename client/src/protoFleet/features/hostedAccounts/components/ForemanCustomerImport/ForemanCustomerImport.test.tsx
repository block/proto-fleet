import { render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";

import ForemanCustomerImport from "./ForemanCustomerImport";
import {
  CustomerImportAction,
  CustomerImportClientResultSchema,
  CustomerImportPoolState,
  CustomerImportResultSchema,
  ForemanClientSchema,
  ForemanClientType,
  ImportCustomersResponseSchema,
  ListForemanClientsResponseSchema,
  PreviewCustomerImportResponseSchema,
} from "@/protoFleet/api/generated/foremanimport/v1/foremanimport_pb";

const api = vi.hoisted(() => ({
  listForemanClients: vi.fn(),
  previewCustomerImport: vi.fn(),
  importCustomers: vi.fn(),
}));

vi.mock("@/protoFleet/api/clients", () => ({ foremanImportClient: api }));
vi.mock("@/protoFleet/api/useRpcErrorReporter", () => ({
  useRpcErrorReporter: () => (error: Error, options: { onError?: (message: string) => void }) =>
    options.onError?.(error.message),
}));

const foremanClients = create(ListForemanClientsResponseSchema, {
  clients: [
    create(ForemanClientSchema, { id: "1", name: "Own fleet", type: ForemanClientType.PRIVATE, minerCount: 3 }),
    create(ForemanClientSchema, { id: "2", name: "Acme", type: ForemanClientType.COLO, minerCount: 5 }),
  ],
});

const resultWith = (
  minersAllocated: number,
  minersNotInFleet: number,
  pools: { poolState?: CustomerImportPoolState; minersHeld?: number } = {},
) =>
  create(CustomerImportResultSchema, {
    tagGroups: 2,
    clients: [
      create(CustomerImportClientResultSchema, {
        foremanClientId: "2",
        foremanClientName: "Acme",
        action: CustomerImportAction.NEW_CUSTOMER,
        accountName: "Acme",
        accountCreated: true,
        minersInForeman: 5,
        minersAllocated,
        minersNotInFleet,
        ...pools,
      }),
    ],
  });

const renderImport = () => {
  const onDismiss = vi.fn();
  const onImported = vi.fn();
  render(<ForemanCustomerImport accountId="host" accounts={[]} onDismiss={onDismiss} onImported={onImported} />);
  return { onDismiss, onImported };
};

const enterKey = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.type(screen.getByLabelText("Foreman API key"), "secret-key");
  await user.click(screen.getByRole("button", { name: "Continue" }));
  await screen.findByText("Acme");
};

describe("ForemanCustomerImport", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.listForemanClients.mockResolvedValue(foremanClients);
    api.previewCustomerImport.mockResolvedValue(
      create(PreviewCustomerImportResponseSchema, { result: resultWith(4, 1) }),
    );
    api.importCustomers.mockResolvedValue(create(ImportCustomersResponseSchema, { result: resultWith(4, 1) }));
  });

  it("lists the Foreman clients of the API key", async () => {
    const user = userEvent.setup();
    renderImport();

    await enterKey(user);

    expect(api.listForemanClients).toHaveBeenCalledWith(
      expect.objectContaining({ apiKey: "secret-key", accountId: "host" }),
    );
    expect(screen.getAllByTestId("foreman-import-client")).toHaveLength(2);
    expect(screen.getByText(/Hosting customer · 5 miners/)).toBeInTheDocument();
    expect(screen.getByText(/Private · 3 miners/)).toBeInTheDocument();
  });

  it("shows a preview and changes nothing before the user selects Import", async () => {
    const user = userEvent.setup();
    const { onImported } = renderImport();
    await enterKey(user);

    await user.click(screen.getByRole("button", { name: "Preview" }));

    expect(await screen.findByText("Acme → Acme (new client)")).toBeInTheDocument();
    expect(screen.getByText(/4 miners to allocate/)).toBeInTheDocument();
    expect(screen.getByText("1 miner is not paired in Fleet.")).toBeInTheDocument();
    const plan = api.previewCustomerImport.mock.calls[0][0].plan;
    expect(plan.apiKey).toBe("secret-key");
    expect(plan.importTags).toBe(true);
    expect(
      plan.mappings.map((m: { foremanClientId: string; action: CustomerImportAction }) => [
        m.foremanClientId,
        m.action,
      ]),
    ).toEqual([
      ["1", CustomerImportAction.OWN_MINERS],
      ["2", CustomerImportAction.NEW_CUSTOMER],
    ]);
    expect(api.importCustomers).not.toHaveBeenCalled();
    expect(onImported).not.toHaveBeenCalled();
  });

  it("imports the plan of the preview and shows the result", async () => {
    const user = userEvent.setup();
    const { onDismiss, onImported } = renderImport();
    await enterKey(user);
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByText("Acme → Acme (new client)");

    await user.click(screen.getByRole("button", { name: "Import" }));

    expect(await screen.findByText("Acme → Acme (new)")).toBeInTheDocument();
    expect(screen.getByText(/4 miners allocated/)).toBeInTheDocument();
    expect(screen.getByTestId("foreman-import-tags")).toHaveTextContent("The import created 2 groups from tags.");
    expect(api.importCustomers.mock.calls[0][0].plan).toEqual(api.previewCustomerImport.mock.calls[0][0].plan);
    expect(onImported).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it("holds the miners of a client that has no default pool configuration", async () => {
    const user = userEvent.setup();
    const held = resultWith(0, 1, { poolState: CustomerImportPoolState.NO_DEFAULT, minersHeld: 4 });
    api.previewCustomerImport.mockResolvedValue(create(PreviewCustomerImportResponseSchema, { result: held }));
    renderImport();
    await enterKey(user);

    await user.click(screen.getByRole("button", { name: "Preview" }));

    expect(await screen.findByTestId("foreman-import-pools")).toHaveTextContent(
      "4 miners are held because this client has no default pool configuration.",
    );
    expect(screen.getByTestId("foreman-import-held")).toHaveTextContent(
      "A member of the team of each client must add a pool configuration. Then do the import again",
    );
    expect(api.previewCustomerImport.mock.calls[0][0].plan.allowPoolRemoval).toBe(false);
  });

  it("sends the selection of the user to allocate miners without a pool configuration", async () => {
    const user = userEvent.setup();
    const removed = resultWith(4, 1, { poolState: CustomerImportPoolState.NO_DEFAULT });
    api.previewCustomerImport.mockResolvedValue(create(PreviewCustomerImportResponseSchema, { result: removed }));
    renderImport();
    await enterKey(user);

    await user.click(
      screen.getByRole("checkbox", { name: "Allocate miners to clients that have no default pool configuration" }),
    );
    await user.click(screen.getByRole("button", { name: "Preview" }));

    expect(await screen.findByTestId("foreman-import-pools")).toHaveTextContent(
      "Fleet removes the pools from the allocated miners because this client has no default pool configuration.",
    );
    expect(screen.queryByTestId("foreman-import-held")).not.toBeInTheDocument();
    expect(api.previewCustomerImport.mock.calls[0][0].plan.allowPoolRemoval).toBe(true);
  });

  it("shows the error and stays on the step when Foreman rejects the API key", async () => {
    const user = userEvent.setup();
    api.listForemanClients.mockRejectedValue(new Error("invalid Foreman API credentials"));
    renderImport();

    await user.type(screen.getByLabelText("Foreman API key"), "bad-key");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("invalid Foreman API credentials"));
    expect(screen.getByLabelText("Foreman API key")).toBeInTheDocument();
  });
});
