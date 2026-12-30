import { useLayoutEffect } from "react";
import type { Meta, StoryObj } from "@storybook/react";
import { action } from "storybook/actions";
import MiningGroupsDialog from "./MiningGroupsDialog";
import { useFleetStore } from "@/protoFleet/store";

const meta = {
  title: "Proto Fleet/Containers/Mining groups",
  component: MiningGroupsDialog,
  args: { deviceIdentifier: "ct1-mode-demo", mode: "deactivate", onClose: action("close") },
  decorators: [
    (Story, context) => {
      useLayoutEffect(() => {
        const previousPermissions = useFleetStore.getState().auth.permissions;
        useFleetStore
          .getState()
          .auth.setPermissions([
            "miner:activate_mining_groups",
            "miner:deactivate_mining_groups",
            "miner:start_mining",
            "miner:stop_mining",
          ]);
        const previousFetch = window.fetch;
        let canResumeDeactivation = context.parameters.canResumeDeactivation ?? false;
        let enabled =
          context.parameters.activationStatus === "complete" ||
          (!context.parameters.activationStatus && !canResumeDeactivation);
        window.fetch = async (input, init) => {
          const url = input instanceof Request ? input.url : String(input);
          if (!url.includes("/mininggroups.v1.MiningGroupService/")) return previousFetch(input, init);
          if (url.endsWith("/Deactivate")) {
            enabled = false;
            canResumeDeactivation = false;
          }
          let status = "complete";
          if (canResumeDeactivation) status = "blocked";
          else if (enabled) status = "idle";
          return new Response(
            JSON.stringify(
              url.endsWith("/GetState")
                ? {
                    supported: true,
                    enabled,
                    status: context.parameters.activationStatus ?? status,
                    canResumeDeactivation,
                    operationId: "story-deactivation",
                    message:
                      context.parameters.activationMessage ??
                      (canResumeDeactivation
                        ? "Operator access changed. Resume disabling mining groups to continue."
                        : ""),
                    observedAt: new Date().toISOString(),
                    groups: [{ id: "client-group", macAddresses: ["02:00:00:00:00:01"] }],
                    canReturnToDefault: context.parameters.canReturnToDefault ?? false,
                    deactivationBlockedReason: context.parameters.blockedReason ?? "",
                  }
                : { operationId: "story-deactivation" },
            ),
            { headers: { "Content-Type": "application/json" } },
          );
        };
        return () => {
          window.fetch = previousFetch;
          useFleetStore.getState().auth.setPermissions(previousPermissions);
        };
      }, [
        context.parameters.activationStatus,
        context.parameters.activationMessage,
        context.parameters.blockedReason,
        context.parameters.canReturnToDefault,
        context.parameters.canResumeDeactivation,
      ]);
      return <Story />;
    },
  ],
} satisfies Meta<typeof MiningGroupsDialog>;
export default meta;
type Story = StoryObj<typeof meta>;

export const ReadyToDisable: Story = {};
export const Allocated: Story = {
  parameters: { blockedReason: "Recall all allocated hashboards before disabling mining groups." },
};
export const PendingCleanup: Story = {
  parameters: {
    blockedReason: "Wait for pending pool changes and ownership cleanup to finish before disabling mining groups.",
  },
};
export const MoveHashboards: Story = {
  parameters: {
    blockedReason: "Move hashboards to the default group before disabling mining groups.",
    canReturnToDefault: true,
  },
};
export const RecoveryRequired: Story = {
  parameters: {
    blockedReason: "Wait for pending device changes or resolve uncertain writes before disabling mining groups.",
  },
};

export const ResumeDisabling: Story = {
  parameters: { canResumeDeactivation: true },
};

export const ActivationWaiting: Story = {
  args: { mode: "activate" },
  parameters: { activationStatus: "applying", activationMessage: "Waiting for mining to stop" },
};

export const ActivationTimedOut: Story = {
  args: { mode: "activate" },
  parameters: {
    activationStatus: "failed",
    activationMessage:
      "Activation preparation timed out after five minutes. Fleet did not send the activation request. Check the controller connection and stop any remaining mining, including isolated boards, then try again.",
  },
};

export const ActivationComplete: Story = {
  args: { mode: "activate" },
  parameters: { activationStatus: "complete", activationMessage: "Mining groups enabled." },
};
