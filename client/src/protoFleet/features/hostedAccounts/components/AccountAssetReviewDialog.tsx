import { type ReactNode, useState } from "react";

import { useRequiredAccountScope } from "../AccountScope";
import { conditionLabel, discrepancyReason, isSuggested, oldLabel, suggestedLabel } from "../assetDiscrepancy";
import { isStaleAssetSelection } from "../assetSelection";
import { ReplacementBoardSelect } from "./ReplaceHashboardDialog";
import {
  type AccountAsset,
  type AccountMiningBucket,
  AssetAssignmentIntent,
  type AssetDiscrepancy,
  AssetDiscrepancyCondition,
  MiningAssetKind,
} from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { Alert, ArrowRight, Dismiss } from "@/shared/assets/icons";
import { iconSizes } from "@/shared/assets/icons/constants";
import Callout from "@/shared/components/Callout";
import Modal from "@/shared/components/Modal";
import { pushToast, STATUSES } from "@/shared/features/toaster";

// One client's single allocation discrepancy, opened from the inline asset list.
// Review, a manual replacement picker, and a revoke confirmation are three steps
// of the same dialog: it stays one modal of one size, and each step past review
// returns with a back arrow instead of opening a new surface.
const AccountAssetReviewDialog = ({
  discrepancy,
  child,
  canManage,
  onChanged,
  onDismiss,
}: {
  discrepancy: AssetDiscrepancy;
  child: Pick<AccountMiningBucket, "accountId" | "name">;
  canManage: boolean;
  onChanged: () => void;
  onDismiss: () => void;
}) => {
  const { account, client } = useRequiredAccountScope();
  const [mode, setMode] = useState<"review" | "manual" | "revoke">("review");
  const [manualReplacement, setManualReplacement] = useState<AccountAsset | null>(null);
  const [pending, setPending] = useState(false);
  const [conflictNotice, setConflictNotice] = useState("");
  const [errorMessage, setErrorMessage] = useState("");

  const suggested = isSuggested(discrepancy);
  const reason = discrepancyReason(discrepancy);
  const canRevoke = discrepancy.condition !== AssetDiscrepancyCondition.INVENTORY_UNAVAILABLE && !!discrepancy.oldBoard;

  const goto = (next: "review" | "manual" | "revoke") => {
    setManualReplacement(null);
    setConflictNotice("");
    setErrorMessage("");
    setMode(next);
  };

  // One lifecycle for every mutation: a stale precondition refreshes the list and
  // explains the retry inline; any other failure surfaces its message in the
  // dialog; success toasts and closes.
  const mutate = async (call: () => Promise<unknown>, successMessage: string) => {
    if (pending || !canManage) return;
    setPending(true);
    setConflictNotice("");
    setErrorMessage("");
    try {
      try {
        await call();
      } catch (error) {
        if (isStaleAssetSelection(error)) {
          onChanged();
          setConflictNotice("Allocations or inventory changed. Review the refreshed rows and try again.");
          return;
        }
        setErrorMessage(getErrorMessage(error));
        return;
      }
      pushToast({ message: successMessage, status: STATUSES.success });
      onChanged();
      onDismiss();
    } finally {
      setPending(false);
    }
  };

  const transfer = () =>
    mutate(
      () =>
        client.replaceAccountHashboard({
          accountId: account.accountId,
          oldBoard: discrepancy.oldBoard,
          replacementBoard: discrepancy.suggestedBoard,
          fromDiscrepancy: true,
        }),
      "Hashboard allocation transferred.",
    );

  const manualTransfer = () => {
    if (!discrepancy.oldBoard || !manualReplacement) return;
    return mutate(
      () =>
        client.replaceAccountHashboard({
          accountId: account.accountId,
          oldBoard: discrepancy.oldBoard,
          replacementBoard: { id: manualReplacement.id, expectedRevision: manualReplacement.revision },
          fromDiscrepancy: true,
        }),
      "Hashboard allocation transferred.",
    );
  };

  const revoke = () => {
    if (!discrepancy.oldBoard) return;
    return mutate(
      () =>
        client.assignAccountAssets({
          accountId: account.accountId,
          childAccountId: child.accountId,
          intent: AssetAssignmentIntent.RECALL,
          fromDiscrepancy: true,
          assets: [
            {
              kind: MiningAssetKind.HASHBOARD,
              id: discrepancy.oldBoard!.id,
              expectedRevision: discrepancy.oldBoard!.expectedRevision,
            },
          ],
        }),
      "Allocation revoked to host inventory.",
    );
  };

  const notices = (
    <>
      {conflictNotice ? <Callout intent="warning" title={conflictNotice} prefixIcon={<Alert />} /> : null}
      {errorMessage ? <Callout intent="danger" title={errorMessage} prefixIcon={<Alert />} /> : null}
    </>
  );

  // A back arrow on a step past review; a close icon on review itself. Both are
  // inert while a mutation is in flight.
  const header = (
    back: boolean,
  ): { icon: ReactNode; iconAriaLabel: string; onIconClick: () => void; onDismiss?: () => void } => ({
    icon: back ? <ArrowRight className="rotate-180" /> : <Dismiss />,
    iconAriaLabel: back ? "Back" : "Close",
    onIconClick: () => {
      if (pending) return;
      if (back) goto("review");
      else onDismiss();
    },
    onDismiss: pending ? undefined : onDismiss,
  });

  if (mode === "manual" && discrepancy.oldBoard) {
    return (
      <Modal
        open
        manageFocus
        title="Choose replacement"
        dialogLabel="Choose replacement"
        {...header(true)}
        buttons={[
          {
            text: "Transfer allocation",
            variant: "primary",
            loading: pending,
            disabled: !manualReplacement || !canManage,
            dismissModalOnClick: false,
            onClick: manualTransfer,
          },
        ]}
      >
        <div className="flex flex-col gap-4 text-300 text-text-primary">
          <p>
            Transfer the allocation for <span className="font-mono">{oldLabel(discrepancy)}</span> to the selected
            replacement. Past readings stay with the old board.
          </p>
          <ReplacementBoardSelect
            oldBoard={{
              id: discrepancy.oldBoard.id,
              revision: discrepancy.oldBoard.expectedRevision,
              label: oldLabel(discrepancy),
            }}
            replacement={manualReplacement}
            onChange={setManualReplacement}
          />
          {notices}
        </div>
      </Modal>
    );
  }

  if (mode === "revoke") {
    return (
      <Modal
        open
        manageFocus
        title="Revoke allocation?"
        dialogLabel="Revoke allocation"
        {...header(true)}
        buttons={[
          {
            text: "Revoke allocation",
            variant: "danger",
            loading: pending,
            disabled: !canManage,
            dismissModalOnClick: false,
            onClick: revoke,
          },
        ]}
      >
        <div className="flex flex-col gap-3 text-300 text-text-primary">
          <p>
            Return <span className="font-mono">{oldLabel(discrepancy)}</span> to host inventory and remove both client
            and subclient allocation. Board identity and historical records are preserved.
          </p>
          <p className="text-200 text-text-primary-50">
            This is not the same as recalling a subclient allocation to its parent.
          </p>
          {notices}
        </div>
      </Modal>
    );
  }

  const buttons = canManage
    ? [
        ...(suggested
          ? [
              {
                text: "Confirm replacement",
                variant: "primary" as const,
                loading: pending,
                dismissModalOnClick: false,
                onClick: transfer,
              },
            ]
          : []),
        ...(canRevoke
          ? [
              {
                text: "Choose replacement",
                variant: "secondary" as const,
                dismissModalOnClick: false,
                onClick: () => goto("manual"),
              },
              {
                text: "Revoke allocation",
                variant: "secondaryDanger" as const,
                dismissModalOnClick: false,
                onClick: () => goto("revoke"),
              },
            ]
          : []),
      ]
    : [];

  return (
    <Modal
      open
      manageFocus
      title="Review discrepancy"
      dialogLabel="Review discrepancy"
      {...header(false)}
      buttons={buttons.length ? buttons : undefined}
    >
      <div className="flex flex-col gap-4 text-300 text-text-primary">
        <span className="flex items-center gap-1.5 text-intent-critical-fill">
          <Alert width={iconSizes.small} className="shrink-0" />
          {conditionLabel(discrepancy)}
        </span>
        <p className="font-mono">
          {oldLabel(discrepancy)}
          {suggested ? (
            <>
              <span className="text-text-primary-50"> → </span>
              {suggestedLabel(discrepancy)}
            </>
          ) : null}
        </p>
        {reason ? <p>{reason}</p> : null}
        {suggested ? (
          <p className="text-200 text-text-primary-50">
            The old board returns to host inventory and the replacement takes over its allocation, effective now. Past
            readings stay with the old board.
          </p>
        ) : null}
        {notices}
      </div>
    </Modal>
  );
};

export default AccountAssetReviewDialog;
