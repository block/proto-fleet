import { type ReactNode, useState } from "react";
import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";

import RulesSection from "./RulesSection";
import { containersClient, fleetManagementClient } from "@/protoFleet/api/clients";
import { ContainerSchema, ListContainersResponseSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { ListMinerStateSnapshotsResponseSchema } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { AlertsContext } from "@/protoFleet/features/alerts/api/AlertsContext";
import type { UseAlertsResult } from "@/protoFleet/features/alerts/api/useAlerts";
import type { Rule, RuleConfig, RuleScope } from "@/protoFleet/features/alerts/types";
import { useFleetStore } from "@/protoFleet/store";

const containers = [
  create(ContainerSchema, { deviceIdentifier: "ct1-north-a", name: "North A", site: { id: 1n, label: "North" } }),
  create(ContainerSchema, { deviceIdentifier: "ct1-north-b", name: "North B", site: { id: 1n, label: "North" } }),
  create(ContainerSchema, { deviceIdentifier: "ct1-spare", name: "Container SN-0042" }),
];
const miners = [
  { deviceIdentifier: "rig-1", name: "Rig 1" },
  { deviceIdentifier: "rig-2", name: "Rig 2" },
];

const userRule = (config: RuleConfig): Rule => {
  const minutes = config.duration_seconds / 60;
  return {
    id: config.name,
    organization_id: "1",
    name: config.name,
    template: config.hashrate ? "hashrate" : "offline",
    group: "custom",
    severity: "warning",
    summary: config.hashrate
      ? `Device hashrate is below its threshold for at least ${minutes} minutes.`
      : `Device is offline for at least ${minutes} minutes.`,
    description: "",
    duration_seconds: config.duration_seconds,
    enabled: true,
    origin: "user",
    config,
    routing: { mode: "default", channel_ids: [] },
  };
};

const scopeOf = (scope: Partial<RuleScope>): RuleScope => ({
  site_ids: [],
  device_ids: [],
  building_ids: [],
  rack_ids: [],
  group_ids: [],
  all_sites: false,
  ...scope,
});

const offline = { duration_seconds: 1800, offline: {} };
const storedRules = [
  userRule({ ...offline, name: "All devices offline" }),
  userRule({ ...offline, name: "North site offline", scope: scopeOf({ site_ids: ["1"] }) }),
  userRule({ ...offline, name: "North A offline", scope: scopeOf({ device_ids: ["ct1-north-a"] }) }),
  userRule({
    ...offline,
    name: "Critical devices offline",
    scope: scopeOf({ device_ids: ["rig-1", "rig-2", "ct1-north-b"] }),
  }),
  userRule({
    name: "North A hashrate",
    duration_seconds: 1200,
    hashrate: { mode: "pct_expected", value: 75 },
    scope: scopeOf({ device_ids: ["ct1-north-a"] }),
  }),
];

const notInStory = async () => {
  throw new Error("This story has no server for the action");
};

// Keeps the rules in memory, so a save in the editor shows in the table.
const AlertsFixture = ({ children }: { children: ReactNode }) => {
  const [rules, setRules] = useState(storedRules);
  const alerts: UseAlertsResult = {
    rules,
    maintenanceWindows: [],
    loading: false,
    refresh: async () => {},
    createRule: async (config) => {
      const created = userRule(config);
      setRules((current) => [...current, created]);
      return created;
    },
    updateRule: async (id, config) => {
      const updated = { ...userRule(config), id };
      setRules((current) => current.map((rule) => (rule.id === id ? updated : rule)));
      return updated;
    },
    pauseRule: notInStory,
    resumeRule: notInStory,
    removeRule: notInStory,
    setRuleRouting: notInStory,
    createMaintenanceWindow: notInStory,
    updateMaintenanceWindow: notInStory,
    removeMaintenanceWindow: notInStory,
  };
  return <AlertsContext.Provider value={alerts}>{children}</AlertsContext.Provider>;
};

const edit = async (name: string) => {
  const page = within(document.body);
  const row = (await page.findByText(name)).closest("tr");
  if (!row) throw new Error(`No rule named ${name}`);
  await userEvent.click(within(row).getByTestId("list-actions-trigger"));
  await userEvent.click(await page.findByText("Edit"));
};

const READ_PERMISSIONS = ["alert:manage", "site:read", "fleet:read", "miner:read", "rack:read"];

const meta = {
  title: "Proto Fleet/Alerts/Rules",
  component: RulesSection,
  decorators: [
    (Story) => (
      <AlertsFixture>
        <div className="p-6">
          <Story />
        </div>
      </AlertsFixture>
    ),
  ],
  beforeEach: () => {
    const { permissions, setPermissions } = useFleetStore.getState().auth;
    setPermissions(READ_PERMISSIONS);
    spyOn(containersClient, "listContainers").mockResolvedValue(create(ListContainersResponseSchema, { containers }));
    // The miner list has no containers, so the North site reports no miners.
    spyOn(fleetManagementClient, "listMinerStateSnapshots").mockImplementation(async ({ filter }) =>
      create(
        ListMinerStateSnapshotsResponseSchema,
        filter?.siteIds?.length ? {} : { miners, totalMiners: miners.length },
      ),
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

export const EditSiteWithOnlyContainers: Story = { play: () => edit("North site offline") };

// A CT1 reports no expected hashrate, so the preview explains what a percentage detects.
export const EditContainerPercentageRule: Story = { play: () => edit("North A hashrate") };

// Without site:read, the editor cannot tell which of the saved devices are containers.
export const EditWithoutContainerAccess: Story = {
  beforeEach: () => {
    useFleetStore.getState().auth.setPermissions(READ_PERMISSIONS.filter((permission) => permission !== "site:read"));
  },
  play: () => edit("Critical devices offline"),
};
