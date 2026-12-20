import { useLayoutEffect, useState } from "react";
import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react";
import ContainerRenameDialog from "./ContainerRenameDialog";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import Button from "@/shared/components/Button";

const container = create(ContainerSchema, { deviceIdentifier: "ct1-rename-example", name: "Container 1" });
const meta = {
  title: "Proto Fleet/Containers/Rename",
  component: ContainerRenameDialog,
  args: { container, onClose: () => undefined },
  argTypes: { container: { control: false } },
  decorators: [
    (Story, context) => {
      useLayoutEffect(() => {
        const previous = window.fetch;
        window.fetch = async (input, init) => {
          const url = input instanceof Request ? input.url : String(input);
          if (!url.endsWith("/RenameContainer")) return previous(input, init);
          if (context.parameters.denied)
            return new Response(
              JSON.stringify({
                code: "permission_denied",
                message: JSON.stringify({ required: "miner:rename", scope: { site_id: 2 } }),
              }),
              { status: 403, headers: { "Content-Type": "application/json" } },
            );
          return new Response(JSON.stringify({ name: "Container 1" }), {
            headers: { "Content-Type": "application/json" },
          });
        };
        return () => {
          window.fetch = previous;
        };
      }, [context.parameters.denied]);
      return <Story />;
    },
  ],
} satisfies Meta<typeof ContainerRenameDialog>;
export default meta;
type Story = StoryObj<typeof meta>;
export const Rename: Story = {
  render: function RenameDialog(args) {
    const [open, setOpen] = useState(true);
    return open ? (
      <ContainerRenameDialog {...args} onClose={() => setOpen(false)} />
    ) : (
      <Button text="Rename" variant="secondary" onClick={() => setOpen(true)} />
    );
  },
};
export const PermissionDenied: Story = { parameters: { denied: true } };
