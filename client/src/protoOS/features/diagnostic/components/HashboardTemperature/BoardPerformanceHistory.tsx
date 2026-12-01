import { useState } from "react";
import LastOnline from "./LastOnline";
import { type BoardHistoryMetric, containerHistoryKey } from "@/protoOS/api/adapters/containerHistory";
import { HomeHistoryChart } from "@/protoOS/features/containerHome/components/HomeCharts";
import { useContainerHistory } from "@/protoOS/features/containerHome/hooks/useContainerHistory";
import { toHomeSeries } from "@/protoOS/features/containerHome/utils/buildContainerHome";
import { useTemperatureUnit } from "@/protoOS/store";
import Button from "@/shared/components/Button";
import DurationSelector, { type Duration, getDurationMs } from "@/shared/components/DurationSelector";
import Select from "@/shared/components/Select";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";
import { convertCtoF } from "@/shared/utils/telemetryFormat";

const metrics: { value: BoardHistoryMetric; label: string; units: string }[] = [
  { value: "hashrate", label: "Hashrate", units: "TH/s" },
  { value: "power", label: "Board power", units: "W" },
  { value: "temperature", label: "Board temperature", units: "°C" },
];

export default function BoardPerformanceHistory({ mac }: { mac: string }) {
  const temperatureUnit = useTemperatureUnit();
  const [metric, setMetric] = useState(metrics[0]);
  const [duration, setDuration] = useState<Duration>("24h");
  const [page, setPage] = useState<{ latestEnd: number; pagesBack: number }>();
  const selection = { metric: metric.value, identifier: mac };
  const history = useContainerHistory(duration, [selection], {
    endTime: page ? page.latestEnd - page.pagesBack * getDurationMs(duration) : undefined,
    requireControllerTime: true,
  });
  const selectionKey = containerHistoryKey(selection);
  const series = history.result?.series[selectionKey];
  const outsideRetention = history.result?.outOfRetention?.includes(selectionKey);
  const showFahrenheit = metric.value === "temperature" && temperatureUnit === "F";
  const units = showFahrenheit ? "°F" : metric.units;
  const window = history.window ?? [0, 0];
  const line = toHomeSeries(
    metric.value,
    metric.label,
    "var(--color-core-accent-fill)",
    series,
    window,
    units,
    showFahrenheit ? convertCtoF : undefined,
    "board",
  );

  const hasReadings = line.points.some(({ value }) => value !== null);
  const empty = series !== undefined && !hasReadings;
  const showChart = !empty && (hasReadings || history.pending);

  return (
    <section aria-label="Board performance history" className="mb-8 flex min-w-0 flex-col gap-4">
      <div className="flex flex-col gap-1">
        <h2 className="text-heading-200 text-text-primary">Board performance history</h2>
        <LastOnline mac={mac} />
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Select
          id="board-performance-metric"
          label="Metric"
          variant="filter"
          value={metric.value}
          options={metrics}
          onChange={(value) => {
            const option = metrics.find((item) => item.value === value);
            if (option) setMetric(option);
          }}
        />
        <DurationSelector
          duration={duration}
          durations={["1h", "24h", "5d"]}
          onSelect={(value) => {
            setDuration(value);
            setPage(undefined);
          }}
        />
        <div className="flex gap-1">
          <Button
            size="compact"
            variant="secondary"
            text="Earlier"
            disabled={!history.window || (history.pending && !history.result) || outsideRetention}
            onClick={() => {
              if (history.window)
                setPage({ latestEnd: page?.latestEnd ?? history.window[1], pagesBack: (page?.pagesBack ?? 0) + 1 });
            }}
          />
          <Button
            size="compact"
            variant="secondary"
            text="Later"
            disabled={!page}
            onClick={() => setPage(page && page.pagesBack > 1 ? { ...page, pagesBack: page.pagesBack - 1 } : undefined)}
          />
        </div>
      </div>
      {history.window ? (
        <p className="text-200 text-text-primary-50">
          {formatActivityTimestamp(window[0] / 1000)} to {formatActivityTimestamp(window[1] / 1000)}
        </p>
      ) : null}
      {history.error ? (
        <p role="alert" className="text-300 text-text-critical">
          {history.clockUnavailable || series ? history.error : "Could not load board performance history."}
        </p>
      ) : null}
      {hasReadings && line.points.some(({ value }) => value === null) ? (
        <p className="text-200 text-text-primary-70">Gaps show periods with missing readings.</p>
      ) : null}
      {outsideRetention ? (
        <p role="status" className="text-300 text-text-primary-70">
          This window is older than the history on this controller.
        </p>
      ) : null}
      {empty ? (
        <p role="status" className="text-300 text-text-primary-70">
          No readings recorded in this window.
        </p>
      ) : null}
      {showChart ? <HomeHistoryChart history={{ series: [line], units, window, loading: history.pending }} /> : null}
    </section>
  );
}
