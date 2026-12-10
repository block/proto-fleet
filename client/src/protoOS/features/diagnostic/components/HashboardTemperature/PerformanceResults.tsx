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
  listError,
}: {
  points: PerformancePoint[];
  service: PerformanceTests;
  refresh: () => void;
  refreshing: boolean;
  listError: boolean;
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
        rows.push({ point, failed: true, note: errorMessage(e, "Could not read this result.") });
      }
    }
    return rows;
  });
  const showStatus = result.data?.some(({ point, note }) => point.state || note);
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
          <table className="w-full text-left text-300 tabular-nums">
            <caption className="sr-only">Measured operating points</caption>
            <thead className="text-200 text-text-primary-70">
              <tr>
                {[
                  ["Power target", "W"],
                  ["Inlet target", "°C"],
                  ["Hashrate", "TH/s"],
                  ["Power", "W"],
                  ["Efficiency", "J/TH"],
                ].map(([label, unit]) => (
                  <th key={label} scope="col" className="px-1 py-2 align-bottom font-normal tablet:px-3">
                    <span className="whitespace-nowrap">{label}</span>{" "}
                    <span className="whitespace-nowrap">({unit})</span>
                  </th>
                ))}
                {showStatus ? (
                  <th scope="col" className="px-1 py-2 align-bottom font-normal tablet:px-3">
                    Status
                  </th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {result.data.map(({ point, reading, note }) => (
                <tr key={point.serverId + ":" + point.taskId} className="border-t border-border-10">
                  <th scope="row" className="px-1 py-2 tablet:px-3">
                    {formatReading(point.targetWatts)}
                  </th>
                  <td className="px-1 py-2 tablet:px-3">{formatReading(point.targetC)}</td>
                  <td className="px-1 py-2 tablet:px-3">{formatReading(reading?.hashrate)}</td>
                  <td className="px-1 py-2 tablet:px-3">{formatReading(reading?.power)}</td>
                  <td className="px-1 py-2 tablet:px-3">{formatReading(reading?.efficiency)}</td>
                  {showStatus ? (
                    <td className="px-1 py-2 tablet:px-3">{[point.state, note].filter(Boolean).join(" ")}</td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      {listError || result.error || result.data?.some((row) => row.failed) ? (
        <Button variant="textOnly" text="Retry results" loading={refreshing || result.reading} onClick={refresh} />
      ) : null}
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
          {manifest.error} {manifest.data ? "These results may be out of date." : null}
        </p>
      ) : null}
      {manifest.loading ? <p role="status">Loading results…</p> : null}
      {points?.length === 0 ? <p>The controller recorded no test points.</p> : null}
      {points?.length ? (
        <PointTable
          points={points}
          service={service}
          refresh={manifest.refresh}
          refreshing={manifest.reading}
          listError={!!manifest.error}
        />
      ) : null}
      {manifest.error && !points?.length ? (
        <Button variant="textOnly" text="Retry results" loading={manifest.reading} onClick={manifest.refresh} />
      ) : null}
      {pageCount > 1 ? (
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="textOnly"
            className="min-h-11 px-2"
            text="Previous points"
            disabled={currentPage === 0}
            onClick={() => setPage(currentPage - 1)}
          />
          <span role="status" className="text-200">
            Page {currentPage + 1} of {pageCount}
          </span>
          <Button
            variant="textOnly"
            className="min-h-11 px-2"
            text="Next points"
            disabled={currentPage + 1 >= pageCount}
            onClick={() => setPage(currentPage + 1)}
          />
        </div>
      ) : null}
    </div>
  );
}
