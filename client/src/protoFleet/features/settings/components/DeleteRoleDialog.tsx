import { Alert } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";
import { ConfirmDialog, DialogIcon } from "@/shared/components/Dialog";
import { pluralize } from "@/shared/utils/countLabel";

interface DeleteRoleDialogProps {
  open?: boolean;
  roleName: string;
  memberCount: number;
  onConfirm: () => void;
  onDismiss: () => void;
  isSubmitting: boolean;
}

const DeleteRoleDialog = ({
  open,
  roleName,
  memberCount,
  onConfirm,
  onDismiss,
  isSubmitting,
}: DeleteRoleDialogProps) => {
  const hasMembers = memberCount > 0;

  return (
    <ConfirmDialog
      open={open}
      title="Delete role?"
      icon={
        <DialogIcon intent="critical">
          <Alert />
        </DialogIcon>
      }
      confirmText="Delete role"
      confirmVariant={variants.danger}
      busy={isSubmitting}
      whileBusy="dismissible"
      confirmDisabled={hasMembers}
      onConfirm={onConfirm}
      onDismiss={onDismiss}
    >
      <div className="text-300 text-text-primary-70">
        {hasMembers ? (
          <>
            <span className="text-text-primary">{roleName}</span> is assigned to {memberCount}{" "}
            {pluralize(memberCount, "member")}. Reassign {memberCount === 1 ? "them" : "those members"} to another role
            before deleting it.
          </>
        ) : (
          <>
            Are you sure you want to delete <span className="text-text-primary">{roleName}</span>? This action cannot be
            undone.
          </>
        )}
      </div>
    </ConfirmDialog>
  );
};

export default DeleteRoleDialog;
