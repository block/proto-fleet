import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react";
import { BlockingOperationsContent, ClearWaitDialog } from "./BlockingOperationsPage";
import {
  BlockingOperationSchema,
  PreviewClearResponseSchema,
} from "@/protoFleet/api/generated/devicewrite/v1/recovery_pb";

const operation = create(BlockingOperationSchema, {
  attemptId: "2da451ee-67af-4d53-8e42-b67bca735ea9",
  deviceName: "Container 4",
  deviceIdentifier: "ct1-container-4",
  commandType: "MiningGroups",
  description: "Change pool or mining-group configuration",
  status: "unknown",
  lateCompletionRisk:
    "The old request may still change pools or mining groups and replace newer settings. Mining may use the old destination.",
  outcome: "No completion receipt",
  createdAt: { seconds: 1797000000n },
});
const meta = {
  title: "Proto Fleet/Settings/Blocking operations",
  component: BlockingOperationsContent,
  decorators: [
    (Story) => (
      <div className="p-10 phone:p-6">
        <Story />
      </div>
    ),
  ],
  args: {
    operations: [operation],
    loading: false,
    busy: false,
    error: "",
    notice: "",
    hasMore: false,
    onRefresh: () => {},
    onMore: () => {},
    onReview: () => {},
  },
} satisfies Meta<typeof BlockingOperationsContent>;
export default meta;
type Story = StoryObj<typeof meta>;
export const Pending: Story = {};
export const Empty: Story = { args: { operations: [] } };
export const Loading: Story = { args: { operations: [], loading: true } };
export const Error: Story = {
  args: { operations: [], error: "Could not load blocking operations. Refresh to try again." },
};
export const ConfirmClear: Story = {
  render: () => (
    <ClearWaitDialog
      busy={false}
      onClear={() => {}}
      onDismiss={() => {}}
      preview={create(PreviewClearResponseSchema, {
        operation,
        previewToken: "a".repeat(64),
        fenceEpoch: 12n,
        fenceState: "host",
        effects: [
          {
            kind: "other active attempt",
            recordId: "4fc4b374-ac53-4f11-8e94-579ea60f707f",
            priorState: "running",
            resultingState:
              "running / fence advances; ordinary work cannot dispatch with the old epoch; sent commands may finish",
          },
          {
            kind: "physical attempt",
            recordId: operation.attemptId,
            priorState: "unknown",
            resultingState: "resolved",
          },
          {
            kind: "workflow",
            recordId: "880f5a8e-768f-4d60-b844-99324e2c2091",
            priorState: "blocked",
            resultingState: "failed",
          },
        ],
      })}
    />
  ),
};
