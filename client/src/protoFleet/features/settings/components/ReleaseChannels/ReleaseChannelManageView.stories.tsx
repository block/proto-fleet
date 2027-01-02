import { type ReactNode, useState } from "react";
import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";

import ReleaseChannelManageView from "./ReleaseChannelManageView";
import {
  activeRigRollout,
  batchedRigRollout,
  canaryChannel,
  canaryChannelSettled,
  canaryHistory,
  canaryPreview,
  channelWithActiveRollout,
  completedRigRollout,
  conflictingPreview,
  containerChannel,
  containerControllerSoftware,
  containerFirmwareFiles,
  emptyChannel,
  firmwareFiles,
  hashboardFirmwareFile,
  listChannelMinersFixture,
  listRolloutDevicesFixture,
  minerNames,
  productionChannel,
  psuContainerChannel,
} from "./ReleaseChannels.fixtures";
import ReleaseChannelsTable from "./ReleaseChannelsTable";
import { ReleaseChannelScopeSchema } from "@/protoFleet/api/generated/rollout/v1/rollout_pb";
import { useFleetStore } from "@/protoFleet/store";
import Button, { sizes, variants } from "@/shared/components/Button";

// Manage prioritizes assigned miners; channel settings and creation use modals.
const meta = {
  title: "Proto Fleet/Firmware/Release Channels/Manage View",
  component: ReleaseChannelManageView,
  parameters: {
    layout: "fullscreen",
  },
} satisfies Meta<typeof ReleaseChannelManageView>;

export default meta;

type Story = StoryObj<typeof ReleaseChannelManageView>;

const resolveTo = (preview: typeof canaryPreview) => () => Promise.resolve(preview);
const settle = () => Promise.resolve();

const Frame = ({ children }: { children: ReactNode }) => (
  <div className="min-h-screen bg-surface-base p-6">
    <div className="max-w-5xl">{children}</div>
  </div>
);

export const UpdateInProgress: Story = {
  name: "Rig update in progress",
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={canaryChannel}
        rollouts={canaryHistory}
        firmwareFiles={firmwareFiles}
        minerNames={minerNames}
        previewScope={resolveTo(canaryPreview)}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
};

export const BatchReviewWithFailure: Story = {
  name: "Batch review with a failed miner",
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={{
          ...channelWithActiveRollout(canaryChannel, batchedRigRollout),
          behavior: batchedRigRollout.behavior,
        }}
        rollouts={[batchedRigRollout, completedRigRollout]}
        firmwareFiles={firmwareFiles}
        minerNames={minerNames}
        previewScope={resolveTo(canaryPreview)}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
};

export const Settled: Story = {
  name: "Rig miners up to date",
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={canaryChannelSettled}
        rollouts={[]}
        firmwareFiles={firmwareFiles}
        minerNames={minerNames}
        previewScope={resolveTo(canaryPreview)}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
};

export const MinersAndContainers: Story = {
  name: "Miners and Proto Containers",
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={containerChannel}
        rollouts={[]}
        firmwareFiles={[...firmwareFiles, hashboardFirmwareFile]}
        minerNames={minerNames}
        previewScope={resolveTo(canaryPreview)}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        controllerSoftware={containerControllerSoftware}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
};

export const ContainerFirmwareComponents: Story = {
  name: "Container hashboard and PSU firmware",
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={psuContainerChannel}
        rollouts={[]}
        firmwareFiles={containerFirmwareFiles}
        minerNames={{}}
        previewScope={resolveTo(canaryPreview)}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        controllerSoftware={containerControllerSoftware}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
};

export const ScopeOverlap: Story = {
  name: "Scope overlaps another channel",
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={canaryChannel}
        rollouts={[activeRigRollout]}
        firmwareFiles={firmwareFiles}
        minerNames={minerNames}
        previewScope={resolveTo(conflictingPreview)}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
};

// Without site:read, the editor cannot tell which of the saved devices are containers.
export const SettingsWithoutContainerAccess: Story = {
  name: "Settings without access to containers",
  beforeEach: () => {
    const { permissions, setPermissions } = useFleetStore.getState().auth;
    setPermissions(["miner:firmware_update", "fleet:read", "miner:read", "rack:read"]);
    return () => setPermissions(permissions);
  },
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={{
          ...canaryChannel,
          scope: create(ReleaseChannelScopeSchema, { deviceIdentifiers: ["s21-001", "s21-002", "ct1-north-a"] }),
        }}
        rollouts={[]}
        firmwareFiles={firmwareFiles}
        minerNames={minerNames}
        previewScope={resolveTo(canaryPreview)}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
  play: async () => {
    const page = within(document.body);
    await userEvent.click(await page.findByTestId("channel-settings"));
    (await page.findByText(/You don't have access to all containers/)).scrollIntoView({ block: "center" });
  },
};

export const EmptyChannel: Story = {
  name: "Empty channel",
  render: () => (
    <Frame>
      <ReleaseChannelManageView
        channel={emptyChannel}
        rollouts={[]}
        firmwareFiles={firmwareFiles}
        minerNames={minerNames}
        previewScope={resolveTo({ ...canaryPreview, minerCount: 0, models: [] })}
        listChannelMiners={listChannelMinersFixture}
        listRolloutDevices={listRolloutDevicesFixture}
        onSave={settle}
        onDelete={() => {}}
        onApply={settle}
      />
    </Frame>
  ),
};

export const Create: Story = {
  name: "Create a release channel",
  render: function CreateStory() {
    const [isCreating, setIsCreating] = useState(true);
    return (
      <Frame>
        <div className="flex flex-col gap-6" inert={isCreating}>
          <div className="flex">
            <Button
              variant={variants.primary}
              size={sizes.compact}
              text="Create release channel"
              onClick={() => setIsCreating(true)}
              className="shrink-0 phone:w-full"
              testId="create-release-channel"
            />
          </div>
          <ReleaseChannelsTable
            channels={[canaryChannel, productionChannel]}
            rollouts={[activeRigRollout]}
            onManage={() => {}}
          />
        </div>
        {isCreating ? (
          <ReleaseChannelManageView
            rollouts={[activeRigRollout]}
            firmwareFiles={firmwareFiles}
            minerNames={minerNames}
            previewScope={resolveTo(canaryPreview)}
            listChannelMiners={listChannelMinersFixture}
            listRolloutDevices={listRolloutDevicesFixture}
            onCancelCreate={() => setIsCreating(false)}
            onSave={async () => setIsCreating(false)}
            onApply={settle}
          />
        ) : null}
      </Frame>
    );
  },
};
