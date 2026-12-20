import type { Meta, StoryObj } from "@storybook/react";
import GroupMiningDialog from "./GroupMiningDialog";

const meta = {
  title: "Proto Fleet/Containers/Group mining confirmation",
  component: GroupMiningDialog,
  args: { hashboardIds: [1n], mining: false, onClose: () => {} },
  beforeEach: () => {
    const original = window.fetch;
    window.fetch = async (input, init) => {
      if (
        (typeof input === "string" ? input : input instanceof URL ? input.href : input.url).includes(
          "/mininggroups.v1.MiningGroupService/ReviewMining",
        )
      )
        return new Response(
          JSON.stringify({
            groups: [
              {
                deviceIdentifier: "North container",
                groupId: "g",
                reviewToken: "review",
                mining: true,
                boards: [
                  { hashboardId: "1", name: "Tank 1 / Module 2 / Hashboard 1" },
                  { hashboardId: "2", name: "Tank 1 / Module 2 / Hashboard 2" },
                  { hashboardId: "3", name: "Tank 2 / Module 4 / Hashboard 1" },
                ],
              },
            ],
          }),
          { headers: { "content-type": "application/json" } },
        );
      return original(input, init);
    };
    return () => {
      window.fetch = original;
    };
  },
} satisfies Meta<typeof GroupMiningDialog>;
export default meta;
type Story = StoryObj<typeof meta>;
export const Stop: Story = {};
export const Start: Story = { args: { mining: true } };
