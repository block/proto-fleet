import { useMemo, useState } from "react";

import { parseEvidenceDocument } from "./evidence";
import { causeLabel, sourceLabel, stackLabel, triggerLabel } from "./labels";
import {
  type BoardHistorySource,
  RECOVERY_EVIDENCE_PER_BOARD,
  RECOVERY_EVIDENCE_RETENTION_DAYS,
  type RecoveryEvidencePage,
  type RecoveryEvidenceRecord,
  type RecoveryEvidenceSummary,
} from "./types";
import { Alert, ArrowRight } from "@/shared/assets/icons";
import Callout from "@/shared/components/Callout";
import List from "@/shared/components/List";
import type { ColConfig, ColTitles } from "@/shared/components/List/types";
import Modal from "@/shared/components/Modal";
import ProgressCircular from "@/shared/components/ProgressCircular";
import { StatusLabel } from "@/shared/components/StatusCircle";
import SummaryRow from "@/shared/components/SummaryRow";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { type CoverageNotice, formatControllerTime } from "@/shared/features/controllerLogs/coverage";
import ReadNotices from "@/shared/features/controllerLogs/ReadNotices";
import { usePolledRead } from "@/shared/features/controllerLogs/usePolledRead";
import { downloadBlob, getFileName } from "@/shared/utils/utility";

type EvidenceColumn = "capturedAt" | "trigger" | "causes" | "complete";

const colTitles: ColTitles<EvidenceColumn> = {
  capturedAt: "Captured",
  trigger: "Trigger",
  causes: "Causes",
  complete: "Contents",
};

const causesText = (causes: string[]) => (causes.length ? causes.map(causeLabel).join(", ") : INACTIVE_PLACEHOLDER);

const colConfig: ColConfig<RecoveryEvidenceSummary, string, EvidenceColumn> = {
  capturedAt: {
    width: "w-[190px]",
    component: (summary) => formatControllerTime(summary.capturedAt) || INACTIVE_PLACEHOLDER,
  },
  trigger: { width: "w-[200px]", component: (summary) => triggerLabel(summary.trigger) },
  causes: { width: "w-[220px]", component: (summary) => causesText(summary.causes) },
  complete: {
    width: "w-[120px]",
    component: (summary) =>
      summary.truncated ? <StatusLabel status="warning">Truncated</StatusLabel> : "Not truncated",
  },
};
const activeCols = Object.keys(colTitles) as EvidenceColumn[];
const listPadding = { phone: "0px", tablet: "0px", laptop: "0px", desktop: "0px" };
const sourceStatus = { ok: "normal", unavailable: "inactive", error: "error", unknown: "inactive" } as const;
const statusLabel = { ok: "Captured", unavailable: "Unavailable", error: "Failed", unknown: "Unknown" } as const;

const Loading = () => (
  <div className="flex h-[189px] items-center justify-center">
    <ProgressCircular indeterminate />
  </div>
);

const EvidenceDetail = ({ record }: { record: RecoveryEvidenceRecord }) => {
  const { summary } = record;
  const document = useMemo(() => parseEvidenceDocument(record.json), [record.json]);
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col">
        <SummaryRow label="Captured">{formatControllerTime(summary.capturedAt) || INACTIVE_PLACEHOLDER}</SummaryRow>
        <SummaryRow label="Trigger">{triggerLabel(summary.trigger)}</SummaryRow>
        <SummaryRow label="Causes" className="break-words">
          {causesText(summary.causes)}
        </SummaryRow>
        <SummaryRow label="Captured by" className="font-mono break-all">
          {summary.capturedBy || INACTIVE_PLACEHOLDER}
        </SummaryRow>
        <SummaryRow label="Episode" className="font-mono break-all">
          {summary.episodeId || INACTIVE_PLACEHOLDER}
        </SummaryRow>
        <SummaryRow label="Evidence ID" className="font-mono break-all" divider={false}>
          {summary.id}
        </SummaryRow>
      </div>
      {summary.truncated || document?.omitted.length ? (
        <Callout
          intent="warning"
          prefixIcon={<Alert />}
          title="Part of this snapshot was left out"
          subtitle={
            document?.omitted.length
              ? `The controller dropped ${document.omitted.map(sourceLabel).join(", ")} to keep the snapshot within its size limit.`
              : "The controller dropped data to keep the snapshot within its size limit."
          }
          testId="recovery-evidence-truncated"
        />
      ) : null}
      {document ? (
        <>
          <div className="flex flex-col gap-2">
            <div className="text-heading-200 text-text-primary">Sources</div>
            {document.sources.length ? (
              <div className="flex flex-col" data-testid="recovery-evidence-sources">
                {document.sources.map((source, index) => (
                  <SummaryRow
                    key={source.name}
                    label={sourceLabel(source.name)}
                    divider={index < document.sources.length - 1}
                  >
                    <StatusLabel status={sourceStatus[source.status]}>
                      {[statusLabel[source.status], source.detail].filter(Boolean).join(": ")}
                    </StatusLabel>
                  </SummaryRow>
                ))}
              </div>
            ) : (
              <p className="text-200 text-text-primary-70">The snapshot names no sources.</p>
            )}
          </div>
          {document.stackDropouts.length ? (
            <div className="flex flex-col gap-2">
              <div className="text-heading-200 text-text-primary">Stack dropouts</div>
              <div className="flex flex-col">
                {document.stackDropouts.map((dropout, index) => (
                  <SummaryRow
                    key={index}
                    label={stackLabel(dropout.stack)}
                    divider={index < document.stackDropouts.length - 1}
                  >
                    {[
                      dropout.detectedAt && `Dropped ${formatControllerTime(dropout.detectedAt)}`,
                      dropout.clearedAt ? `back ${formatControllerTime(dropout.clearedAt)}` : "not back when captured",
                    ]
                      .filter(Boolean)
                      .join(", ")}
                  </SummaryRow>
                ))}
              </div>
            </div>
          ) : null}
        </>
      ) : (
        <Callout
          intent="warning"
          prefixIcon={<Alert />}
          title="Snapshot could not be read"
          subtitle="Download the record to inspect it."
          testId="recovery-evidence-unreadable"
        />
      )}
    </div>
  );
};

function evidenceCoverage({ unknownSiteCount = 0, limitReached }: RecoveryEvidencePage): CoverageNotice | undefined {
  if (!unknownSiteCount && !limitReached) return;
  return {
    intent: "information",
    title: "Some snapshots may be missing",
    subtitle: [
      unknownSiteCount > 0 &&
        `Fleet hid ${unknownSiteCount} ${unknownSiteCount === 1 ? "snapshot" : "snapshots"} because the capture site is unknown.`,
      limitReached && "The controller reached its list limit. Older snapshots may exist.",
    ]
      .filter(Boolean)
      .join(" "),
  };
}

interface RecoveryEvidenceModalProps extends Required<Pick<BoardHistorySource, "listEvidence">> {
  boardMac: string;
  onDismiss: () => void;
}

/** Lists one board's retained recovery evidence and opens a snapshot's summary. */
const RecoveryEvidenceModal = ({ listEvidence, boardMac, onDismiss }: RecoveryEvidenceModalProps) => {
  const list = usePolledRead(boardMac, listEvidence);
  const page = list.data;
  // Reopening the same row must also wait for a fresh, authorized detail read.
  const [selection, setSelection] = useState<{ id: string }>();
  const detail = usePolledRead(
    selection,
    selection && page ? (_, signal) => page.readEvidence(selection.id, signal) : undefined,
  );
  const record = detail.data;

  const buttons = selection
    ? [
        {
          text: "Download record (JSON)",
          variant: "primary" as const,
          disabled: !record,
          dismissModalOnClick: false,
          onClick: () =>
            record &&
            downloadBlob(
              new Blob([record.json], { type: "application/json" }),
              getFileName(`recovery-evidence-${boardMac}-${record.summary.id}`.replaceAll(":", ""), "json"),
            ),
        },
      ]
    : undefined;

  return (
    <Modal
      title={selection ? "Recovery evidence snapshot" : "Recovery evidence"}
      dialogLabel="Recovery evidence"
      description={
        selection
          ? undefined
          : `The controller keeps up to ${RECOVERY_EVIDENCE_PER_BOARD} snapshots per board for up to ${RECOVERY_EVIDENCE_RETENTION_DAYS} days. These snapshots do not show the board's current state.`
      }
      size="large"
      manageFocus
      navigationKey={selection ? `snapshot:${selection.id}` : "list"}
      icon={selection ? <ArrowRight className="rotate-180" /> : undefined}
      iconAriaLabel={selection ? "Back" : "Close dialog"}
      onIconClick={selection ? () => setSelection(undefined) : undefined}
      buttons={buttons}
      onDismiss={onDismiss}
    >
      {selection ? (
        <>
          <ReadNotices
            staleTitle="Snapshot unavailable"
            unavailableTitle="Snapshot unavailable"
            error={detail.error}
            testIdPrefix="recovery-evidence-detail"
            className="mb-3"
          />
          {detail.loading ? <Loading /> : record ? <EvidenceDetail record={record} /> : null}
        </>
      ) : (
        <>
          <ReadNotices
            staleTitle="Recovery evidence unavailable"
            unavailableTitle="Recovery evidence unavailable"
            error={list.error}
            coverage={page ? evidenceCoverage(page) : undefined}
            testIdPrefix="recovery-evidence"
            className="mb-3"
          />
          {list.loading ? (
            <Loading />
          ) : page ? (
            <List
              activeCols={activeCols}
              colTitles={colTitles}
              colConfig={colConfig}
              items={page.snapshots}
              itemKey="id"
              itemName={{ singular: "snapshot", plural: "snapshots" }}
              total={page.snapshots.length}
              paddingLeft={listPadding}
              paddingRight={listPadding}
              onRowClick={(summary) => setSelection({ id: summary.id })}
              noDataElement={
                <div className="flex h-[189px] w-full items-center justify-center rounded-2xl bg-core-primary-5">
                  <div className="text-heading-100 text-text-primary-50">No snapshots available to view</div>
                </div>
              }
            />
          ) : null}
        </>
      )}
    </Modal>
  );
};

export default RecoveryEvidenceModal;
