import ControllerSoftwareUpdate from "./ControllerSoftwareUpdate";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useSystemInfo } from "@/protoOS/store";

/**
 * Keep the tracked update visible when the controller software stops and Settings becomes unavailable.
 * The maintenance service still handles Status, Retry and Cancel.
 */
export default function ControllerUpdateDowntime() {
  const systemInfo = useSystemInfo();
  const { adapter, isFleetHosted } = useMinerHosting();
  const update = adapter?.controllerUpdate;
  const deviceId = systemInfo?.identity.deviceId;
  if (isFleetHosted || systemInfo?.identity.deviceType !== "container" || !update || !deviceId) return null;
  return (
    <div className="fixed inset-x-0 bottom-10 z-20">
      <ControllerSoftwareUpdate key={deviceId} update={update} deviceId={deviceId} duringDowntime />
    </div>
  );
}
