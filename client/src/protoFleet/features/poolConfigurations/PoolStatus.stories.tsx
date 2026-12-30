import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react";
import { fn } from "storybook/test";
import { PoolAssignmentsContext } from "./assignmentContext";
import { BoardPoolConfigurationCell } from "./BoardPoolConfigurationCell";
import { PoolRecoveryStatus } from "./PoolRecoveryStatus";
import { PoolStatus } from "./PoolStatus";
import { EquipmentAssignmentSchema } from "@/protoFleet/api/generated/poolconfigurations/v1/poolconfigurations_pb";

const meta = {
  title: "Proto Fleet/Pools/Pool status",
  component: PoolStatus,
  parameters: { layout: "centered" },
  args: { status: "Verified", name: "Production", onDetails: fn() },
} satisfies Meta<typeof PoolStatus>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Verified: Story = {};
export const NotVerified: Story = { args: { status: "Not verified" } };
export const SettingsDiffer: Story = { args: { status: "Settings differ" } };
export const DeviceConfiguration: Story = { args: { status: "Device configuration" } };
export const ClientDevicePools: Story = {
  args: {
    status: "Device configuration",
    primaryPool: { url: "stratum+tcp://pool.example:3333", username: "payout.worker-01" },
  },
};
export const Updating: Story = { args: { status: "Updating…" } };

export const RecoveryRequired: Story = {
  render: () => (
    <PoolAssignmentsContext.Provider
      value={{
        boards: [
          create(EquipmentAssignmentSchema, {
            hashboardId: 1n,
            installationId: 1n,
            moduleId: 1n,
            configurationId: "production",
            name: "Production",
            state: "verified",
            resultCode: "write_uncertain",
          }),
        ],
        byId: new Map(),
        byIdentifier: new Map(),
        readable: true,
        loading: false,
        error: null,
        refresh: fn(),
      }}
    >
      <table className="text-text-primary">
        <thead>
          <tr>
            <th className="p-2 text-left">Status</th>
            <th className="p-2 text-left">Pool configuration</th>
          </tr>
        </thead>
        <tbody>
          <tr>
            <td className="p-2">
              <PoolRecoveryStatus hashboardId={1n}>Hashing</PoolRecoveryStatus>
            </td>
            <td className="p-2">
              <BoardPoolConfigurationCell hashboardId={1n} />
            </td>
          </tr>
        </tbody>
      </table>
    </PoolAssignmentsContext.Provider>
  ),
};
