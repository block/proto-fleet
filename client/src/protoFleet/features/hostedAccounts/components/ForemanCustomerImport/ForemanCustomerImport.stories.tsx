import { useLayoutEffect } from "react";
import { create, toJsonString } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, within } from "storybook/test";

import ForemanCustomerImport from "./ForemanCustomerImport";
import {
  CustomerImportAction,
  CustomerImportPoolState,
  type CustomerImportResult,
  CustomerImportResultSchema,
  ForemanClientType,
  ImportCustomersResponseSchema,
  ListForemanClientsResponseSchema,
  PreviewCustomerImportResponseSchema,
} from "@/protoFleet/api/generated/foremanimport/v1/foremanimport_pb";
import { AccountSchema } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";

const accountA = "11111111-1111-4111-8111-111111111111";
const accountB = "22222222-2222-4222-8222-222222222222";
const accountC = "33333333-3333-4333-8333-333333333333";

const accounts = [
  create(AccountSchema, { accountId: accountA, name: "Sample Customer A", depth: 1 }),
  create(AccountSchema, { accountId: accountB, name: "Sample Customer B", depth: 1 }),
];

const foremanClients = create(ListForemanClientsResponseSchema, {
  clients: [
    { id: "101", name: "Own site", type: ForemanClientType.PRIVATE, minerCount: 4 },
    { id: "102", name: "Sample Customer A", type: ForemanClientType.COLO, minerCount: 6, matchingAccountId: accountA },
    { id: "103", name: "Sample Customer B", type: ForemanClientType.COLO, minerCount: 4, matchingAccountId: accountB },
    { id: "104", name: "Sample Customer C", type: ForemanClientType.COLO, minerCount: 4 },
  ],
});

// The result of the plan that the screen selects by default. Sample Customer C
// is a new client that has no default pool configuration, thus its miners are held.
const importResult = (applied: boolean): CustomerImportResult =>
  create(CustomerImportResultSchema, {
    tagGroups: 3,
    clients: [
      {
        foremanClientId: "101",
        foremanClientName: "Own site",
        action: CustomerImportAction.OWN_MINERS,
        minersInForeman: 4,
        minersUnchanged: 4,
      },
      {
        foremanClientId: "102",
        foremanClientName: "Sample Customer A",
        action: CustomerImportAction.EXISTING_CUSTOMER,
        accountId: accountA,
        accountName: "Sample Customer A",
        minersInForeman: 6,
        minersAllocated: 1,
        minersUnchanged: 5,
        poolState: CustomerImportPoolState.DEFAULT,
      },
      {
        foremanClientId: "103",
        foremanClientName: "Sample Customer B",
        action: CustomerImportAction.EXISTING_CUSTOMER,
        accountId: accountB,
        accountName: "Sample Customer B",
        minersInForeman: 4,
        minersUnchanged: 4,
        poolState: CustomerImportPoolState.DEFAULT,
      },
      {
        foremanClientId: "104",
        foremanClientName: "Sample Customer C",
        action: CustomerImportAction.NEW_CUSTOMER,
        accountId: applied ? accountC : "",
        accountName: "Sample Customer C",
        accountCreated: applied,
        minersInForeman: 4,
        minersHeld: 4,
        poolState: CustomerImportPoolState.NO_DEFAULT,
      },
    ],
  });

// The replies of the server for the three requests of the import.
const replies: Record<string, () => string> = {
  "/ListForemanClients": () => toJsonString(ListForemanClientsResponseSchema, foremanClients),
  "/PreviewCustomerImport": () =>
    toJsonString(
      PreviewCustomerImportResponseSchema,
      create(PreviewCustomerImportResponseSchema, { result: importResult(false) }),
    ),
  "/ImportCustomers": () =>
    toJsonString(ImportCustomersResponseSchema, create(ImportCustomersResponseSchema, { result: importResult(true) })),
};

const meta = {
  title: "Proto Fleet/Clients/Import from Foreman",
  component: ForemanCustomerImport,
  args: {
    accountId: "00000000-0000-4000-8000-000000000000",
    accounts,
    onDismiss: () => undefined,
    onImported: () => undefined,
  },
  decorators: [
    (Story) => {
      useLayoutEffect(() => {
        const previousFetch = window.fetch;
        window.fetch = async (input, init) => {
          const url = input instanceof Request ? input.url : String(input);
          const reply = Object.entries(replies).find(([suffix]) => url.endsWith(suffix));
          if (reply) {
            return new Response(reply[1](), { headers: { "Content-Type": "application/json" } });
          }
          return previousFetch(input, init);
        };
        return () => {
          window.fetch = previousFetch;
        };
      }, []);
      return <Story />;
    },
  ],
} satisfies Meta<typeof ForemanCustomerImport>;
export default meta;
type Story = StoryObj<typeof meta>;

const toTargets = async (canvasElement: HTMLElement) => {
  const body = within(canvasElement.ownerDocument.body);
  await userEvent.type(await body.findByLabelText("Foreman API key"), "story-key");
  await userEvent.click(body.getByRole("button", { name: "Continue" }));
  await expect(await body.findAllByTestId("foreman-import-client")).toHaveLength(4);
  return body;
};

const toPreview = async (canvasElement: HTMLElement) => {
  const body = await toTargets(canvasElement);
  await userEvent.click(body.getByRole("button", { name: "Preview" }));
  await expect(await body.findAllByTestId("foreman-import-client-result")).toHaveLength(4);
  return body;
};

export const ApiKey: Story = {};

export const Targets: Story = {
  play: async ({ canvasElement }) => {
    await toTargets(canvasElement);
  },
};

export const Preview: Story = {
  play: async ({ canvasElement }) => {
    const body = await toPreview(canvasElement);
    await expect(body.getByRole("button", { name: "Import" })).toBeEnabled();
  },
};

export const Result: Story = {
  play: async ({ canvasElement }) => {
    const body = await toPreview(canvasElement);
    await userEvent.click(body.getByRole("button", { name: "Import" }));
    await expect(await body.findByRole("button", { name: "Done" })).toBeEnabled();
  },
};
