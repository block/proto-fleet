import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";

import RulesSection from "./RulesSection";
import { containersClient, fleetManagementClient } from "@/protoFleet/api/clients";
import { ContainerSchema, ListContainersResponseSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { ListMinerStateSnapshotsResponseSchema } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { AlertsContext } from "@/protoFleet/features/alerts/api/AlertsContext";
import type { UseAlertsResult } from "@/protoFleet/features/alerts/api/useAlerts";
import type { Rule, RuleScope } from "@/protoFleet/features/alerts/types";
import { useFleetStore } from "@/protoFleet/store";

const containers = [
  create(ContainerSchema, { deviceIdentifier: "ct1-north-a", name: "North A", site: { id: 1n, label: "North" } }),
  create(ContainerSchema, { deviceIdentifier: "ct1-north-b", name: "North B", site: { id: 1n, label: "North" } }),
  create(ContainerSchema, { deviceIdentifier: "ct1-spare", name: "Container SN-0042" }),
];

const offlineRule = (name: string, scope?: Partial<RuleScope>): Rule => ({
  id: name,
  organization_id: "1",
  name,
  template: "offline",
  group: "custom",
  severity: "warning",
  summary: "Device is offline for at least 30 minutes.",
  description: "",
  duration_seconds: 1800,
  enabled: true,
  origin: "user",
  config: {
    name,
    duration_seconds: 1800,
    offline: {},
    scope: scope && {
      site_ids: [],
      device_ids: [],
      building_ids: [],
      rack_ids: [],
      group_ids: [],
      all_sites: false,
      ...scope,
    },
  },
  routing: { mode: "default", channel_ids: [] },
});

const rules = [
  offlineRule("All devices offline"),
  offlineRule("North site offline", { site_ids: ["1"] }),
  offlineRule("North A offline", { device_ids: ["ct1-north-a"] }),
  offlineRule("Critical devices offline", { device_ids: ["rig-1", "rig-2", "ct1-north-b"] }),
];

const edit = async (name: string) => {
  const page = within(document.body);
  const row = (await page.findByText(name)).closest("tr");
  if (!row) throw new Error(`No rule named ${name}`);
  await userEvent.click(within(row).getByTestId("list-actions-trigger"));
  await userEvent.click(await page.findByText("Edit"));
};

const meta = {
  title: "Proto Fleet/Alerts/Rules",
  component: RulesSection,
  decorators: [
    (Story) => (
      <AlertsContext.Provider value={{ rules, maintenanceWindows: [] } as unknown as UseAlertsResult}>
        <div className="p-6">
          <Story />
        </div>
      </AlertsContext.Provider>
    ),
  ],
  beforeEach: () => {
    const { permissions, setPermissions } = useFleetStore.getState().auth;
    setPermissions(["alert:manage", "site:read", "fleet:read", "miner:read", "rack:read"]);
    spyOn(containersClient, "listContainers").mockResolvedValue(create(ListContainersResponseSchema, { containers }));
    spyOn(fleetManagementClient, "listMinerStateSnapshots").mockResolvedValue(
      create(ListMinerStateSnapshotsResponseSchema),
    );
    return () => setPermissions(permissions);
  },
} satisfies Meta<typeof RulesSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Scopes: Story = {};

export const EditContainerRule: Story = { play: () => edit("North A offline") };

export const SelectContainers: Story = {
  play: async () => {
    await edit("North A offline");
    await userEvent.click(await within(document.body).findByRole("button", { name: /^Containers / }));
  },
};

// The miner list has no containers, so this site reports no miners.
export const EditSiteWithOnlyContainers: Story = { play: () => edit("North site offline") };
