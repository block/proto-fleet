import { Fragment, type ReactNode, useId, useMemo, useState } from "react";
import clsx from "clsx";

import ControllerDiagnostics from "./ControllerDiagnostics";
import { Panel } from "./diagnosticLayout";
import { useControllerDiagnosticsSupported } from "./useControllerDiagnostics";
import { usePowerFeeds } from "./usePowerFeeds";
import { mappingRunActive } from "@/protoOS/api/adapters/feedMapping";
import type { ContainerSettings, TelemetryLevel } from "@/protoOS/api/adapters/types";
import { useTelemetry } from "@/protoOS/api/hooks/useTelemetry";
import { ContainerControlsContext } from "@/protoOS/features/diagnostic/components/ContainerSystem/containerControlsContext";
import ContainerPlantAlarms from "@/protoOS/features/diagnostic/components/ContainerSystem/ContainerPlantAlarms";
import {
  hasControlSurface,
  useContainerSettings,
} from "@/protoOS/features/diagnostic/components/ContainerSystem/containerSettings";
import ContainerSystemControls, {
  type ControlSection,
} from "@/protoOS/features/diagnostic/components/ContainerSystem/ContainerSystemControls";
import ContainerSystemSchematic from "@/protoOS/features/diagnostic/components/ContainerSystem/ContainerSystemSchematic";
import PlantHistory from "@/protoOS/features/diagnostic/components/ContainerSystem/PlantHistory";
import {
  buildCoolingFlowReadings,
  buildSystemSchematicProps,
} from "@/protoOS/features/diagnostic/components/ContainerSystem/systemSchematicProps";
import { useContainerControlWrites } from "@/protoOS/features/diagnostic/components/ContainerSystem/useContainerControlWrites";
import { useFeedMappingState } from "@/protoOS/features/feedMapping/feedMappingContext";
import { useObservationTime } from "@/protoOS/hooks/usePsuObservationTime";
import { asEntityKey, type MetricTelemetry, type PlantHardware, type PlantTelemetry } from "@/protoOS/store/contract";
import { useFlowUnit, useTemperatureUnit } from "@/protoOS/store/hooks/useUI";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { ChevronDown } from "@/shared/assets/icons";
import { variants } from "@/shared/components/Button";
import Dialog from "@/shared/components/Dialog";
import SegmentedControl from "@/shared/components/SegmentedControl";
import StatusCircle from "@/shared/components/StatusCircle";
import type { StatusCircleStatus } from "@/shared/components/StatusCircle/constants";
import Switch from "@/shared/components/Switch";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { countLabel } from "@/shared/utils/countLabel";
import { convertWtoKW, formatPowerKwOrDash } from "@/shared/utils/telemetryFormat";

type DiagnosticTab = "all" | "cooling" | "power" | "alarms" | "controllers";

// Every section reads plant-level telemetry only, so one steady poll serves the whole page.
const PLANT_LEVEL: TelemetryLevel[] = ["miner"];

// Keep the telemetry subscription out of the view so polling state alone does
// not re-render every card.
const DiagnosticsPolling = () => {
  const { error } = useTelemetry({ level: PLANT_LEVEL });
  return error ? (
    <p role="alert" className="mb-6 text-300 text-text-critical">
      Could not refresh container readings. Displayed values may be out of date.
    </p>
  ) : null;
};

const tabs = [
  { key: "all", title: "All" },
  { key: "cooling", title: "Cooling" },
  { key: "power", title: "Power" },
  { key: "alarms", title: "Alarms" },
  { key: "controllers", title: "Controllers" },
];

const cell = "px-3 py-2 text-left align-middle whitespace-nowrap";

const latest = (metric: MetricTelemetry | undefined) => {
  const value = metric?.latest?.value;
  return value !== null && value !== undefined && Number.isFinite(value) ? value : undefined;
};

const decimal = (value: number | undefined, digits = 1) =>
  value === undefined
    ? INACTIVE_PLACEHOLDER
    : value.toLocaleString(undefined, { maximumFractionDigits: digits, minimumFractionDigits: digits });

/** Watts as the shared kW display, so PDUs and outlets read like the rest of the app. */
const formatKilowatts = (watts: number | undefined) =>
  formatPowerKwOrDash(watts === undefined ? null : convertWtoKW(watts));

const formatUnit = (value: number | undefined, unit: string, digits = 1) =>
  value === undefined ? INACTIVE_PLACEHOLDER : `${decimal(value, digits)} ${unit}`;

/**
 * One number for a three-phase reading: the mean of the line voltages, or the total of the phase
 * currents.
 */
const phaseReading = (values: (number | undefined)[], unit: string, combine: "mean" | "sum", digits = 1) => {
  const known = values.filter((value): value is number => value !== undefined);
  if (known.length === 0 || (combine === "sum" && known.length < values.length)) return INACTIVE_PLACEHOLDER;
  const total = known.reduce((sum, value) => sum + value, 0);
  return formatUnit(combine === "mean" ? total / known.length : total, unit, digits);
};

const phaseLabel = (phase: string | undefined) => {
  const letter = phase?.replace(/^PHASE_/, "");
  return letter && letter !== "UNSPECIFIED" ? letter : undefined;
};

type PowerFeed = {
  id: string;
  enabled: boolean | undefined;
  faulted: boolean;
  /** The module this outlet powers, such as T2-M07, when the controller map names it. */
  module?: string;
  phase?: string;
  power?: number;
  current?: number;
  voltage?: number;
  lineVoltages: (number | undefined)[];
  phaseCurrents: (number | undefined)[];
};

type PowerComponent = { hardware: PlantHardware; telemetry: PlantTelemetry | undefined; feeds: PowerFeed[] };

const feedEnabled = (state: string | undefined) =>
  state === "POWER_FEED_STATE_ENABLED" ? true : state === "POWER_FEED_STATE_DISABLED" ? false : undefined;

const useContainerDiagnostics = () => {
  const topology = useMinerStore((state) => state.hardware.topology);
  const plantHardware = useMinerStore((state) => state.hardware.plant);
  const plantTelemetry = useMinerStore((state) => state.telemetry.plant);
  const fanHardware = useMinerStore((state) => state.hardware.fans);
  const rollups = useMinerStore((state) => state.telemetry.rollupsByEntity);

  return useMemo(() => {
    if (topology?.kind !== "container") return undefined;
    const plantEntry = [...plantHardware.entries()].find(([, hardware]) => hardware.kind === "plant");
    const plant = plantEntry ? plantTelemetry.get(plantEntry[0]) : undefined;
    const tanks = [...topology.tanks.values()].sort((a, b) => (a.slot ?? Infinity) - (b.slot ?? Infinity));
    const fans = [...fanHardware.values()].filter((fan) => fan.ref.owner.kind === "container");
    const phases = [...plantHardware.entries()]
      .filter(([, hardware]) => hardware.kind === "phase")
      .map(([id, hardware]) => ({ hardware, telemetry: plantTelemetry.get(id) }))
      .sort((a, b) => a.hardware.name.localeCompare(b.hardware.name));
    // Boards report the outlet that feeds them, which names the module on each outlet.
    const feedModules = new Map<string, string>();
    for (const board of topology.hashboards.values()) {
      const module = board.moduleId ? topology.modules.get(board.moduleId) : undefined;
      const tank = module?.tankId ? topology.tanks.get(module.tankId) : undefined;
      const slot = module?.location?.moduleSlot;
      if (board.powerFeedId && tank?.slot !== undefined && slot !== undefined) {
        feedModules.set(board.powerFeedId, `T${tank.slot}-M${String(slot).padStart(2, "0")}`);
      }
    }
    const powerFeeds = [...plantHardware.entries()]
      .filter(([, hardware]) => hardware.kind === "powerFeed")
      .map(([id, hardware]): PowerFeed => {
        const telemetry = plantTelemetry.get(id);
        return {
          id: hardware.name,
          enabled: feedEnabled(telemetry?.operatingState),
          faulted: telemetry?.health === "fault",
          module: feedModules.get(hardware.name),
          phase: phaseLabel(telemetry?.phase),
          power: latest(telemetry?.totalPower),
          current: latest(telemetry?.current),
          voltage: latest(telemetry?.voltage),
          lineVoltages: [telemetry?.voltageAb, telemetry?.voltageBc, telemetry?.voltageCa].map(latest),
          phaseCurrents: [telemetry?.currentA, telemetry?.currentB, telemetry?.currentC].map(latest),
        };
      });
    // The controller does not attribute outlets to a PDU; CT1 names them
    // "<pdu>-outlet-NN", so the PDU's reported ID is the outlet prefix.
    const powerComponents: PowerComponent[] = [...plantHardware.entries()]
      .filter(([, hardware]) => hardware.kind === "distribution")
      .map(([id, hardware]) => ({
        hardware,
        telemetry: plantTelemetry.get(id),
        feeds: powerFeeds.filter((feed) => feed.id.startsWith(`${hardware.name}-`)),
      }));
    return {
      topology,
      plant,
      tanks,
      fans,
      phases,
      powerComponents,
      rollups,
      containerRollup: rollups.get(asEntityKey(topology.containerId)),
    };
  }, [fanHardware, plantHardware, plantTelemetry, rollups, topology]);
};

type ContainerDiagnostics = NonNullable<ReturnType<typeof useContainerDiagnostics>>;

const COOLING_SECTIONS: ControlSection[] = ["pump", "cooler", "fanReversal", "airConditioners"];
// The card grid the plant controls share; a section with one card takes one column.
const CONTROL_GRID = "grid gap-4 tablet:grid-cols-2 laptop:grid-cols-3";

type SettingsState = ReturnType<typeof useContainerSettings>;
const NO_SETTINGS: ContainerSettings = { supported: false, controls: [], setpoints: [] };

// One form for every plant control on the page: the Cooling and Power cards share its write queue,
// so a write waits for the previous one's confirming read whichever section sent it, and they show
// the same read. It seeds empty and adopts the controls read when it lands.
const PlantControlsProvider = ({
  settings: { loaded, update },
  children,
}: {
  settings: SettingsState;
  children: ReactNode;
}) => {
  const form = useContainerControlWrites({
    settings: loaded?.settings ?? NO_SETTINGS,
    settingsRequestedAtMs: loaded?.requestedAtMs ?? 0,
    settingsRequestId: loaded?.requestId ?? 0,
    onRead: update,
  });
  return <ContainerControlsContext.Provider value={form}>{children}</ContainerControlsContext.Provider>;
};

// The plant controls that act on the cooling loop, laid out under the schematic they affect.

const CoolingControls = ({ settings: { loaded, error, supported, update } }: { settings: SettingsState }) => {
  if (!supported) return null;
  if (error)
    return (
      <p role="alert" className="text-intent-critical-fill">
        {error}
      </p>
    );
  if (!loaded)
    return (
      <p role="status" className="text-300 text-text-primary-70">
        Loading cooling controls…
      </p>
    );
  if (!hasControlSurface(loaded.settings)) return null;
  return (
    <div className={CONTROL_GRID}>
      <ContainerSystemControls
        sections={COOLING_SECTIONS}
        settings={loaded.settings}
        settingsRequestedAtMs={loaded.requestedAtMs}
        settingsRequestId={loaded.requestId}
        onRead={update}
      />
    </div>
  );
};

// The main circuit breaker acts on the whole container's power, and lighting is not part of the
// cooling loop, so both sit with the power feeds. The Cooling section reports the controls read's
// loading and errors; this only adds the cards.
const WHOLE_CONTAINER_SECTIONS: ControlSection[] = ["breaker", "lights"];
const WholeContainerControls = ({ settings: { loaded, update } }: { settings: SettingsState }) => {
  if (!loaded) return null;
  const { settings } = loaded;
  if (settings.mainCircuitBreaker === undefined && !settings.controls.some((item) => item.name === "tank_led_light"))
    return null;
  return (
    <ContainerSystemControls
      sections={WHOLE_CONTAINER_SECTIONS}
      settings={settings}
      settingsRequestedAtMs={loaded.requestedAtMs}
      settingsRequestId={loaded.requestId}
      onRead={update}
    />
  );
};

type CoolingView = "diagram" | "table";
const COOLING_VIEWS: Array<{ key: CoolingView; title: string }> = [
  { key: "diagram", title: "Diagram" },
  { key: "table", title: "Table" },
];

const CoolingDiagnostics = ({ data, settings }: { data: ContainerDiagnostics; settings: SettingsState }) => {
  const unit = useTemperatureUnit();
  const flowUnit = useFlowUnit();
  const fanTelemetry = useMinerStore((state) => state.telemetry.fans);
  const nowMs = useObservationTime(data.fans.some((fan) => fanTelemetry.get(fan.ref.id)?.observedAtMs !== undefined));
  const [view, setView] = useState<CoolingView>("diagram");
  const plant = data.plant;
  const source = useMemo(
    () => ({
      plant,
      fans: data.fans,
      fanTelemetry,
      tanks: data.tanks,
      temperatureUnit: unit,
      flowUnit,
      nowMs,
    }),
    [plant, data.fans, data.tanks, fanTelemetry, unit, flowUnit, nowMs],
  );
  const schematic = useMemo(() => buildSystemSchematicProps(source), [source]);
  const readings = useMemo(() => buildCoolingFlowReadings(source), [source]);
  return (
    <section aria-labelledby="cooling-title">
      <div className="mb-6 flex items-center justify-between gap-4">
        <h2 id="cooling-title" className="text-heading-200">
          Cooling
        </h2>
        <SegmentedControl
          segments={COOLING_VIEWS}
          initialSegmentKey="diagram"
          onSelect={(key) => setView(key as CoolingView)}
        />
      </div>
      {view === "diagram" ? (
        <ContainerSystemSchematic {...schematic} className="mb-4" />
      ) : (
        <Panel className="mb-4">
          <dl aria-label="Cooling readings" className="divide-y divide-border-5">
            {readings.map(({ label, value }) => (
              <div key={label} className="flex items-center justify-between gap-4 py-3 first:pt-0 last:pb-0">
                <dt className="text-300 text-text-primary-70">{label}</dt>
                <dd className="text-emphasis-300 tabular-nums">{value}</dd>
              </div>
            ))}
          </dl>
        </Panel>
      )}
      <CoolingControls settings={settings} />
    </section>
  );
};

type PowerStatus = "Online" | "Offline" | "Fault" | "Unknown";

const distributionStatus = (telemetry: PlantTelemetry | undefined): PowerStatus => {
  if (telemetry?.health === "fault") return "Fault";
  if (telemetry?.powered === false || telemetry?.health === "offline" || telemetry?.activeFeedCount === 0) {
    return "Offline";
  }
  if (telemetry?.powered === true || (telemetry?.activeFeedCount ?? 0) > 0) return "Online";
  return "Unknown";
};

const powerStatusColors: Record<PowerStatus, StatusCircleStatus> = {
  Online: "normal",
  Offline: "inactive",
  Fault: "error",
  Unknown: "pending",
};

const StatusDot = ({ name, status }: { name: string; status: PowerStatus }) => (
  <span role="img" aria-label={`${name} status: ${status}`} title={status} className="flex shrink-0">
    <StatusCircle status={powerStatusColors[status]} variant="simple" width="w-2" removeMargin />
  </span>
);

const outletName = (feed: PowerFeed, pdu: string) => {
  const rest = feed.id.slice(pdu.length + 1);
  const number = rest.match(/^outlet-(\d+)$/)?.[1];
  return number ? `Outlet ${number}` : rest;
};

const outletStatus = (feed: PowerFeed): PowerStatus =>
  feed.faulted ? "Fault" : feed.enabled === undefined ? "Unknown" : feed.enabled ? "Online" : "Offline";

const statusNote = (status: PowerStatus) => (status === "Online" ? undefined : status);

// A PDU that is not online says so; an online PDU with some outlets off says how many.
const pduNote = (status: PowerStatus, feeds: PowerFeed[]) => {
  const off = feeds.filter((feed) => feed.enabled === false).length;
  return statusNote(status) ?? (off > 0 && off < feeds.length ? `${off} of ${feeds.length} off` : undefined);
};

const feedPowerState = (feeds: PowerFeed[]) => ({
  on: feeds.length > 0 && feeds.every((feed) => feed.enabled === true),
  known: feeds.length > 0 && feeds.every((feed) => feed.enabled !== undefined),
});

// A switch change waiting for confirmation: the direction the switch moves to,
// and the outlets that are not in that state yet.
type FeedConfirmation = {
  on: boolean;
  ids: string[];
  label: string;
  generation: number;
  /** Set for one outlet: the module it powers, or undefined when the map does not name it. */
  outlet?: { module?: string };
};

const headerCell = clsx(cell, "font-normal");

// One row per power source. The first cell carries the expand control, the status dot, the
// name, and a short note; the readings follow and the switch closes the row.
const PowerRow = ({
  name,
  status,
  note,
  depth = 0,
  expand,
  readings,
  children,
}: {
  name: string;
  status: PowerStatus;
  note?: string;
  /** Outlet rows sit one level under their PDU. */
  depth?: 0 | 1;
  /** Shows a control that opens this source's outlets in the row group with this id. */
  expand?: { open: boolean; controls: string; onToggle: () => void };
  readings: { power: string; current: string; voltage: string };
  children: ReactNode;
}) => (
  <tr className="border-t border-border-10">
    <td className={cell}>
      <span className={clsx("flex min-w-0 items-center gap-2", depth === 1 && "pl-4 tablet:pl-8")}>
        {expand ? (
          <button
            type="button"
            aria-label={`${name} outlets`}
            aria-expanded={expand.open}
            aria-controls={expand.controls}
            onClick={expand.onToggle}
            className="-ml-2 flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-sm focus-visible:outline-2 focus-visible:outline-core-accent-fill"
          >
            <ChevronDown
              width="w-3"
              className={clsx("text-text-primary-70 transition-transform", !expand.open && "-rotate-90")}
            />
          </button>
        ) : null}
        <StatusDot name={name} status={status} />
        {/* The note sits beside the name where there is room and under it on phones. */}
        <span className="flex min-w-0 flex-col tablet:flex-row tablet:items-baseline tablet:gap-3">
          <span className="truncate">{name}</span>
          {note ? <span className="truncate text-text-primary-70 tablet:shrink-0">{note}</span> : null}
        </span>
      </span>
    </td>
    <td className={cell}>
      <span className="flex flex-col">
        <span>{readings.power}</span>
        {/* Phones fold current and voltage under power; their columns return from tablet up. */}
        {readings.current !== INACTIVE_PLACEHOLDER || readings.voltage !== INACTIVE_PLACEHOLDER ? (
          <span className="whitespace-normal text-text-primary-50 tablet:hidden">
            {readings.current} · {readings.voltage}
          </span>
        ) : null}
      </span>
    </td>
    <td className={clsx(cell, "hidden tablet:table-cell")}>{readings.current}</td>
    <td className={clsx(cell, "hidden tablet:table-cell")}>{readings.voltage}</td>
    <td className={clsx(cell, "text-right")}>{children}</td>
  </tr>
);

const PowerDiagnostics = ({ data, settings }: { data: ContainerDiagnostics; settings: SettingsState }) => {
  const power = usePowerFeeds();
  const [confirmation, setConfirmation] = useState<FeedConfirmation>();
  const generation = useMinerStore((state) => state.connectionGeneration);
  // An outlet mapping run switches outlets itself, so the operator's switches wait for it.
  const mappingActive = mappingRunActive(useFeedMappingState()?.run);
  const allFeeds = data.powerComponents.flatMap((component) => component.feeds);
  const all = feedPowerState(allFeeds);
  // A switch reads on only when all its outlets are on, so it moves to off only
  // from that state. From off or partly off it moves to on. Outlets already in
  // the target state are left alone.
  const requestPower = (feeds: PowerFeed[], label: string, outlet?: FeedConfirmation["outlet"]) => {
    const on = !feedPowerState(feeds).on;
    const ids = feeds.filter((feed) => feed.enabled === !on).map((feed) => feed.id);
    if (ids.length) setConfirmation({ on, ids, label, generation, outlet });
  };
  // One PDU's outlets are open at a time, directly under that PDU.
  const [openPdu, setOpenPdu] = useState<string>();
  const outletsId = useId();
  const outletTarget = confirmation?.outlet
    ? confirmation.outlet.module
      ? `module ${confirmation.outlet.module}`
      : "the module on this outlet"
    : undefined;
  const outlets = (count: number) => countLabel(count, "outlet");
  const plant = data.plant;
  const containerStatus: PowerStatus = plant?.powered === undefined ? "Unknown" : plant.powered ? "Online" : "Offline";
  const locked = !power.supported || power.pending || mappingActive;
  const confirm = () => {
    if (!confirmation) return;
    setConfirmation(undefined);
    if (useMinerStore.getState().connectionGeneration === confirmation.generation) {
      void power.setFeeds(confirmation.ids, confirmation.on);
    }
  };
  // The container's current and voltage come from its phases, A / B / C.
  const phases = data.phases;
  return (
    <section aria-labelledby="power-diagnostics-title">
      <h2 id="power-diagnostics-title" className="mb-6 text-heading-200">
        Power
      </h2>
      {power.error ? (
        <p role="alert" className="mb-4 text-intent-critical-fill">
          {power.error}
        </p>
      ) : null}
      {mappingActive ? (
        <p className="mb-4 text-300 text-text-primary-70">
          Outlet mapping is running. PDU switches are locked until it finishes.
        </p>
      ) : null}
      <Panel>
        <div className="-mx-3 overflow-x-auto">
          <table className="w-full table-fixed text-300 tabular-nums">
            <colgroup>
              <col className="w-[50%] tablet:w-[34%]" />
              <col className="w-[34%] tablet:w-[18%]" />
              <col className="w-0 tablet:w-[18%]" />
              <col className="w-0 tablet:w-[18%]" />
              <col className="w-[16%] tablet:w-[12%]" />
            </colgroup>
            <thead className="text-text-primary-70">
              <tr>
                <th scope="col" className={headerCell}>
                  Source
                </th>
                <th scope="col" className={headerCell}>
                  Power
                </th>
                <th scope="col" className={clsx(headerCell, "hidden tablet:table-cell")}>
                  Current
                </th>
                <th scope="col" className={clsx(headerCell, "hidden tablet:table-cell")}>
                  Voltage
                </th>
                <th scope="col" className={clsx(headerCell, "text-right")}>
                  <span className="sr-only">Switch</span>
                </th>
              </tr>
            </thead>
            <tbody>
              <PowerRow
                name="Container"
                status={containerStatus}
                note={statusNote(containerStatus) ?? (data.powerComponents.length > 0 ? "All PDUs" : undefined)}
                readings={{
                  // Facility power, as on Home: mining plus pump and dry cooler overhead.
                  power: formatKilowatts(latest(plant?.facilityPower)),
                  current: phaseReading(
                    phases.map(({ telemetry }) => latest(telemetry?.current)),
                    "A",
                    "sum",
                  ),
                  voltage: phaseReading(
                    phases.map(({ telemetry }) => latest(telemetry?.voltage)),
                    "V",
                    "mean",
                  ),
                }}
              >
                {data.powerComponents.length > 0 ? (
                  <Switch
                    ariaLabel="All PDUs power"
                    checked={all.on}
                    disabled={locked || !all.known}
                    setChecked={() => requestPower(allFeeds, "all PDUs")}
                  />
                ) : null}
              </PowerRow>
            </tbody>
            {data.powerComponents.map(({ hardware, telemetry, feeds }) => {
              const name = hardware.name;
              const state = feedPowerState(feeds);
              const status = distributionStatus(telemetry);
              const open = openPdu === name && feeds.length > 0;
              const regionId = `${outletsId}-${name}`;
              return (
                <Fragment key={telemetry?.componentId ?? name}>
                  <tbody>
                    <PowerRow
                      name={name}
                      status={status}
                      note={pduNote(status, feeds) ?? (feeds.length > 0 ? outlets(feeds.length) : undefined)}
                      expand={
                        feeds.length > 0
                          ? { open, controls: regionId, onToggle: () => setOpenPdu(open ? undefined : name) }
                          : undefined
                      }
                      readings={{
                        power: formatKilowatts(latest(telemetry?.totalPower)),
                        current: phaseReading(
                          [telemetry?.currentA, telemetry?.currentB, telemetry?.currentC].map(latest),
                          "A",
                          "sum",
                        ),
                        voltage: phaseReading(
                          [telemetry?.voltageAb, telemetry?.voltageBc, telemetry?.voltageCa].map(latest),
                          "V",
                          "mean",
                        ),
                      }}
                    >
                      <Switch
                        ariaLabel={`${name} power`}
                        checked={state.on}
                        disabled={locked || !state.known}
                        setChecked={() => requestPower(feeds, name)}
                      />
                    </PowerRow>
                  </tbody>
                  {open ? (
                    <tbody id={regionId} aria-label={`${name} outlets`}>
                      {feeds.map((feed) => {
                        const outlet = outletStatus(feed);
                        const outletLabel = outletName(feed, name);
                        const exception = outlet === "Fault" || outlet === "Unknown" ? outlet : undefined;
                        const hasLines = feed.lineVoltages.some((value) => value !== undefined);
                        return (
                          <PowerRow
                            key={feed.id}
                            depth={1}
                            name={feed.module ?? outletLabel}
                            status={outlet}
                            note={feed.module ? [outletLabel, exception].filter(Boolean).join(" · ") : exception}
                            readings={{
                              power: formatKilowatts(feed.power),
                              current: formatUnit(feed.current, "A"),
                              voltage: hasLines
                                ? phaseReading(feed.lineVoltages, "V", "mean", 0)
                                : formatUnit(feed.voltage, "V", 0),
                            }}
                          >
                            <Switch
                              ariaLabel={`${feed.id} power`}
                              checked={feed.enabled === true}
                              disabled={locked || feed.enabled === undefined}
                              setChecked={() =>
                                requestPower([feed], `${outletLabel} on ${name}`, { module: feed.module })
                              }
                            />
                          </PowerRow>
                        );
                      })}
                    </tbody>
                  ) : null}
                </Fragment>
              );
            })}
          </table>
        </div>
      </Panel>
      {/* The whole-container switches, under the feeds. `empty:hidden` drops the gap when there are none. */}
      <div className={clsx("mt-4 empty:hidden", CONTROL_GRID)}>
        <WholeContainerControls settings={settings} />
      </div>
      {confirmation && confirmation.generation === generation ? (
        <Dialog
          title={`${confirmation.on ? "Power on" : "Power off"} ${confirmation.label}?`}
          subtitle={
            outletTarget
              ? confirmation.on
                ? `This restores line power to ${outletTarget}. It will boot.`
                : `This cuts line power to ${outletTarget}. It stops hashing and stays off until the outlet is powered on again.`
              : confirmation.on
                ? `This restores line power to ${outlets(confirmation.ids.length)} on ${confirmation.label}. Modules on those outlets will boot.`
                : `This cuts line power to ${outlets(confirmation.ids.length)} on ${confirmation.label}. Modules on those outlets stop hashing and stay off until the outlets are powered on again.`
          }
          manageFocus
          preventScroll
          onDismiss={() => setConfirmation(undefined)}
          buttons={[
            { text: "Cancel", variant: variants.secondary, onClick: () => setConfirmation(undefined) },
            {
              text: confirmation.on ? "Power on" : "Power off",
              variant: confirmation.on ? variants.primary : variants.danger,
              disabled: locked,
              onClick: confirm,
            },
          ]}
        />
      ) : null}
    </section>
  );
};

// The alarm actions need the controls response to know what this controller supports.
const AlarmsDiagnostics = ({ settings }: { settings: SettingsState }) => {
  return (
    <section aria-labelledby="alarms-diagnostics-title">
      <h2 id="alarms-diagnostics-title" className="mb-6 text-heading-200">
        Alarms
      </h2>
      <Panel>
        <ContainerPlantAlarms settings={settings.loaded?.settings ?? {}} />
        <PlantHistory />
      </Panel>
    </section>
  );
};

const ContainerDiagnosticView = ({ className }: { className?: string }) => {
  const [selectedTab, setSelectedTab] = useState<DiagnosticTab>("all");
  const data = useContainerDiagnostics();
  // One controls read serves both the cooling cards and the alarm actions.
  const settings = useContainerSettings();
  const controllersSupported = useControllerDiagnosticsSupported();
  const polling = <DiagnosticsPolling />;
  if (!data)
    return (
      <div className={clsx("w-full p-4 tablet:p-10", className)}>
        {polling}
        <p role="status">Loading container systems…</p>
      </div>
    );
  const show = (tab: Exclude<DiagnosticTab, "all">) => selectedTab === "all" || selectedTab === tab;
  return (
    <div className={clsx("w-full p-4 tablet:p-10", className)} data-testid="container-diagnostics">
      {polling}
      <div className="mb-10 flex flex-col items-start justify-between gap-4 tablet:flex-row tablet:items-center">
        <h1 className="text-heading-300">Systems</h1>
        <div className="max-w-full overflow-x-auto">
          <SegmentedControl
            ariaLabel="Systems sections"
            segments={controllersSupported ? tabs : tabs.filter((tab) => tab.key !== "controllers")}
            initialSegmentKey="all"
            onSelect={(key) => setSelectedTab(key as DiagnosticTab)}
          />
        </div>
      </div>
      {/*
        The sections that write to the controller stay mounted and are only hidden by the tabs, so a
        write in flight, its confirming read, and a pending re-read survive a tab change. The gap
        layout ignores hidden sections. The Controllers section only reads, so it mounts on demand.
      */}
      <PlantControlsProvider settings={settings}>
        <div className="flex flex-col gap-12">
          <div hidden={!show("cooling")}>
            <CoolingDiagnostics data={data} settings={settings} />
          </div>
          <div hidden={!show("power")}>
            <PowerDiagnostics data={data} settings={settings} />
          </div>
          <div hidden={!show("alarms")}>
            <AlarmsDiagnostics settings={settings} />
          </div>
          {show("controllers") ? <ControllerDiagnostics /> : null}
        </div>
      </PlantControlsProvider>
    </div>
  );
};

export default ContainerDiagnosticView;
