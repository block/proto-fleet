import { Alert } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";
import { ConfirmDialog, DialogIcon } from "@/shared/components/Dialog";

interface RevokeApiKeyDialogProps {
  open?: boolean;
  keyName: string;
  onConfirm: () => void;
  onDismiss: () => void;
  isSubmitting: boolean;
}

const RevokeApiKeyDialog = ({ open, keyName, onConfirm, onDismiss, isSubmitting }: RevokeApiKeyDialogProps) => {
  return (
    <ConfirmDialog
      open={open}
      title="Revoke API key?"
      icon={
        <DialogIcon intent="critical">
          <Alert />
        </DialogIcon>
      }
      confirmText="Revoke key"
      confirmVariant={variants.danger}
      busy={isSubmitting}
      whileBusy="dismissible"
      onConfirm={onConfirm}
      onDismiss={onDismiss}
    >
      <div className="text-300 text-text-primary-70">
        Are you sure you want to revoke the API key "{keyName}"? Any applications or scripts using this key will
        immediately lose access. This action cannot be undone.
      </div>
    </ConfirmDialog>
  );
};

export default RevokeApiKeyDialog;
