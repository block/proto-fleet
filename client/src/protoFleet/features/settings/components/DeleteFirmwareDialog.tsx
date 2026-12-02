import { Alert } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";
import { ConfirmDialog, DialogIcon } from "@/shared/components/Dialog";

interface DeleteFirmwareDialogProps {
  open?: boolean;
  filename: string;
  onConfirm: () => void;
  onDismiss: () => void;
  isSubmitting: boolean;
}

const DeleteFirmwareDialog = ({ open, filename, onConfirm, onDismiss, isSubmitting }: DeleteFirmwareDialogProps) => {
  return (
    <ConfirmDialog
      open={open}
      title="Delete firmware file?"
      testId="delete-firmware-dialog"
      icon={
        <DialogIcon intent="critical">
          <Alert />
        </DialogIcon>
      }
      confirmText="Delete"
      confirmVariant={variants.danger}
      busy={isSubmitting}
      whileBusy="escapeOnly"
      onConfirm={onConfirm}
      onDismiss={onDismiss}
    >
      <div className="text-300 text-text-primary-70">
        This will permanently delete "{filename}". This action cannot be undone.
      </div>
    </ConfirmDialog>
  );
};

export default DeleteFirmwareDialog;
