import { useMemo, useState } from "react";
import type { PerformancePoint, PerformanceTest, PerformanceTests } from "@/protoOS/api/adapters/performanceTests";
import Button from "@/shared/components/Button";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { usePolledRead } from "@/shared/features/controllerLogs/usePolledRead";
import { errorMessage } from "@/shared/utils/errorMessage";

const formatReading = (value?: number) =>
  value === undefined ? INACTIVE_PLACEHOLDER : value.toLocaleString(undefined, { maximumFractionDigits: 2 });

function PointTable({
  points,
  service,
  refresh,
  refreshing,
}: {
  points: PerformancePoint[];
  service: PerformanceTests;
  refresh: () => void;
  refreshing: boolean;
}) {
  const result = usePolledRead(points, async (points, signal) => {
    const rows = [];
    // Each retained file is opened and closed before reading the next point.
    for (const point of points) {
      signal.throwIfAborted();
      if (!point.ready) {
        rows.push({ point });
        continue;
      }
      try {
        const reading = await service.read(point, signal);
        rows.push({ point, reading, note: reading.note });
      } catch (e) {
        signal.throwIfAborted();
        rows.push({ point, note: errorMessage(e, "Could not read this result.") });
      }
    }
    return rows;
  });
  return (
    <div className="flex w-full min-w-0 flex-col items-start gap-2">
      {result.loading ? <p role="status">Reading measurements…</p> : null}
      {result.error ? (
        <p role="alert" className="text-text-critical">
          {result.error}
        </p>
      ) : null}
      {result.data?.length ? (
        <div role="region" aria-label="Operating point measurements" tabIndex={0} className="w-full overflow-x-auto">
          <table className="w-full text-left text-200">
            <caption className="sr-only">Measured operating points</caption>
            <thead>
              <tr>
                {[
                  "Power target (W)",
                  "Inlet target (°C)",
                  "Hashrate (TH/s)",
                  "Power (W)",
                  "Efficiency (J/TH)",
                  "Status",
                ].map((label) => (
                  <th key={label} scope="col" className="p-2">
                    {label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {result.data.map(({ point, reading, note }) => (
                <tr key={point.serverId + ":" + point.taskId} className="border-t border-border-10">
                  <th scope="row" className="p-2">
                    {formatReading(point.targetWatts)}
                  </th>
                  <td className="p-2">{formatReading(point.targetC)}</td>
                  <td className="p-2">{formatReading(reading?.hashrate)}</td>
                  <td className="p-2">{formatReading(reading?.power)}</td>
                  <td className="p-2">{formatReading(reading?.efficiency)}</td>
                  <td className="p-2">{[point.state, note].filter(Boolean).join(" ")}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      <Button
        variant="secondary"
        size="compact"
        text="Refresh results"
        loading={refreshing || result.reading}
        onClick={refresh}
      />
    </div>
  );
}

const PAGE_SIZE = 8;

export default function PerformanceResults({ run, service }: { run: PerformanceTest; service: PerformanceTests }) {
  const [page, setPage] = useState(0);
  const manifest = usePolledRead(run.id, (_, signal) => service.points(run, signal));
  const pageCount = Math.ceil((manifest.data?.length ?? 0) / PAGE_SIZE);
  const currentPage = Math.min(page, Math.max(0, pageCount - 1));
  const points = useMemo(
    () => manifest.data?.slice(currentPage * PAGE_SIZE, (currentPage + 1) * PAGE_SIZE),
    [manifest.data, currentPage],
  );
  if (page !== currentPage) setPage(currentPage);

  return (
    <div className="flex w-full min-w-0 flex-col items-start gap-3">
      {manifest.error ? (
        <p role="alert" className="text-text-critical">
          {manifest.error} {manifest.data ? "Showing the last operating points received." : null}
        </p>
      ) : null}
      {manifest.loading ? <p role="status">Loading operating points…</p> : null}
      {points?.length === 0 ? <p>No operating points were recorded.</p> : null}
      {points?.length ? (
        <PointTable points={points} service={service} refresh={manifest.refresh} refreshing={manifest.reading} />
      ) : null}
      {manifest.error && !points?.length ? (
        <Button
          variant="secondary"
          size="compact"
          text="Refresh results"
          loading={manifest.reading}
          onClick={manifest.refresh}
        />
      ) : null}
      {pageCount > 1 ? (
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="secondary"
            size="compact"
            text="Previous points"
            disabled={currentPage === 0}
            onClick={() => setPage(currentPage - 1)}
          />
          <span role="status" className="text-200">
            Page {currentPage + 1} of {pageCount}
          </span>
          <Button
            variant="secondary"
            size="compact"
            text="Next points"
            disabled={currentPage + 1 >= pageCount}
            onClick={() => setPage(currentPage + 1)}
          />
        </div>
      ) : null}
    </div>
  );
}
