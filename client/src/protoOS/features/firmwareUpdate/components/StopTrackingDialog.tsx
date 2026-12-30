import { ConfirmDialog } from "@/shared/components/Dialog";

interface StopTrackingDialogProps {
  subtitle: string;
  onStop: () => void;
  onDismiss: () => void;
}

// Keep the status dialog underneath. Focus starts on "Keep tracking" and returns to the opener.
export default function StopTrackingDialog({ subtitle, onStop, onDismiss }: StopTrackingDialogProps) {
  return (
    <ConfirmDialog
      title="Stop tracking this update?"
      subtitle={subtitle}
      subtitleSize="text-300"
      manageFocus
      cancelText="Keep tracking"
      confirmText="Stop tracking"
      whileBusy="dismissible"
      onDismiss={onDismiss}
      onConfirm={() => {
        onStop();
        onDismiss();
      }}
    />
  );
}
