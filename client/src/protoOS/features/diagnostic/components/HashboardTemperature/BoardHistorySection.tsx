import { Fragment, useMemo } from "react";

import BoardPerformanceHistory from "./BoardPerformanceHistory";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { withAuthRetry } from "@/protoOS/features/controllerLogs/controllerRecordsSource";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import BoardHistory from "@/shared/features/boardHistory/BoardHistory";
import type { BoardHistorySource } from "@/shared/features/boardHistory/types";

const BoardHistorySection = ({ mac }: { mac: string }) => {
  const { adapter, controllerRecords, isFleetHosted } = useMinerHosting();
  const authRetry = useAuthRetry();
  const source = useMemo((): BoardHistorySource | undefined => {
    // Only the Fleet host can supply these reads. Client account views use
    // the same board component but do not receive the host's callbacks.
    if (isFleetHosted) {
      const listEvidence = controllerRecords?.listBoardEvidence;
      return listEvidence && { listEvidence };
    }
    const { getBoardEvents, listRecoveryEvidence, getRecoveryEvidence } = adapter ?? {};
    if (!adapter || !getBoardEvents) return undefined;
    const withAuth = withAuthRetry(authRetry);
    const list = listRecoveryEvidence && withAuth(listRecoveryEvidence.bind(adapter));
    const readEvidence = getRecoveryEvidence && withAuth(getRecoveryEvidence.bind(adapter));
    return {
      readEvents: withAuth((query, options) => getBoardEvents.call(adapter, mac, query, options)),
      listEvidence:
        list && readEvidence && (async (address, signal) => ({ snapshots: await list(address, signal), readEvidence })),
    };
  }, [adapter, authRetry, controllerRecords, isFleetHosted, mac]);
  // Keyed by board: another board starts from its own live window, and a read
  // still in flight for the previous board cannot land under this one. The
  // evidence reads are also bound to one container, so a new source starts over.
  return (
    <Fragment key={mac}>
      {adapter?.getContainerHistory ? <BoardPerformanceHistory mac={mac} /> : null}
      {source ? <BoardHistory key={controllerRecords?.sourceId} {...source} boardMac={mac} /> : null}
    </Fragment>
  );
};

export default BoardHistorySection;
