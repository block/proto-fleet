import "./HashboardTemperature.css";
import { type ComponentProps, useMemo, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import clsx from "clsx";
import AsicTable from "./Asic/AsicTableWrapper";
import { AsicMetricProvider, type SelectedMetric } from "./AsicMetricContext";
import BoardHistorySection from "./BoardHistorySection";
import FitBoardView from "./FitBoardView";
import HashboardSelector from "./HashboardSelector";
import PerformanceTestsPanel from "./PerformanceTestsPanel";
import { useTelemetry } from "@/protoOS/api";
import { uniquePerformanceSerial } from "@/protoOS/api/adapters/performanceTests";
import LocationBreadcrumb from "@/protoOS/components/LocationBreadcrumb/LocationBreadcrumb";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import {
  type Rail,
  type RailEnd,
  type RailReading,
  useHashboardLayout,
} from "@/protoOS/features/diagnostic/hashboardLayout";
import {
  convertAndFormatMeasurement,
  convertValueUnits,
  formatValue,
  HashboardData,
  type Measurement,
  temperatureDisplayUnit,
  type TemperatureUnit,
  useHashboardsHardware,
  useMinerHashboard,
  useMinerStore,
  useTemperatureUnit,
} from "@/protoOS/store";
import { efficiencyValue } from "@/protoOS/store/utils/efficiency";
import { Alert, ArrowRight, Dismiss } from "@/shared/assets/icons";
import type { ButtonProps } from "@/shared/components/ButtonGroup";
import Callout from "@/shared/components/Callout";
import Header from "@/shared/components/Header";
import { PopoverProvider } from "@/shared/components/Popover";
import SegmentedControl from "@/shared/components/SegmentedControl";
import Stats from "@/shared/components/Stats";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

const pagePadX = "px-6 tablet:px-10 laptop:px-14";
const pageMarginX = "mx-6 tablet:mx-10 laptop:mx-14";

/** A horizontal rule with label chips sitting on top of it. */
const railChrome =
  "relative flex items-center font-mono text-mono-text-50 text-text-primary-50 before:absolute before:top-[50%] before:left-0 before:h-[1px] before:w-full before:bg-border-5";
const railChip = "relative bg-surface-base";

/** Latest reading for each rail temperature, keyed the way rails refer to them. */
type RailReadings = Record<RailReading, Measurement | undefined>;

type HashboardRailProps = {
  rail: Rail;
  identifier?: string;
  serialNumber?: string;
  readings: RailReadings;
  temperatureUnit: TemperatureUnit;
};

/**
 * A labelled rail running alongside the ASIC grid. Which edge names appear and
 * which temperature each end shows come from the device's layout descriptor.
 */
const HashboardRail = ({ rail, identifier, serialNumber, readings, temperatureUnit }: HashboardRailProps) => {
  const endText = (end: RailEnd) => {
    const measurement = readings[end.reading];

    return measurement
      ? `${end.label} ${convertAndFormatMeasurement(measurement, temperatureDisplayUnit(temperatureUnit), false)}`
      : end.label;
  };

  return (
    <div className={`${railChrome} justify-between`}>
      <div className={`asic-board-rail-chip ${railChip} pr-4`}>{endText(rail.left)}</div>
      {identifier ? (
        <div className={`asic-board-serial asic-board-rail-chip ${railChip} px-4`}>
          {identifier}
          {serialNumber ? <span className="asic-board-upper-serial"> · S/N {serialNumber}</span> : null}
        </div>
      ) : serialNumber ? (
        <div className={`asic-board-serial asic-board-lower-serial asic-board-rail-chip ${railChip}`}>
          S/N {serialNumber}
        </div>
      ) : null}
      <div className={`asic-board-rail-chip ${railChip} pl-4`}>{endText(rail.right)}</div>
    </div>
  );
};

type HashboardTemperatureProps = {
  serial: string;
  /** The last refresh failed, so the readings shown are not current. */
  readingsStale?: boolean;
  onClose?: () => void;
  onSelectBoard?: (serial: string) => void;
};

const HashboardTemperature = ({ serial, readingsStale = false, onClose, onSelectBoard }: HashboardTemperatureProps) => {
  const temperatureUnit = useTemperatureUnit();
  const layout = useHashboardLayout();
  const [showPopover, setShowPopover] = useState<string | undefined>(undefined);
  const [selectedMetric, setSelectedMetric] = useState<SelectedMetric>("temperature");

  const navigate = useNavigate();
  const { search } = useLocation();

  // Fetch latest telemetry data with polling
  // TODO: [STORE_REFACTOR] Telemetry API will give include miner and hashboard level data when we specify level=asic
  // We have another polling call in parent component KpiLayout.  If we want to remove extra requests we could add some logic to useTelemetry
  // so that the keeps track of the polling requests somehow and only lets the most specific one (level=asic) poll
  useTelemetry({
    level: ["asic"],
  });

  const close =
    onClose ??
    (() => {
      navigate({ pathname: "..", search }, { relative: "path" });
    });

  // Get hashboard data from store
  const hashboard = useMinerHashboard(serial);
  const { adapter, isFleetHosted } = useMinerHosting();

  // Subscribe only to hardware slice to avoid telemetry updates triggering hashboardList recomputation
  const hardwareHashboards = useHashboardsHardware();
  const topology = useMinerStore((state) => state.hardware.topology);
  const currentBoard = useMemo(
    () => [...(topology?.hashboards.values() ?? [])].find((board) => board.identity.value === serial),
    [topology, serial],
  );

  const connectionGeneration = useMinerStore((state) => state.connectionGeneration);
  const boards = useMinerStore((state) => state.hardware.hashboards);
  const reportedSerial =
    currentBoard?.identity.kind === "mac" ? boards.get(currentBoard.id)?.serialNumber?.trim() : undefined;
  const boardSerial = useMemo(() => {
    if (!adapter?.performanceTests || isFleetHosted || currentBoard?.identity.kind !== "mac") return;
    return uniquePerformanceSerial(
      currentBoard.identity.value,
      Array.from(boards.values(), (board) => ({
        macAddress: board.identity.kind === "mac" ? board.identity.value : undefined,
        serial: board.serialNumber,
      })),
    );
  }, [adapter, isFleetHosted, currentBoard, boards]);

  // Memoize hashboard list - only recreate when hardware changes, not on telemetry updates
  const hashboardList = useMemo(() => {
    if (topology?.kind === "container") {
      return [...topology.hashboards.values()]
        .filter((board) => currentBoard && board.moduleId === currentBoard.moduleId)
        .sort((a, b) => (a.location?.slot ?? Infinity) - (b.location?.slot ?? Infinity))
        .map((board) => ({
          serial: board.identity.value,
          name: board.moduleId ? layout.card.title(board.location?.slot) : board.identity.value,
        }));
    }
    return hardwareHashboards
      .filter((h): h is HashboardData & { slot: number } => !!h.slot)
      .sort((a, b) => a.slot - b.slot)
      .map((board) => ({ serial: board.serial, name: `Hashboard ${board.slot}` }));
  }, [hardwareHashboards, topology, currentBoard, layout]);

  const stats = useMemo(() => {
    const efficiency = efficiencyValue(
      convertValueUnits(hashboard?.power?.latest, "W")?.value ?? undefined,
      convertValueUnits(hashboard?.hashrate?.latest, "TH/s")?.value ?? undefined,
      hashboard?.efficiency?.latest?.value,
    );
    const measurements = {
      averageAsicTemperature: convertValueUnits(
        hashboard?.averageAsicTemperature?.latest,
        temperatureDisplayUnit(temperatureUnit),
      ),
      maximumAsicTemperature: convertValueUnits(
        hashboard?.maximumAsicTemperature?.latest,
        temperatureDisplayUnit(temperatureUnit),
      ),
      power: convertValueUnits(hashboard?.power?.latest, "kW"),
      hashrate: convertValueUnits(hashboard?.hashrate?.latest, "TH/s"),
      efficiency: efficiency === null ? undefined : { value: efficiency, units: "J/TH" as const },
    };
    return layout.detailStats.map(({ metric, label }) => ({
      label,
      value: metric === "efficiency" && efficiency === null ? INACTIVE_PLACEHOLDER : formatValue(measurements[metric]),
      units: measurements[metric]?.units,
    }));
  }, [hashboard, layout, temperatureUnit]);

  // Rail temperatures. Where each reading surfaces depends on airflow direction,
  // which the layout descriptor encodes: rigs run front-to-rear (one rail, inlet
  // and outlet at opposite ends), container modules run bottom-to-top (outlet
  // across the top rail, inlet across the bottom).
  const railReadings: RailReadings = {
    inlet: hashboard?.inletTemperature?.latest,
    outlet: hashboard?.outletTemperature?.latest,
  };

  const statsSection = (
    <div
      className={clsx("max-w-screen overflow-visible overflow-x-auto", readingsStale && "opacity-50")}
      data-testid="hashboard-stats"
    >
      <div className={`${pagePadX} phone:mx-6 phone:!px-0`}>
        <Stats stats={stats} grid={layout.detailStatsGrid} size="medium" gap="gap-10" padding="pb-4" />
      </div>
    </div>
  );

  const topRail = (
    <HashboardRail
      rail={layout.rails.top}
      identifier={serial}
      serialNumber={reportedSerial}
      readings={railReadings}
      temperatureUnit={temperatureUnit}
    />
  );
  const table = (
    <AsicMetricProvider selectedMetric={selectedMetric}>
      <AsicTable hashboardSerialNumber={serial} showPopover={showPopover} setShowPopover={setShowPopover} />
    </AsicMetricProvider>
  );

  const headerProps = {
    className: "top-0 z-10 items-center border-b border-border-5 bg-surface-base px-4",
    centerButton: true,
    icon: layout.headerIcon === "back" ? <ArrowRight className="rotate-180" width="w-5" /> : <Dismiss width="w-3.5" />,
    iconAriaLabel:
      layout.headerIcon === "back"
        ? currentBoard?.moduleId
          ? "Back to module"
          : "Back to hashboards"
        : "Close hashboards",
    iconVariant: "textOnly",
    iconTextColor: "text-text-primary",
    iconOnClick: close,
    inline: true,
    title: "Hashboards",
    titleSize: layout.headerTitleSize,
    buttons: [{ text: "Done", variant: "primary", onClick: close }],
  } satisfies ComponentProps<typeof Header> & { buttons: [ButtonProps] };

  const location = (
    <>
      {topology?.kind === "container" && currentBoard ? (
        <div
          className="asic-board-breadcrumb flex min-w-0 items-center gap-2"
          role="group"
          aria-label="Board location"
          tabIndex={0}
        >
          <LocationBreadcrumb
            topology={topology}
            moduleId={currentBoard.moduleId}
            board={currentBoard}
            breadcrumbClassName="asic-board-breadcrumb-nav"
          />
        </div>
      ) : null}
      <div className="shrink-0">
        <PopoverProvider>
          <HashboardSelector
            hashboardList={hashboardList}
            currentHashboard={serial}
            onSelect={onSelectBoard}
            headingSize={topology?.kind === "container" ? "compact" : "base"}
          />
        </PopoverProvider>
      </div>
    </>
  );

  const staleAlert = readingsStale ? (
    <div role="alert" className={clsx("asic-board-stale-alert pb-8", pagePadX)}>
      <Callout
        intent="warning"
        prefixIcon={<Alert />}
        title="Could not refresh ASIC readings."
        subtitle="Showing the last readings received. Retrying automatically."
      />
    </div>
  ) : null;

  const metricControlProps = layout.fitBoardToScreen
    ? {
        variant: "wrapping" as const,
        className: "asic-board-metric-tabs",
        segmentClassName: "asic-board-metric-segment",
      }
    : undefined;
  const metrics = (
    <SegmentedControl
      {...metricControlProps}
      initialSegmentKey={selectedMetric}
      segments={[
        { key: "temperature", label: "Temperature", unit: temperatureDisplayUnit(temperatureUnit) },
        { key: "hashrate", label: "Hashrate", unit: "GH/s" },
        { key: "frequency", label: "Frequency", unit: "MHz" },
        { key: "voltage", label: "Voltage", unit: "mV" },
      ].map(({ key, label, unit }) => ({
        key,
        title: (
          <>
            {label} <span className="asic-board-metric-unit">({unit})</span>
          </>
        ),
      }))}
      onSelect={(metric) => setSelectedMetric(metric as SelectedMetric)}
    />
  );

  const boardLabel = (
    <div className={clsx(pagePadX, "mb-5")}>
      {hashboard?.board ? (
        <div className={clsx(railChrome, "justify-around")}>
          <div className={clsx(railChip, "px-4")}>{hashboard.board}</div>
        </div>
      ) : null}
    </div>
  );
  const history =
    currentBoard?.identity.kind === "mac" ? (
      <div className={clsx(pagePadX, "pb-10")}>
        <BoardHistorySection mac={currentBoard.identity.value} />
        {boardSerial && adapter?.performanceTests ? (
          <PerformanceTestsPanel
            key={`${connectionGeneration}/${currentBoard.id}/${boardSerial}`}
            mac={currentBoard.identity.value}
            serial={boardSerial}
            service={adapter.performanceTests}
          />
        ) : null}
      </div>
    ) : null;

  if (layout.fitBoardToScreen) {
    return (
      <FitBoardView
        serial={serial}
        selectedMetric={selectedMetric}
        readingsStale={readingsStale}
        headerProps={headerProps}
        location={location}
        paddingClassName={pagePadX}
        staleAlert={staleAlert}
        metrics={metrics}
        topRail={topRail}
        bottomRail={
          layout.rails.bottom ? (
            <div className="pt-2">
              <HashboardRail
                rail={layout.rails.bottom}
                serialNumber={reportedSerial}
                readings={railReadings}
                temperatureUnit={temperatureUnit}
              />
            </div>
          ) : null
        }
        table={table}
        onChipSizeChange={() => setShowPopover(undefined)}
      >
        {boardLabel}
        {statsSection}
        {history}
      </FitBoardView>
    );
  }

  return (
    <div className="min-h-screen w-full bg-surface-base">
      <Header {...headerProps} className={clsx(headerProps.className, "fixed h-16")} />
      <div className={clsx("flex items-center gap-2 pt-24 pb-8", pagePadX)}>{location}</div>
      {staleAlert}
      {statsSection}
      <div className={clsx(pagePadX, "my-6")}>{metrics}</div>
      <div className="min-w-0">
        <div className={clsx(readingsStale && "opacity-50")} data-testid="hashboard-readings">
          {serial ? (
            <>
              <div className={clsx(pagePadX, "pt-4")}>{topRail}</div>
              <div role="region" aria-label="ASIC grid" className="scrollbar-hide overflow-x-auto">
                <div className={clsx("relative mb-2", pageMarginX, layout.grid.minWidth)}>{table}</div>
              </div>
            </>
          ) : null}
        </div>
        {boardLabel}
        {history}
      </div>
    </div>
  );
};

export default HashboardTemperature;
