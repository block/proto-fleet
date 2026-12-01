import { useEffect, useReducer, useState } from "react";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useObservationTime } from "@/protoOS/hooks/usePsuObservationTime";
import { useHashboardTelemetry } from "@/protoOS/store";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import { readingStatus } from "@/protoOS/store/utils/readingFreshness";
import Button from "@/shared/components/Button";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";

interface FailedRead {
  adapter: MinerAdapter;
  mac: string;
  generation: number;
  attempt: number;
}

const ageLabels = {
  current: "",
  stale: " (stale reading)",
  unavailable: " (age unknown)",
};

function latestUsableTime(times: Array<number | undefined>, now: number) {
  let latest: number | undefined;
  for (const time of times) {
    if (time === undefined || !Number.isFinite(time)) continue;
    if (Number.isFinite(now) && readingStatus(time, now) === "unavailable") continue;
    if (latest === undefined || time > latest) latest = time;
  }
  return latest;
}

export default function LastOnline({ mac }: { mac: string }) {
  const { adapter } = useMinerHosting();
  const telemetry = useHashboardTelemetry(mac);
  const retained = useMinerStore((state) => state.telemetry.retainedBoardOnlineTimes.get(getHashboardId(mac)));
  const generation = useMinerStore((state) => state.connectionGeneration);
  const [failed, setFailed] = useState<FailedRead>();
  const [attempt, retry] = useReducer((previous: number) => previous + 1, 0);
  const failure =
    failed?.adapter === adapter && failed.mac === mac && failed.generation === generation ? failed : undefined;
  const confirmed = [telemetry?.lastOnlineAt, retained?.lastOnlineAt];
  const deferred = [telemetry?.unverifiedLastOnlineAt, retained?.unverifiedLastOnlineAt];
  const times = [...confirmed, ...deferred];
  const now = useObservationTime(
    times.some((time) => time !== undefined) || telemetry?.healthObservedAt !== undefined,
    () => adapter?.telemetryNow?.() ?? NaN,
  );
  const observedAt = Number.isFinite(now)
    ? latestUsableTime(times, now)
    : (latestUsableTime(confirmed, now) ?? latestUsableTime(deferred, now));
  const status = readingStatus(observedAt, now);
  const disconnected = telemetry?.disconnected ?? false;
  const hasCurrentHealth = !disconnected && readingStatus(telemetry?.healthObservedAt, now) === "current";

  useEffect(() => {
    if (!adapter?.getBoardLastOnline || hasCurrentHealth) return;
    const controller = new AbortController();
    const accept = beginStoreWrite(`board-last-online:${mac}`);
    void adapter.getBoardLastOnline(mac, { signal: controller.signal }).then(
      (timestamp) => {
        if (controller.signal.aborted || !accept()) return;
        if (timestamp !== undefined) {
          useMinerStore.getState().telemetry.recordBoardLastOnline(mac, timestamp, adapter.telemetryNow?.() ?? NaN);
        }
        setFailed(undefined);
      },
      () => {
        if (!controller.signal.aborted && accept()) setFailed({ adapter, mac, generation, attempt });
      },
    );
    return () => controller.abort();
  }, [adapter, attempt, disconnected, generation, hasCurrentHealth, mac]);

  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <p className="text-300 text-text-primary-70">
        Last confirmed online:{" "}
        {observedAt === undefined ? (
          "Unknown"
        ) : (
          <>
            <time dateTime={new Date(observedAt).toISOString()}>{formatActivityTimestamp(observedAt / 1000)}</time>
            {ageLabels[status]}
          </>
        )}
      </p>
      {!hasCurrentHealth && failure ? (
        <Button
          ariaLabel="Retry last confirmed online"
          loading={failure.attempt !== attempt}
          onClick={retry}
          text="Retry"
          variant="textOnly"
        />
      ) : null}
    </div>
  );
}
