import { useRef, useState } from "react";
import { containersClient } from "@/protoFleet/api/clients";
import type { Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { useAuthErrors } from "@/protoFleet/store";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";
import { Alert } from "@/shared/assets/icons";
import Callout from "@/shared/components/Callout";
import Input from "@/shared/components/Input";
import Modal from "@/shared/components/Modal";
import { pushToast, STATUSES } from "@/shared/features/toaster";

/** Matches the server limit for container and miner names. */
const MAX_NAME_LENGTH = 100;

export default function ContainerRenameDialog({
  container,
  onClose,
  onRenamed,
}: {
  container: Container;
  onClose: () => void;
  onRenamed?: () => void;
}) {
  const [name, setName] = useState(container.name);
  const [error, setError] = useState<string>();
  const [saving, setSaving] = useState(false);
  const busy = useRef(false);
  const { handleAuthErrors } = useAuthErrors();
  // Container cards, lists, and the derived tank and module names share this refresh.
  const bumpSitesRevision = useFleetStore((state) => state.ui.bumpSitesRevision);

  const save = async () => {
    if (busy.current) return;
    const next = name.trim();
    // The generated name of a container with no serial ends with a space.
    if (next === container.name.trim()) {
      onClose();
      return;
    }
    busy.current = true;
    setSaving(true);
    setError(undefined);
    try {
      await containersClient.renameContainer({ deviceIdentifier: container.deviceIdentifier, name: next });
      pushToast({ message: next ? "Container renamed" : "Container name reset", status: STATUSES.success });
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
      title="Rename container"
      dialogLabel="Rename container"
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
      <div className="flex flex-col gap-4">
        <Input
          id="container-name"
          label="Name (optional)"
          // The draft is the source, so a refresh of the container does not replace the text.
          initValue={name}
          maxLength={MAX_NAME_LENGTH}
          autoFocus
          disabled={saving}
          onChange={(value) => {
            setName(value);
            setError(undefined);
          }}
          onKeyDown={(key) => {
            if (key === "Enter") void save();
          }}
        />
        <p className="text-200 text-text-primary-70">
          Tank and module names use this name. Leave the field empty to use the default name.
        </p>
        {error ? (
          <div role="alert">
            <Callout intent="danger" prefixIcon={<Alert />} title="Couldn't rename container" subtitle={error} />
          </div>
        ) : null}
      </div>
    </Modal>
  );
}
