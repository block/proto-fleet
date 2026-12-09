import { useCallback, useMemo, useState } from "react";
import type { ControllerRecordsRead } from "./types";
import { usePoll } from "@/shared/hooks/usePoll";
import { errorMessage } from "@/shared/utils/errorMessage";

interface ReadState<Selection, Data> {
  selection: Selection;
  data?: Data;
  error?: string;
}

const NO_RESPONSE_MESSAGE = "The controller did not respond.";

interface PolledReadOptions<Data> {
  /**
   * Return a reason to keep the previous result for this selection and mark it stale.
   * The first read always shows the data received.
   */
  refreshError?: (previous: Data, next: Data) => string | undefined;
  /** Re-read on this interval. Omitted means read once per selection and on `refresh`. */
  pollIntervalMs?: number;
}

/**
 * Reads `read` for a memoized `selection`. A failed refresh keeps the last
 * result for the same selection and reports the error, so callers can tell
 * stale data (data and error) from unavailable data (error only).
 */
export function usePolledRead<Selection, Data>(
  selection: Selection,
  read: ControllerRecordsRead<Selection, Data> | undefined,
  { refreshError, pollIntervalMs }: PolledReadOptions<Data> = {},
) {
  const [state, setState] = useState<ReadState<Selection, Data>>();
  const [revision, setRevision] = useState(0);
  const [reading, setReading] = useState(false);
  const params = useMemo(() => ({ selection, revision }), [selection, revision]);
  usePoll({
    params,
    enabled: Boolean(read),
    poll: pollIntervalMs !== undefined,
    pollIntervalMs,
    fetchData: async (signal) => {
      if (!read) return;
      setReading(true);
      try {
        const data = await read(selection, signal);
        if (signal.aborted) return;
        setState((previous) => {
          const kept = previous?.selection === selection ? previous.data : undefined;
          const reason = kept !== undefined ? refreshError?.(kept, data) : undefined;
          return reason ? { selection, data: kept, error: reason } : { selection, data };
        });
      } catch (error) {
        if (signal.aborted) return;
        setState((previous) => ({
          selection,
          data: previous?.selection === selection ? previous.data : undefined,
          error: errorMessage(error, NO_RESPONSE_MESSAGE),
        }));
      } finally {
        if (!signal.aborted) setReading(false);
      }
    },
  });
  const refresh = useCallback(() => setRevision((value) => value + 1), []);
  const current = state?.selection === selection ? state : undefined;
  return { data: current?.data, error: current?.error, loading: current === undefined, reading, refresh };
}
