import type { ReactElement } from "react";
import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";

import { curtailmentClient } from "@/protoFleet/api/clients";
import type { CurtailmentHistoryEvent } from "@/protoFleet/api/curtailmentTypes";
import {
  CurtailmentTargetPhase,
  GetCurtailmentEventResponseSchema,
} from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";
import { curtailmentFailures } from "@/protoFleet/features/energy/ActiveCurtailmentStatus.fixtures";
import CurtailmentHistory from "@/protoFleet/features/energy/CurtailmentHistory";
import { mockCurtailmentHistoryEvents } from "@/protoFleet/features/energy/CurtailmentHistory.fixtures";

const meta = {
  title: "Proto Fleet/Energy/Curtailment History",
  component: CurtailmentHistory,
  parameters: {
    layout: "fullscreen",
  },
  decorators: [
    (Story) => (
      <div className="min-h-screen bg-surface-base p-8">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof CurtailmentHistory>;

export default meta;

type Story = StoryObj<typeof CurtailmentHistory>;

const mixedInfrastructureEvent: CurtailmentHistoryEvent = {
  ...mockCurtailmentHistoryEvents[0],
  facilityFanDeviceCount: 2,
};

function CurtailmentHistoryStory(): ReactElement {
  return (
    <CurtailmentHistory
      events={[mixedInfrastructureEvent, ...mockCurtailmentHistoryEvents.slice(1)]}
      activeEventId={mixedInfrastructureEvent.id}
      pageSize={2}
      onManageActiveEvent={() => undefined}
      onStopActiveEvent={() => undefined}
    />
  );
}

export const Default: Story = {
  render: () => <CurtailmentHistoryStory />,
};

export const WithFailures: Story = {
  name: "Completed with failures",
  args: {
    events: mockCurtailmentHistoryEvents.filter(({ state }) => state === "completedWithFailures"),
  },
  beforeEach: () => {
    spyOn(curtailmentClient, "getCurtailmentEvent").mockResolvedValue(
      create(GetCurtailmentEventResponseSchema, {
        event: {
          targetRollup: {
            failureCount: curtailmentFailures.count,
            failureReasons: curtailmentFailures.reasons.map((reason) => ({
              ...reason,
              phase: CurtailmentTargetPhase.CURTAIL,
            })),
          },
        },
      }),
    );
  },
  play: async ({ canvasElement }) => {
    await userEvent.click(within(canvasElement).getByText("High price zone"));
  },
};

export const Empty: Story = {
  args: {
    events: [],
  },
};
