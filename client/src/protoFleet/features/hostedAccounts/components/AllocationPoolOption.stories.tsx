import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react";

import { AllocationPoolOption } from "./AllocationPoolOption";

const meta = {
  title: "Proto Fleet/Clients/Allocation pool option",
  component: AllocationPoolOption,
  render: function Preview() {
    const [checked, setChecked] = useState(false);
    return (
      <div className="min-h-screen bg-surface-base p-6">
        <AllocationPoolOption checked={checked} onChange={setChecked} />
      </div>
    );
  },
} satisfies Meta<typeof AllocationPoolOption>;

export default meta;
export const Default: StoryObj<typeof AllocationPoolOption> = {};
