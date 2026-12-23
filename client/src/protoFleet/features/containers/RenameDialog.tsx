import { useRef, useState } from "react";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { useAuthErrors } from "@/protoFleet/store";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";
import { Alert } from "@/shared/assets/icons";
import Callout from "@/shared/components/Callout";
import Input from "@/shared/components/Input";
import Modal from "@/shared/components/Modal";
import { pushToast, STATUSES } from "@/shared/features/toaster";

/** Matches the server limit for container, module, and miner names. */
const MAX_NAME_LENGTH = 100;

/** Edits the Fleet display name of a container or a module. An empty name restores the default name. */
export default function RenameDialog({
  subject,
  currentName,
  hint,
  rename,
  onClose,
  onRenamed,
}: {
  subject: "container" | "module";
  currentName: string;
  hint: string;
  rename: (name: string) => Promise<unknown>;
  onClose: () => void;
  onRenamed?: () => void;
}) {
  // A refresh can change currentName while the dialog is open. An unedited draft must not overwrite the newer name.
  const [initialName] = useState(currentName);
  const [name, setName] = useState(initialName);
  const [error, setError] = useState<string>();
  const [saving, setSaving] = useState(false);
  const busy = useRef(false);
  const { handleAuthErrors } = useAuthErrors();
  // Container cards, lists, and the tank and module names share this refresh.
  const bumpSitesRevision = useFleetStore((state) => state.ui.bumpSitesRevision);
  const title = `Rename ${subject}`;
  const label = subject === "container" ? "Container" : "Module";

  const save = async () => {
    if (busy.current) return;
    const next = name.trim();
    // The generated name of a container with no serial ends with a space.
    if (next === initialName.trim()) {
      onClose();
      return;
    }
    busy.current = true;
    setSaving(true);
    setError(undefined);
    try {
      await rename(next);
      pushToast({ message: next ? `${label} renamed` : `${label} name reset`, status: STATUSES.success });
      bumpSitesRevision();
      onRenamed?.();
      onClose();
    } catch (err) {
      handleAuthErrors({ error: err });
      setError(getErrorMessage(err));
    } finally {
      busy.current = false;
      setSaving(false);
    }
  };

  return (
    <Modal
      open
      title={title}
      dialogLabel={title}
      manageFocus
      onDismiss={saving ? undefined : onClose}
      buttons={[
        {
          text: saving ? "Saving…" : "Save",
          variant: "primary",
          onClick: () => void save(),
          dismissModalOnClick: false,
        },
      ]}
    >
      <div
        className="flex flex-col gap-4"
        onKeyDown={(event) => {
          if (event.key !== "Enter") return;
          // Closing the dialog restores focus to the menu button. Enter must not activate it.
          event.preventDefault();
          void save();
        }}
      >
        <Input
          id={`${subject}-name`}
          label="Name (optional)"
          // The draft is the source, so a refresh of the equipment does not replace the text.
          initValue={name}
          maxLength={MAX_NAME_LENGTH}
          autoFocus
          disabled={saving}
          onChange={(value) => {
            setName(value);
            setError(undefined);
          }}
        />
        <p className="text-200 text-text-primary-70">{hint}</p>
        {error ? (
          <div role="alert">
            <Callout intent="danger" prefixIcon={<Alert />} title={`Couldn't rename ${subject}`} subtitle={error} />
          </div>
        ) : null}
      </div>
    </Modal>
  );
}
