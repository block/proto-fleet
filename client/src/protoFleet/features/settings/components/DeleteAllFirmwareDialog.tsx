import { Alert } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";
import { ConfirmDialog, DialogIcon } from "@/shared/components/Dialog";

interface DeleteAllFirmwareDialogProps {
  open?: boolean;
  fileCount: number;
  onConfirm: () => void;
  onDismiss: () => void;
  isSubmitting: boolean;
}

const DeleteAllFirmwareDialog = ({
  open,
  fileCount,
  onConfirm,
  onDismiss,
  isSubmitting,
}: DeleteAllFirmwareDialogProps) => {
  return (
    <ConfirmDialog
      open={open}
      title="Delete all firmware files?"
      testId="delete-all-firmware-dialog"
      icon={
        <DialogIcon intent="critical">
          <Alert />
        </DialogIcon>
      }
      confirmText="Delete all"
      confirmVariant={variants.danger}
      busy={isSubmitting}
      whileBusy="dismissible"
      onConfirm={onConfirm}
      onDismiss={onDismiss}
    >
      <div className="text-300 text-text-primary-70">
        This will permanently delete {fileCount === 1 ? "1 firmware file" : `all ${fileCount} firmware files`}. This
        action cannot be undone.
      </div>
    </ConfirmDialog>
  );
};

export default DeleteAllFirmwareDialog;
