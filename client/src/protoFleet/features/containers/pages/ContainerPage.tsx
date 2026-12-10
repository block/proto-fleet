import { useNavigate, useParams } from "react-router-dom";
import { buildContainerOverview } from "../buildContainerOverview";
import { buildEquipmentOverview } from "../buildEquipmentOverview";
import { tankPath } from "../buildTankOverview";
import ContainerOverviewLayout from "../components/ContainerOverviewLayout";
import ContainerPerformance from "../components/ContainerPerformance";
import PlantAlarmsPanel from "../components/PlantAlarmsPanel";
import ContainerActionsMenu from "../ContainerActionsMenu";
import { FRIGATE_UPDATE_PERMISSION } from "../frigateUpdate";
import FrigateUpdatePanel from "../FrigateUpdatePanel";
import { useContainerOverview } from "../hooks/useContainerOverview";
import { equipmentState, useEquipmentCommand } from "../hooks/useEquipmentCommand";
import { usePlantAlarmAction } from "../hooks/usePlantAlarmAction";
import { usePlantAlarmErrors } from "../hooks/usePlantAlarmErrors";
import { modulePath } from "../moduleDetail";
import { hasPlantAlarmSurface } from "../plantAlarms";
import ContainerUnlocatedHashboards from "../UnlocatedHashboards";
import { useSitesContext } from "@/protoFleet/api/SitesContext";
import { useFrigateUpdates } from "@/protoFleet/api/useFrigateUpdates";
import { entityScopeTarget, useSyncScopeToEntity } from "@/protoFleet/hooks/useSyncScopeToEntity";
import { usePermissions, useTemperatureUnit } from "@/protoFleet/store";
import { Alert } from "@/shared/assets/icons";
import Button, { variants } from "@/shared/components/Button";
import Callout from "@/shared/components/Callout";
import Header from "@/shared/components/Header";

export default function ContainerPage() {
  const { identifier = "" } = useParams<{ identifier: string }>();
  const navigate = useNavigate();
  const { data, loading, error, notFound, retry } = useContainerOverview(identifier, "container");
  const { sites } = useSitesContext();
  const unit = useTemperatureUnit();
  const canUpdateFrigate = usePermissions().includes(FRIGATE_UPDATE_PERMISSION);
  const frigateUpdates = useFrigateUpdates(identifier, canUpdateFrigate);
  const container = data?.container;
  const equipmentCommand = useEquipmentCommand(identifier, container, retry);
  const alarmCommand = usePlantAlarmAction(identifier, container, retry);
  const plantAlarms = usePlantAlarmErrors(
    identifier,
    String(container?.plant?.observedAt?.seconds ?? ""),
    !!container && hasPlantAlarmSurface(container),
  );
  const canWrite = container?.canControlEquipment === true;
  const target = container ? entityScopeTarget(container.site?.id, sites) : undefined;
  useSyncScopeToEntity(target);
  if (loading)
    return (
      <p role="status" className="p-8">
        Loading container…
      </p>
    );
  if (!data || !container)
    return (
      <div className="flex flex-col gap-4 p-8">
        <Header title={notFound ? "Container not found" : "Couldn't load container"} titleSize="text-heading-300" />
        <p role="alert">
          {notFound
            ? "This container may have been removed or you may no longer have access."
            : error || "No container selected."}
        </p>
        <Button variant={variants.secondary} className="w-fit" text="Retry" onClick={retry} />
      </div>
    );
  const view = buildContainerOverview(data, unit, !!error);
  const equipment = buildEquipmentOverview(container, !!error, unit);
  const hashboardNotice = view.hashboardNotice ? (
    <p role={view.hashboardNotice.role}>{view.hashboardNotice.text}</p>
  ) : null;
  return (
    <>
      <ContainerOverviewLayout
        actions={
          <ContainerActionsMenu
            container={container}
            onSiteChanged={retry}
            onRenamed={retry}
            onFrigateUpdateStarted={frigateUpdates.refresh}
          />
        }
        title={container.name}
        unlocatedNotice={<ContainerUnlocatedHashboards key={identifier} container={container} failed={!!error} />}
        breadcrumb={
          container.site
            ? [
                { label: "Sites", to: "/fleet/sites" },
                { label: container.site.label, to: `/sites/${container.site.id}` },
                { label: container.name },
              ]
            : [{ label: "Buildings", to: "/fleet/buildings" }, { label: container.name }]
        }
        kpis={view.kpis}
        tanks={view.tanks}
        fans={equipment.fans}
        controls={
          equipment.controls.length
            ? equipment.controls.map((control) => ({
                ...control,
                on: !error && canWrite ? equipmentState(container, control.id) : control.on,
                disabled: equipmentCommand.busy || !!error,
                pending: equipmentCommand.pendingName === control.id,
              }))
            : undefined
        }
        onToggleControl={
          canWrite && !error ? (name, enabled) => void equipmentCommand.submit(name, enabled) : undefined
        }
        notice={
          view.stale || error || canUpdateFrigate || hashboardNotice ? (
            <>
              {canUpdateFrigate ? (
                <FrigateUpdatePanel
                  jobs={frigateUpdates.jobs}
                  loading={frigateUpdates.loading}
                  error={frigateUpdates.error}
                  onChanged={frigateUpdates.refresh}
                />
              ) : null}
              {view.stale || error || hashboardNotice ? (
                <div className="flex flex-wrap items-center justify-between gap-3 text-200 text-text-primary-70">
                  {view.stale ? <p role="status">Readings unavailable or stale.</p> : null}
                  {hashboardNotice}
                  {error ? (
                    <div role="alert" className="w-full">
                      <Callout
                        intent="danger"
                        prefixIcon={<Alert />}
                        title="Could not refresh container"
                        subtitle={error}
                        buttonText="Retry"
                        buttonOnClick={retry}
                      />
                    </div>
                  ) : null}
                </div>
              ) : null}
            </>
          ) : undefined
        }
        onSelectTank={(tankId) => navigate(tankPath(identifier, tankId))}
        onSelectModule={(id) => {
          const item = data.modules.find((module) => String(module.ref?.id) === id);
          const destination = item ? modulePath({ ...item, deviceIdentifier: identifier }) : undefined;
          if (destination) navigate(destination);
        }}
        plantControls={
          <div className="flex flex-col gap-2 text-200 text-text-primary-70">
            {equipment.controlsNotice ? <p>{equipment.controlsNotice}</p> : null}
            {equipmentCommand.failed && equipmentCommand.message ? (
              <p role="alert">{equipmentCommand.message}</p>
            ) : null}
            {hasPlantAlarmSurface(container) || alarmCommand.notice || alarmCommand.status ? (
              <PlantAlarmsPanel
                container={container}
                alarms={plantAlarms.alarms}
                alarmsFailed={plantAlarms.failed}
                refreshFailed={!!error}
                command={alarmCommand}
              />
            ) : null}
          </div>
        }
        performance={<ContainerPerformance key={identifier} identifier={identifier} siteId={container.site?.id} />}
      />
    </>
  );
}
