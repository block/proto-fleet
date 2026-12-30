import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react";

import { AllocationPoolOption } from "./AllocationPoolOption";
import { AssetAssignmentIntent } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";

const meta = {
  title: "Proto Fleet/Clients/Allocation pool option",
  component: AllocationPoolOption,
  render: function Preview() {
    const [intent, setIntent] = useState(AssetAssignmentIntent.ASSIGN);
    return (
      <div className="min-h-screen bg-surface-base p-6">
        <AllocationPoolOption canCopy intent={intent} onChange={setIntent} />
      </div>
    );
  },
} satisfies Meta<typeof AllocationPoolOption>;

export default meta;
export const Default: StoryObj<typeof AllocationPoolOption> = {};
