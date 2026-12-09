import { ConfigurationSelector } from "@/protoFleet/features/poolConfigurations/ConfigurationSelector";

export default function EditHashboardPoolDialog({
  beforeReview,
  moduleIds,
  hashboardIds,
  onClose,
}: {
  deviceIdentifier: string;
  beforeReview?: () => Promise<void>;
  moduleIds?: bigint[];
  hashboardIds?: bigint[];
  onClose: () => void;
}) {
  return <ConfigurationSelector beforeReview={beforeReview} boards={{ moduleIds, hashboardIds }} onDismiss={onClose} />;
}
