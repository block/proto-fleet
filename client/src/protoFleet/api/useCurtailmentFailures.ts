import { useEffect, useState } from "react";
import { create } from "@bufbuild/protobuf";

import { curtailmentClient } from "@/protoFleet/api/clients";
import { getCurtailmentFailures } from "@/protoFleet/api/curtailmentMappers";
import type { CurtailmentFailureDetails } from "@/protoFleet/api/curtailmentTypes";
import { GetCurtailmentEventRequestSchema } from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";

const noDetails: CurtailmentFailureDetails = { loadFailed: false };

// The event history does not contain failures. Read them when an operator opens an event.
export function useCurtailmentFailures(eventId?: string): CurtailmentFailureDetails {
  const [result, setResult] = useState<{ eventId: string; details: CurtailmentFailureDetails }>();

  useEffect(() => {
    if (!eventId) return;
    const abort = new AbortController();
    void curtailmentClient
      .getCurtailmentEvent(create(GetCurtailmentEventRequestSchema, { eventUuid: eventId, targetPageSize: 1 }), {
        signal: abort.signal,
      })
      .then(({ event }) => ({ failures: event && getCurtailmentFailures(event), loadFailed: false }))
      .catch(() => ({ loadFailed: true }))
      .then((details) => {
        if (!abort.signal.aborted) setResult({ eventId, details });
      });
    return () => abort.abort();
  }, [eventId]);

  return result && result.eventId === eventId ? result.details : noDetails;
}
