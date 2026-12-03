import { type ReactNode, useCallback, useState } from "react";

import { useRequiredAccountScope } from "../AccountScope";
import { ACCOUNT_READ_TIMEOUT_MS } from "../api";
import { isStaleAssetSelection } from "../assetSelection";
import { useAccountQuery } from "../useAccountQuery";
import { AccountState } from "./AccountState";
import { ActionModal } from "./ActionModal";
import { ReplaceHashboardDialog } from "./ReplaceHashboardDialog";
import {
  type AccountMiningBucket,
  AssetAssignmentIntent,
  type AssetDiscrepancy,
  AssetDiscrepancyCondition,
  MiningAssetKind,
} from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import { Alert } from "@/shared/assets/icons";
import { iconSizes } from "@/shared/assets/icons/constants";
import Button, { sizes } from "@/shared/components/Button";
import Checkbox from "@/shared/components/Checkbox";
import SettingsEmptyState from "@/shared/components/SettingsEmptyState";
import { pushToast, STATUSES } from "@/shared/features/toaster";
import { formatTimestamp } from "@/shared/utils/formatTimestamp";

const CONDITION_LABEL: Record<AssetDiscrepancyCondition, string> = {
  [AssetDiscrepancyCondition.UNSPECIFIED]: "Unknown condition",
  [AssetDiscrepancyCondition.REPLACEMENT_SUGGESTED]: "Replacement suggested",
  [AssetDiscrepancyCondition.MISSING]: "Board missing",
  [AssetDiscrepancyCondition.LOCATION_UNKNOWN]: "Location unknown",
  [AssetDiscrepancyCondition.INVENTORY_UNAVAILABLE]: "Inventory unavailable",
  [AssetDiscrepancyCondition.NEEDS_REVIEW]: "Needs review",
};

const discrepancyKey = (row: AssetDiscrepancy) => String(row.oldBoard?.id ?? 0n);

const isSuggested = (row: AssetDiscrepancy) =>
  row.condition === AssetDiscrepancyCondition.REPLACEMENT_SUGGESTED && !!row.oldBoard && !!row.suggestedBoard;

const Field = ({ label, children }: { label: string; children: ReactNode }) => (
  <div className="flex flex-col gap-0.5">
    <span className="text-200 text-text-primary-50">{label}</span>
    <span className="text-300 text-text-primary">{children}</span>
  </div>
);

// Host-only review of allocations that no longer match current inventory for one
// client, including boards it has delegated to subclients. Rendered inside the
// client management view, where replacement authority exists.
const AccountAssetDiscrepancies = ({
  child,
  onChanged,
}: {
  child: Pick<AccountMiningBucket, "accountId" | "name" | "suspended">;
  onChanged: () => void;
}) => {
  const { account, client, readOnly = false } = useRequiredAccountScope();
  const [selected, setSelected] = useState<string[]>([]);
  const [confirming, setConfirming] = useState<AssetDiscrepancy[] | null>(null);
  const [choosing, setChoosing] = useState<AssetDiscrepancy | null>(null);
  const [revoking, setRevoking] = useState<AssetDiscrepancy | null>(null);
  const [conflictNotice, setConflictNotice] = useState("");
  const [pending, setPending] = useState(false);
  const load = useCallback(
    (signal: AbortSignal) =>
      client.listAccountAssetDiscrepancies(
        { accountId: account.accountId, clientAccountId: child.accountId },
        { timeoutMs: ACCOUNT_READ_TIMEOUT_MS, signal },
      ),
    [account.accountId, client, child.accountId],
  );
  const query = useAccountQuery(load, true, true, POLL_INTERVAL_MS);
  const data = query.data;
  const canManage = !!data?.canManage && !readOnly && !child.suspended;
  const rows = data?.discrepancies ?? [];
  // A background refresh can resolve or revalidate a row; keep only selections
  // that still point at a currently suggested pair.
  const selectableKeys = new Set(rows.filter(isSuggested).map(discrepancyKey));
  const liveSelection = selected.filter((key) => selectableKeys.has(key));
  if (query.data && liveSelection.length !== selected.length) setSelected(liveSelection);
  const selectedRows = rows.filter((row) => isSuggested(row) && liveSelection.includes(discrepancyKey(row)));
  const refresh = useCallback(() => {
    query.refresh();
    onChanged();
  }, [query, onChanged]);

  const transfer = async (pairs: AssetDiscrepancy[]) => {
    if (pending || !canManage) return;
    setPending(true);
    try {
      try {
        await client.replaceAccountHashboard({
          accountId: account.accountId,
          pairs: pairs.map((row) => ({ oldBoard: row.oldBoard, replacementBoard: row.suggestedBoard })),
        });
      } catch (error) {
        if (isStaleAssetSelection(error)) {
          refresh();
          setConflictNotice("Allocations or inventory changed. Review the refreshed rows and confirm again.");
          return;
        }
        throw error;
      }
      setConflictNotice("");
      pushToast({
        message:
          pairs.length === 1
            ? "Hashboard allocation transferred."
            : `Transferred ${pairs.length.toLocaleString()} hashboard allocations.`,
        status: STATUSES.success,
      });
      setConfirming(null);
      setSelected([]);
      refresh();
    } finally {
      setPending(false);
    }
  };

  const revoke = async (row: AssetDiscrepancy) => {
    if (pending || !canManage || !row.oldBoard) return;
    setPending(true);
    try {
      try {
        await client.assignAccountAssets({
          accountId: account.accountId,
          childAccountId: child.accountId,
          intent: AssetAssignmentIntent.RECALL,
          assets: [
            { kind: MiningAssetKind.HASHBOARD, id: row.oldBoard.id, expectedRevision: row.oldBoard.expectedRevision },
          ],
        });
      } catch (error) {
        if (isStaleAssetSelection(error)) {
          refresh();
          setConflictNotice("Allocations or inventory changed. Review the refreshed rows and try again.");
          return;
        }
        throw error;
      }
      setConflictNotice("");
      pushToast({ message: "Allocation revoked to host inventory.", status: STATUSES.success });
      setRevoking(null);
      refresh();
    } finally {
      setPending(false);
    }
  };

  if (!data)
    return (
      <AccountState
        title="Could not load discrepancies"
        loading={query.loading}
        error={query.error}
        retry={query.refresh}
      />
    );

  return (
    <div className="flex flex-col gap-4">
      {!data.inventoryAvailable ? (
        <div className="flex items-start gap-2 rounded-lg bg-intent-warning-10 p-3 text-300 text-text-primary">
          <Alert width={iconSizes.small} className="mt-0.5 shrink-0 text-intent-warning-fill" />
          <span>
            Current inventory for one or more boards cannot be read. This review is incomplete and is not a verified
            clean result.
          </span>
        </div>
      ) : null}
      {conflictNotice ? (
        <div className="flex items-start gap-2 rounded-lg bg-intent-warning-10 p-3 text-300 text-text-primary">
          <Alert width={iconSizes.small} className="mt-0.5 shrink-0 text-intent-warning-fill" />
          <span>{conflictNotice}</span>
        </div>
      ) : null}
      {rows.length === 0 ? (
        <SettingsEmptyState
          title="No discrepancies"
          description={
            data.inventoryAvailable
              ? `${child.name}'s allocations match current inventory.`
              : "No discrepancies in the inventory that could be read."
          }
        />
      ) : (
        <>
          {canManage && selectedRows.length > 0 ? (
            <div className="bg-surface-elevated flex flex-wrap items-center justify-between gap-3 rounded-lg p-3">
              <span className="text-300 text-text-primary">
                {selectedRows.length.toLocaleString()} clear replacement{selectedRows.length === 1 ? "" : "s"} selected
              </span>
              <div className="flex gap-2">
                <Button variant="secondary" size={sizes.compact} text="Clear" onClick={() => setSelected([])} />
                <Button
                  variant="primary"
                  size={sizes.compact}
                  text="Confirm selected replacements"
                  onClick={() => setConfirming(selectedRows)}
                />
              </div>
            </div>
          ) : null}
          <ul className="flex flex-col gap-3">
            {rows.map((row) => {
              const key = discrepancyKey(row);
              const suggested = isSuggested(row);
              const slot =
                row.lastPosition > 0
                  ? `${row.lastContainerName || "Unknown container"} · Module ${row.lastModuleId} · Slot ${row.lastPosition}`
                  : row.lastContainerName || "Unknown location";
              return (
                <li key={key} className="flex flex-col gap-3 rounded-lg border border-border-5 p-4">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="flex items-start gap-2">
                      {suggested && canManage ? (
                        <Checkbox
                          ariaLabel={`Select ${row.oldBoardLabel} for batch confirmation`}
                          className="mt-0.5 shrink-0"
                          checked={liveSelection.includes(key)}
                          onChange={(event) =>
                            setSelected((previous) =>
                              event.target.checked ? [...previous, key] : previous.filter((value) => value !== key),
                            )
                          }
                        />
                      ) : null}
                      <span className="flex items-center gap-1.5 text-300 text-intent-warning-fill">
                        <Alert width={iconSizes.small} className="shrink-0" />
                        {CONDITION_LABEL[row.condition] ?? "Needs review"}
                      </span>
                    </div>
                    {row.evidenceTime ? (
                      <span className="text-200 text-text-primary-50">
                        Evidence {formatTimestamp(Number(row.evidenceTime.seconds))}
                      </span>
                    ) : null}
                  </div>
                  <div className="grid gap-3 tablet:grid-cols-3 phone:grid-cols-1">
                    <Field label="Allocated board">{row.oldBoardLabel || `Board ${row.oldBoard?.id}`}</Field>
                    <Field label="Owner">{row.ownerAccountName || child.name}</Field>
                    <Field label="Last confirmed location">{slot}</Field>
                  </div>
                  {suggested ? (
                    <div className="grid gap-3 tablet:grid-cols-3 phone:grid-cols-1">
                      <Field label="Suggested replacement">
                        {row.suggestedBoardLabel || `Board ${row.suggestedBoard?.id}`}
                      </Field>
                      <Field label="Replacement location">{row.suggestedContainerName || "Same container"}</Field>
                    </div>
                  ) : row.reason ? (
                    <p className="text-200 text-text-primary-50">{row.reason}</p>
                  ) : null}
                  {canManage ? (
                    <div className="flex flex-wrap gap-2">
                      {suggested ? (
                        <Button
                          variant="primary"
                          size={sizes.compact}
                          text="Review replacement"
                          onClick={() => setConfirming([row])}
                        />
                      ) : null}
                      {row.condition !== AssetDiscrepancyCondition.INVENTORY_UNAVAILABLE && row.oldBoard ? (
                        <Button
                          variant="secondary"
                          size={sizes.compact}
                          text="Choose replacement"
                          onClick={() => setChoosing(row)}
                        />
                      ) : null}
                      {row.condition !== AssetDiscrepancyCondition.INVENTORY_UNAVAILABLE && row.oldBoard ? (
                        <Button
                          variant="textOnly"
                          size={sizes.compact}
                          textColor="text-intent-critical-fill"
                          text="Revoke allocation"
                          onClick={() => setRevoking(row)}
                        />
                      ) : null}
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
        </>
      )}

      {confirming ? (
        <ActionModal
          presentation="dialog"
          title={confirming.length === 1 ? "Review replacement" : `Review ${confirming.length} replacements`}
          confirm={confirming.length === 1 ? "Transfer allocation" : `Transfer ${confirming.length} allocations`}
          valid={!pending}
          onDismiss={() => setConfirming(null)}
          onSubmit={() => transfer(confirming)}
        >
          <p>
            The client and subclient stay the same. Each old board returns to host inventory and its replacement
            receives the allocation, effective now. Past readings stay with the old board.
          </p>
          <ul className="flex flex-col gap-2">
            {confirming.map((row) => (
              <li key={discrepancyKey(row)} className="text-300 text-text-primary">
                <span>{row.oldBoardLabel || `Board ${row.oldBoard?.id}`}</span>
                <span className="text-text-primary-50"> → </span>
                <span>{row.suggestedBoardLabel || `Board ${row.suggestedBoard?.id}`}</span>
                <span className="block text-200 text-text-primary-50">Owner {row.ownerAccountName || child.name}</span>
              </li>
            ))}
          </ul>
          <p className="text-200 text-text-primary-50">
            The reviewed evidence is revalidated before the transfer. A changed or invalid proposal is rejected and
            needs a refreshed review.
          </p>
        </ActionModal>
      ) : null}

      {revoking ? (
        <ActionModal
          presentation="dialog"
          title="Revoke allocation?"
          confirm="Revoke allocation"
          valid={!pending}
          onDismiss={() => setRevoking(null)}
          onSubmit={() => revoke(revoking)}
        >
          <p>
            Return {revoking.oldBoardLabel || `Board ${revoking.oldBoard?.id}`} to host inventory and remove both client
            and subclient allocation. Board identity and historical records are preserved.
          </p>
          <p className="text-200 text-text-primary-50">
            This is not the same as recalling a subclient allocation to its parent.
          </p>
        </ActionModal>
      ) : null}

      {choosing && choosing.oldBoard ? (
        <ReplaceHashboardDialog
          oldBoard={{
            id: choosing.oldBoard.id,
            revision: choosing.oldBoard.expectedRevision,
            label: choosing.oldBoardLabel || `Board ${choosing.oldBoard.id}`,
          }}
          onDismiss={() => setChoosing(null)}
          onConflict={() => {
            setChoosing(null);
            refresh();
            setConflictNotice("Allocations or inventory changed. Review the refreshed rows and select again.");
          }}
          onReplaced={() => {
            setChoosing(null);
            setConflictNotice("");
            refresh();
          }}
        />
      ) : null}
    </div>
  );
};
export default AccountAssetDiscrepancies;
