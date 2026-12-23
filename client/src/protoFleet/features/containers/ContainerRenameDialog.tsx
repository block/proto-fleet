import RenameDialog from "./RenameDialog";
import { containersClient } from "@/protoFleet/api/clients";
import type { Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";

export default function ContainerRenameDialog({
  container,
  onClose,
  onRenamed,
}: {
  container: Container;
  onClose: () => void;
  onRenamed?: () => void;
}) {
  return (
    <RenameDialog
      subject="container"
      currentName={container.name}
      hint="Tank and module names use this name. Leave the field empty to use the default name."
      rename={(name) => containersClient.renameContainer({ deviceIdentifier: container.deviceIdentifier, name })}
      onClose={onClose}
      onRenamed={onRenamed}
    />
  );
}
