import { useEffect, useState } from "react";
import { create } from "@bufbuild/protobuf";

import { curtailmentClient } from "@/protoFleet/api/clients";
import { getCurtailmentFailures } from "@/protoFleet/api/curtailmentMappers";
import type { CurtailmentFailureDetails } from "@/protoFleet/api/curtailmentTypes";
import { GetCurtailmentEventRequestSchema } from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";

const retryDelayMs = 10_000;
const noDetails: CurtailmentFailureDetails = { loadFailed: false };

// The event history does not contain failures. Read them for one event, and try again
// after a failed read, because an operator can keep a completed event on the screen.
export function useCurtailmentFailures(eventId?: string): CurtailmentFailureDetails {
  const [result, setResult] = useState<{ eventId: string; details: CurtailmentFailureDetails }>();

  useEffect(() => {
    if (!eventId) return;
    const abort = new AbortController();
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    const read = async () => {
      const details: CurtailmentFailureDetails = await curtailmentClient
        .getCurtailmentEvent(create(GetCurtailmentEventRequestSchema, { eventUuid: eventId, targetPageSize: 1 }), {
          signal: abort.signal,
        })
        .then(({ event }) => ({ failures: event && getCurtailmentFailures(event), loadFailed: false }))
        .catch(() => ({ loadFailed: true }));
      if (abort.signal.aborted) return;
      setResult({ eventId, details });
      if (details.loadFailed) retryTimer = setTimeout(read, retryDelayMs);
    };
    void read();
    return () => {
      abort.abort();
      clearTimeout(retryTimer);
    };
  }, [eventId]);

  return result && result.eventId === eventId ? result.details : noDetails;
}
