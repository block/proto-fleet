import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import type { HashboardStatus } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { AsicHardwareData, HashboardHardwareData } from "@/protoOS/store";
import { useMinerStore } from "@/protoOS/store";
import { asAsicId } from "@/protoOS/store/contract";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import { usePoll } from "@/shared/hooks/usePoll";
interface UseHashboardStatusProps {
  hashboardSerialNumbers: string[];
  poll?: boolean;
}

const useHashboardStatus = ({ hashboardSerialNumbers, poll }: UseHashboardStatusProps) => {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const [data, setData] = useState<HashboardStatus[]>([]);
  // A failure belongs to the boards it was reported for, so it never shows
  // for the next selection.
  const serialsKey = JSON.stringify(hashboardSerialNumbers);
  const [failure, setFailure] = useState<{ serials: string; message: string }>();
  const error = failure?.serials === serialsKey ? failure.message : undefined;
  const [pending, setPending] = useState<boolean>(false);
  const [selection, setSelection] = useState(serialsKey);
  // Discard removed boards before rendering or writing samples to the store.
  // Keep readings for retained boards while their next poll runs.
  if (selection !== serialsKey) {
    setSelection(serialsKey);
    setData((current) => current.filter((board) => hashboardSerialNumbers.includes(board.serial)));
    setFailure(undefined);
    setPending(false);
  }
  // Staleness guard: if hashboardSerialNumbers changes mid-fetch, an older
  // Promise.all resolving after a newer one must not overwrite fresher data.
  const fetchIdRef = useRef(0);
  const fetchData = useCallback(
    (signal: AbortSignal) => {
      if (!adapter || hashboardSerialNumbers.length === 0) return;

      setPending(true);
      const fetchId = ++fetchIdRef.current;

      return authRetry({
        request: (params) => adapter.getHashboardStatus(hashboardSerialNumbers, params),
        signal,
        onSuccess: (results) => {
          if (signal.aborted || fetchId !== fetchIdRef.current) return;
          const refreshed = results.filter(
            (board) => !board.error && (board.layoutCleared || board.asicTelemetry.length > 0),
          );
          const failed = results.find(
            (board) => board.error || (!board.layoutCleared && board.asicTelemetry.length === 0),
          );
          setData((previous) =>
            hashboardSerialNumbers.flatMap((serial) => {
              const board =
                refreshed.find((item) => item.serial === serial) ?? previous.find((item) => item.serial === serial);
              return board ? [board] : [];
            }),
          );
          setFailure(
            failed
              ? { serials: serialsKey, message: failed.error || "The controller returned no ASIC readings." }
              : undefined,
          );
        },
        onError: (err) =>
          setFailure({
            serials: serialsKey,
            message: err?.error?.message ?? (err instanceof Error ? err.message : "Unknown error occurred"),
          }),
      }).finally(() => {
        if (!signal.aborted && fetchId === fetchIdRef.current) setPending(false);
      });
    },
    [hashboardSerialNumbers, serialsKey, adapter, authRetry],
  );

  usePoll({
    fetchData,
    params: serialsKey,
    poll,
    enabled: hashboardSerialNumbers.length > 0,
    pauseWhenHidden: true,
  });

  useEffect(() => {
    if (data.length === 0) return;

    // Collect all ASICs to add in a single batch
    const asicsToAdd: Array<AsicHardwareData> = [];
    const hashboardsToUpdate: Array<HashboardHardwareData> = [];

    data.forEach((hashboard) => {
      // A frame without readings can still withdraw the previous layout.
      if (!hashboard.asicIds.length && !hashboard.layoutCleared) return;

      // Initialize hardware store with hashboard and ASIC structure
      const existingHashboard = useMinerStore.getState().hardware.getHashboard(hashboard.serial);
      hashboardsToUpdate.push(
        existingHashboard
          ? { ...existingHashboard, asicIds: hashboard.asicIds }
          : { serial: hashboard.serial, asicIds: hashboard.asicIds },
      );

      // Collect ASIC info with positional data for batch processing. Always merge
      // onto any existing entry.
      for (const asic of hashboard.asics) {
        const existingAsic = useMinerStore.getState().hardware.getAsic(asic.id);
        asicsToAdd.push({ ...existingAsic, ...asic });
      }
    });

    const hardware = useMinerStore.getState().hardware;
    if (hashboardsToUpdate.length > 0) hardware.batchAddHashboards(hashboardsToUpdate);
    if (asicsToAdd.length > 0) hardware.batchAddAsics(asicsToAdd);

    // Apply every ASIC telemetry sample in one Immer transaction. A full CT1
    // can report tens of thousands of ASICs, so per-sample store writes make
    // initial hydration prohibitively expensive.
    useMinerStore.setState((state) => {
      data.forEach((hashboard) => {
        const temperatures = hashboard.asicTelemetry.flatMap((sample) =>
          sample.temperature &&
          typeof sample.temperature.value === "number" &&
          Number.isFinite(sample.temperature.value)
            ? [sample.temperature.value]
            : [],
        );
        const id = getHashboardId(hashboard.serial);
        if (temperatures.length || hashboard.layoutCleared) {
          const board = state.telemetry.hashboards.get(id) ?? { hashboardId: id };
          board.maximumAsicTemperature = {
            ...board.maximumAsicTemperature,
            latest: { value: temperatures.length ? Math.max(...temperatures) : null, units: "°C" },
          };
          state.telemetry.hashboards.set(id, board);
        }
        for (const sample of hashboard.asicTelemetry) {
          const normalizedAsicId = asAsicId(sample.asicId);
          let asicTelemetry = state.telemetry.asics.get(normalizedAsicId);

          if (!asicTelemetry) {
            asicTelemetry = { asicId: normalizedAsicId };
            state.telemetry.asics.set(normalizedAsicId, asicTelemetry);
          }

          if (sample.voltage) {
            asicTelemetry.voltage = { ...asicTelemetry.voltage, latest: sample.voltage };
          }
          if (sample.frequency) {
            asicTelemetry.frequency = { ...asicTelemetry.frequency, latest: sample.frequency };
          }
          if (sample.hashrate) {
            asicTelemetry.hashrate = { ...asicTelemetry.hashrate, latest: sample.hashrate };
          }
          if (sample.temperature) {
            asicTelemetry.temperature = { ...asicTelemetry.temperature, latest: sample.temperature };
          }
          if (sample.passRate) {
            asicTelemetry.passRate = { ...asicTelemetry.passRate, latest: sample.passRate };
          }
        }
      });
    });
  }, [data]);

  return useMemo(() => ({ pending, error, data }), [pending, error, data]);
};

export { useHashboardStatus };
