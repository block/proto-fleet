import { useState } from "react";
import { hasControlSurface, useContainerSettings } from "./containerSettings";
import ContainerSystemControls from "./ContainerSystemControls";
import FanReversalOutcomeNotice from "./FanReversalOutcomeNotice";
import PlantAlarmOutcomeNotice from "./PlantAlarmOutcomeNotice";
import Modal from "@/shared/components/Modal";

export default function ContainerSystemControlsModal({ onDismiss }: { onDismiss: () => void }) {
  const { loaded, error, supported, update } = useContainerSettings();
  const [busy, setBusy] = useState(false);
  if (loaded && hasControlSurface(loaded.settings))
    return (
      <Modal
        open
        manageFocus
        title="System controls"
        dialogLabel="System controls"
        onDismiss={busy ? undefined : onDismiss}
      >
        <ContainerSystemControls
          settings={loaded.settings}
          settingsRequestedAtMs={loaded.requestedAtMs}
          onBusyChange={setBusy}
          onRead={update}
        />
      </Modal>
    );
  return (
    <Modal open manageFocus title="System controls" dialogLabel="System controls" onDismiss={onDismiss}>
      <p role={error ? "alert" : "status"}>
        {error ?? (loaded || !supported ? "Controls are unavailable on this container." : "Loading settings…")}
      </p>
      {/* Without settings the Container alarms section cannot render, but its last result still matters. */}
      <PlantAlarmOutcomeNotice />
      <FanReversalOutcomeNotice />
    </Modal>
  );
}
