import { moduleActionText } from "./moduleActions";
import type { useModuleActions } from "./useModuleActions";
import Dialog from "@/shared/components/Dialog";

const ModuleActionDialog = ({ controls }: { controls: ReturnType<typeof useModuleActions> }) => {
  const { request, pending, confirm, dismiss } = controls;
  if (!request) return null;
  const { action, fromTable, target } = request;
  return (
    <Dialog
      open
      manageFocus
      preventScroll
      title={fromTable ? `${moduleActionText(action, target.names.length).title}?` : action.label}
      subtitle={action.description}
      subtitleSize="text-300"
      onDismiss={dismiss}
      buttons={[
        { text: "Cancel", variant: "secondary", onClick: dismiss },
        { text: action.label, variant: "primary", onClick: () => void confirm(), disabled: pending },
      ]}
    >
      {fromTable ? <p className="max-h-32 overflow-y-auto text-300">{target.names.join(", ")}</p> : null}
    </Dialog>
  );
};

export default ModuleActionDialog;
