import "./HashboardTemperature.css";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import clsx from "clsx";
import AsicTable from "./Asic/AsicTableWrapper";
import { AsicMetricProvider, type SelectedMetric } from "./AsicMetricContext";
import BoardHistorySection from "./BoardHistorySection";
import HashboardSelector from "./HashboardSelector";
import { useTelemetry } from "@/protoOS/api";
import LocationBreadcrumb from "@/protoOS/components/LocationBreadcrumb/LocationBreadcrumb";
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
import Callout from "@/shared/components/Callout";
import Header from "@/shared/components/Header";
import { PopoverProvider } from "@/shared/components/Popover";
import SegmentedControl from "@/shared/components/SegmentedControl";
import Stats from "@/shared/components/Stats";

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
  /** Optional centered label (the top rail carries the board serial). */
  center?: string;
  readings: RailReadings;
  temperatureUnit: TemperatureUnit;
};

/**
 * A labelled rail running alongside the ASIC grid. Which edge names appear and
 * which temperature each end shows come from the device's layout descriptor.
 */
const HashboardRail = ({ rail, center, readings, temperatureUnit }: HashboardRailProps) => {
  const endText = (end: RailEnd) => {
    const measurement = readings[end.reading];

    return measurement
      ? `${end.label} ${convertAndFormatMeasurement(measurement, temperatureDisplayUnit(temperatureUnit), false)}`
      : end.label;
  };

  return (
    <div className={`asic-board-rail ${railChrome} justify-between`}>
      <div className={`${railChip} pr-4`}>{endText(rail.left)}</div>
      {center ? <div className={`asic-board-serial ${railChip} px-4`}>{center}</div> : null}
      <div className={`${railChip} pl-4`}>{endText(rail.right)}</div>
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
  const boardView = useRef<HTMLDivElement>(null);
  const chipGrid = useRef<HTMLDivElement>(null);
  const [chipsEnlarged, setChipsEnlarged] = useState(false);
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

  // Subscribe only to hardware slice to avoid telemetry updates triggering hashboardList recomputation
  const hardwareHashboards = useHashboardsHardware();
  const topology = useMinerStore((state) => state.hardware.topology);
  const currentBoard = useMemo(
    () => [...(topology?.hashboards.values() ?? [])].find((board) => board.identity.value === serial),
    [topology, serial],
  );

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
      value: metric === "efficiency" && efficiency === null ? "—" : formatValue(measurements[metric]),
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

  useLayoutEffect(() => {
    const view = boardView.current;
    const header = view?.querySelector<HTMLElement>(".asic-board-header");
    if (!view || !header) return;

    // Keep keyboard focus below the header even when the buttons wrap.
    const observer = new ResizeObserver(() => {
      view.style.scrollPaddingBlockStart = `${header.offsetHeight}px`;
    });
    observer.observe(header);
    return () => observer.disconnect();
  }, [layout.fitBoardToScreen]);

  useLayoutEffect(() => {
    const view = boardView.current;
    if (!view) return;
    view.scrollTop = 0;
    const focused = view.querySelector<HTMLElement>(":focus-visible");
    if (focused && focused.getBoundingClientRect().top >= view.getBoundingClientRect().bottom) {
      // Focus the region so the same Enter press cannot also activate a chip.
      chipGrid.current?.focus({ preventScroll: true });
    }
  }, [chipsEnlarged, selectedMetric, serial]);

  const toggleChipSize = () => {
    setShowPopover(undefined);
    setChipsEnlarged((enlarged) => !enlarged);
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
    <HashboardRail rail={layout.rails.top} center={serial} readings={railReadings} temperatureUnit={temperatureUnit} />
  );
  const table = (
    <AsicMetricProvider selectedMetric={selectedMetric}>
      <AsicTable hashboardSerialNumber={serial} showPopover={showPopover} setShowPopover={setShowPopover} />
    </AsicMetricProvider>
  );

  return (
    <div
      ref={layout.fitBoardToScreen ? boardView : undefined}
      className={clsx("w-full bg-surface-base", layout.fitBoardToScreen ? "asic-board-view" : "min-h-screen")}
    >
      <div className={layout.fitBoardToScreen ? "asic-board-layout" : "contents"}>
        <div className={layout.fitBoardToScreen ? "asic-board-tools" : "contents"}>
          <Header
            className={clsx(
              "top-0 z-10 items-center border-b border-border-5 bg-surface-base px-4",
              layout.fitBoardToScreen ? "asic-board-header sticky min-h-16" : "fixed h-16",
            )}
            stackButtonsOnPhone={!layout.fitBoardToScreen}
            buttonsWrapperClassName={
              layout.fitBoardToScreen ? "ml-auto! max-w-full shrink-0 [&>div]:flex-wrap" : undefined
            }
            centerButton={true}
            icon={
              layout.headerIcon === "back" ? (
                <ArrowRight className="rotate-180" width="w-5" />
              ) : (
                <Dismiss width="w-3.5" />
              )
            }
            iconAriaLabel={
              layout.headerIcon === "back"
                ? currentBoard?.moduleId
                  ? "Back to module"
                  : "Back to hashboards"
                : "Close hashboards"
            }
            iconVariant="textOnly"
            iconTextColor="text-text-primary"
            iconOnClick={close}
            inline={true}
            title="Hashboards"
            titleSize={layout.headerTitleSize}
            buttons={[
              ...(layout.fitBoardToScreen
                ? [
                    {
                      text: chipsEnlarged ? "Fit board" : "Enlarge chips",
                      variant: "secondary" as const,
                      onClick: toggleChipSize,
                    },
                  ]
                : []),
              {
                text: "Done",
                variant: "primary",
                onClick: close,
              },
            ]}
          />
          <div
            className={clsx(
              "flex items-center gap-2",
              pagePadX,
              layout.fitBoardToScreen ? "asic-board-location pt-2 pb-1" : "pt-24 pb-8",
            )}
          >
            {topology?.kind === "container" && currentBoard ? (
              <div
                className="asic-board-breadcrumb flex min-w-0 items-center gap-2"
                role="group"
                aria-label="Board location"
                tabIndex={0}
              >
                <LocationBreadcrumb topology={topology} moduleId={currentBoard.moduleId} board={currentBoard} />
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
          </div>
          {readingsStale ? (
            <div role="alert" className={`pb-8 ${pagePadX}`}>
              <Callout
                intent="warning"
                prefixIcon={<Alert />}
                title="Could not refresh ASIC readings."
                subtitle="Showing the last readings received. Retrying automatically."
              />
            </div>
          ) : null}
          {layout.fitBoardToScreen ? null : statsSection}
          <div className={clsx(pagePadX, layout.fitBoardToScreen ? "asic-board-metrics my-1.5" : "my-6")}>
            <SegmentedControl
              wrap={layout.fitBoardToScreen}
              className={layout.fitBoardToScreen ? "asic-board-metric-tabs" : undefined}
              segments={[
                {
                  key: "temperature",
                  title: `Temperature\n(${temperatureDisplayUnit(temperatureUnit)})`,
                },
                {
                  key: "hashrate",
                  title: "Hashrate\n(GH/s)",
                },
                {
                  key: "frequency",
                  title: "Frequency\n(MHz)",
                },
                {
                  key: "voltage",
                  title: "Voltage\n(mV)",
                },
              ]}
              onSelect={(metric) => setSelectedMetric(metric as SelectedMetric)}
            />
          </div>
        </div>
        <div className="asic-board-content min-w-0">
          <div className={clsx("asic-board-readings", readingsStale && "opacity-50")} data-testid="hashboard-readings">
            {serial ? (
              <>
                {layout.fitBoardToScreen ? null : <div className={`${pagePadX} pt-4`}>{topRail}</div>}
                <div
                  role="region"
                  aria-label="ASIC grid"
                  ref={chipGrid}
                  tabIndex={layout.fitBoardToScreen ? 0 : undefined}
                  className={clsx("overflow-x-auto", !chipsEnlarged && "scrollbar-hide")}
                >
                  {layout.fitBoardToScreen ? (
                    <div className={clsx(pagePadX, "asic-board-canvas", chipsEnlarged && "asic-board-canvas-enlarged")}>
                      {topRail}
                      {table}
                      {layout.rails.bottom ? (
                        <div className="pt-2">
                          <HashboardRail
                            rail={layout.rails.bottom}
                            readings={railReadings}
                            temperatureUnit={temperatureUnit}
                          />
                        </div>
                      ) : null}
                    </div>
                  ) : (
                    <div className={`relative ${pageMarginX} mb-2 ${layout.grid.minWidth}`}>{table}</div>
                  )}
                </div>
              </>
            ) : null}
          </div>
          <div className={`${pagePadX} mb-5`}>
            {hashboard?.board ? (
              <div className={`${railChrome} justify-around`}>
                <div className={`${railChip} px-4`}>{hashboard.board}</div>
              </div>
            ) : null}
          </div>
          {layout.fitBoardToScreen ? statsSection : null}
          {currentBoard?.identity.kind === "mac" ? (
            <div className={`${pagePadX} pb-10`}>
              <BoardHistorySection mac={currentBoard.identity.value} />
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
};

export default HashboardTemperature;
