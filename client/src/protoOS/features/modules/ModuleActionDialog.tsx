import { moduleActionText } from "./moduleActions";
import type { useModuleActions } from "./useModuleActions";
import { ConfirmDialog } from "@/shared/components/Dialog";

const ModuleActionDialog = ({ controls }: { controls: ReturnType<typeof useModuleActions> }) => {
  const { request, pending, confirm, dismiss } = controls;
  if (!request) return null;
  const { action, fromTable, target } = request;
  return (
    <ConfirmDialog
      open
      manageFocus
      preventScroll
      title={fromTable ? `${moduleActionText(action, target.names.length).title}?` : action.label}
      subtitle={action.description}
      subtitleSize="text-300"
      confirmText={action.label}
      confirmDisabled={pending}
      whileBusy="dismissible"
      onDismiss={dismiss}
      onConfirm={() => void confirm()}
    >
      {fromTable ? <p className="max-h-32 overflow-y-auto text-300">{target.names.join(", ")}</p> : null}
    </ConfirmDialog>
  );
};

export default ModuleActionDialog;
