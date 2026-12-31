import type { ReactElement } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";

import type { CurtailmentHistoryEvent } from "@/protoFleet/api/curtailmentTypes";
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
    viewedEventFailures: { failures: curtailmentFailures, loadFailed: false },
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
