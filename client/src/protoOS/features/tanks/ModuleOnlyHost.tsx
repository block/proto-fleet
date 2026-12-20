import type { ReactNode } from "react";
import { useNavigate, useParams } from "react-router-dom";

import type { TelemetryLevel } from "@/protoOS/api/adapters/types";
import { useTelemetry } from "@/protoOS/api/hooks/useTelemetry";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { moduleName } from "@/protoOS/features/modules/moduleListModel";
import ModuleModal from "@/protoOS/features/tanks/components/ModuleModal/ModuleModal";
import useMinerStore from "@/protoOS/store/useMinerStore";
import {
  findModuleInTankByRouteParam,
  findTankByRouteParam,
  moduleRouteValue,
  tankRouteValue,
} from "@/protoOS/topologyRouteParams";
import ProgressCircular from "@/shared/components/ProgressCircular";

const TELEMETRY_LEVELS: TelemetryLevel[] = ["hashboard", "miner"];

const HostMessage = ({ closeButton, children }: { closeButton: ReactNode; children: ReactNode }) => (
  <div className="flex min-h-screen flex-col gap-6 p-6 tablet:p-10">
    {closeButton}
    {children}
  </div>
);

export interface ModuleOnlyHostProps {
  /** Controller tank and module slots. Default: the `:tankId` and `:moduleId` route params. */
  tankId?: string;
  moduleId?: string;
  /** Host controls shown in the module header. */
  headerActions?: ReactNode;
}

/**
 * One module of a container, without the ProtoOS navigation. A host opens it at
 * `module/:tankId/:moduleId` (controller tank and module slots), or gives the
 * slots as props; close returns to the host's page of origin instead of the
 * container Home page.
 */
const ModuleOnlyHost = ({ tankId: tankSlot, moduleId: moduleSlot, headerActions }: ModuleOnlyHostProps) => {
  const params = useParams();
  const tankId = tankSlot ?? params.tankId;
  const moduleId = moduleSlot ?? params.moduleId;
  const navigate = useNavigate();
  const { minerRoot, closeButton, onClose } = useMinerHosting();
  const topology = useMinerStore((state) => state.hardware.topology);
  const resource = useMinerStore((state) => state.hardware.resource);
  // Telemetry keeps polling, so a later successful read replaces the error.
  const { error } = useTelemetry({ level: TELEMETRY_LEVELS });
  const close = onClose ?? (() => navigate(`${minerRoot}/modules`));

  if (!topology && !error && (resource.status === "loading" || resource.status === "idle"))
    return (
      <HostMessage closeButton={closeButton}>
        <div role="status" aria-label="Loading module" className="flex flex-1 items-center justify-center">
          <ProgressCircular indeterminate />
        </div>
      </HostMessage>
    );
  if (topology?.kind !== "container")
    return (
      <HostMessage closeButton={closeButton}>
        <p role="alert">Unable to load the module.</p>
      </HostMessage>
    );
  const tank = findTankByRouteParam(topology, tankId);
  const module = tank ? findModuleInTankByRouteParam(topology, tank, moduleId) : undefined;
  if (!tank || !module)
    return (
      <HostMessage closeButton={closeButton}>
        <p role="status">Module not found.</p>
      </HostMessage>
    );
  return (
    <ModuleModal
      module={module}
      tank={tank}
      topology={topology}
      onClose={close}
      // The sibling selector stays on this route, so close still returns to the origin.
      modulePath={(item) =>
        `${minerRoot}/module/${tankRouteValue(tank)}/${moduleRouteValue(item, tank.moduleIds.indexOf(item.id) + 1)}`
      }
      moduleLabel={(item) => moduleName(item, tank)}
      keepHashboardsInModal
      // The host surface already played the entrance.
      animateIn={false}
      headerActions={
        <>
          {error ? <p role="alert">Could not refresh module readings. Displayed values may be out of date.</p> : null}
          {headerActions}
        </>
      }
    />
  );
};

export default ModuleOnlyHost;
