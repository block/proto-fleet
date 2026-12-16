import type { ComponentProps } from "react";
import { moduleActions } from "./moduleActions";
import type { useModuleActions } from "./useModuleActions";
import Modal from "@/shared/components/Modal";

const ModuleActionDialog = ({ controls }: { controls: ReturnType<typeof useModuleActions> }) => {
  const { request, pending, confirm, dismiss } = controls;
  if (!request) return null;
  const action = moduleActions.find((item) => item.id === request.action)!;
  const { target } = request;
  const buttons: ComponentProps<typeof Modal>["buttons"] = [
    { text: "Cancel", variant: "secondary", onClick: dismiss },
    {
      text: action.label,
      variant: "primary",
      onClick: () => void confirm(),
      disabled: pending,
      dismissModalOnClick: false,
    },
  ];
  return (
    <Modal
      title={action.label}
      dialogLabel={action.label}
      manageFocus
      onDismiss={dismiss}
      buttons={buttons}
      phoneFooterButtons={buttons}
    >
      <div className="space-y-4 text-300">
        <p>{action.description}</p>
        <p>
          {target.identifiers.length} hashboards in {target.names.length}{" "}
          {target.names.length === 1 ? "module" : "modules"}:
        </p>
        <p className="max-h-32 overflow-y-auto text-text-primary-70">{target.names.join(", ")}</p>
      </div>
    </Modal>
  );
};

export default ModuleActionDialog;
