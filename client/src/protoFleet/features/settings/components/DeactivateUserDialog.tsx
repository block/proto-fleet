import { Alert } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";
import { ConfirmDialog, DialogIcon } from "@/shared/components/Dialog";

interface DeactivateUserDialogProps {
  open?: boolean;
  username: string;
  onConfirm: () => void;
  onDismiss: () => void;
  isSubmitting: boolean;
}

const DeactivateUserDialog = ({ open, username, onConfirm, onDismiss, isSubmitting }: DeactivateUserDialogProps) => {
  return (
    <ConfirmDialog
      open={open}
      title="Deactivate member?"
      icon={
        <DialogIcon intent="critical">
          <Alert />
        </DialogIcon>
      }
      confirmText="Confirm deactivation"
      confirmVariant={variants.danger}
      busy={isSubmitting}
      whileBusy="dismissible"
      onConfirm={onConfirm}
      onDismiss={onDismiss}
    >
      <div className="text-300 text-text-primary-70">
        Are you sure you want to deactivate this member ({username})? They will be hidden and removed from your account.
        This action cannot be undone.
      </div>
    </ConfirmDialog>
  );
};

export default DeactivateUserDialog;
