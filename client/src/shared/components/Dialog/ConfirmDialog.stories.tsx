import { useState } from "react";
import { action } from "storybook/actions";

import { type ConfirmBusyRule } from "./confirmActions";
import { ConfirmDialog as ConfirmDialogComponent, DialogIcon } from ".";
import { Alert } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";

const criticalIcon = (
  <DialogIcon intent="critical">
    <Alert />
  </DialogIcon>
);

export const ConfirmDialog = () => (
  <ConfirmDialogComponent
    title="Delete role?"
    icon={criticalIcon}
    confirmText="Delete role"
    confirmVariant={variants.danger}
    whileBusy="locked"
    onConfirm={action("Confirm clicked")}
    onDismiss={action("Dismissed")}
  >
    <div className="text-300 text-text-primary-70">This action cannot be undone.</div>
  </ConfirmDialogComponent>
);

// Click the confirm button to start a request that does not end. Then use the
// cancel button and the Escape key to see the rule.
const BusyRule = ({ whileBusy }: { whileBusy: ConfirmBusyRule }) => {
  const [busy, setBusy] = useState(false);
  return (
    <ConfirmDialogComponent
      title="Revoke node?"
      subtitle={`While the request is in progress, the rule is "${whileBusy}".`}
      icon={criticalIcon}
      confirmText="Revoke node"
      confirmVariant={variants.danger}
      busy={busy}
      whileBusy={whileBusy}
      onConfirm={() => setBusy(true)}
      onDismiss={() => {
        setBusy(false);
        action("Dismissed")();
      }}
    />
  );
};

export const BusyDismissible = () => <BusyRule whileBusy="dismissible" />;
export const BusyEscapeOnly = () => <BusyRule whileBusy="escapeOnly" />;
export const BusyLocked = () => <BusyRule whileBusy="locked" />;

export default {
  title: "Shared/Confirm Dialog",
};
