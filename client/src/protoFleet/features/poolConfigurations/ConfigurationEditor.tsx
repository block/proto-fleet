import { useState } from "react";

import { usePoolConfigurationClient } from "./api";
import { ConfigurationReview } from "./ConfigurationReview";
import {
  blankPool,
  canPreservePassword,
  configurationChanges,
  configurationDraft,
  minerWorkerTemplate,
  type PoolDraft,
  poolInput,
} from "./draft";
import { PoolConnectionTest } from "./PoolConnectionTest";
import type {
  Configuration,
  ReportedPool,
  ReviewEditResponse,
} from "@/protoFleet/api/generated/poolconfigurations/v1/poolconfigurations_pb";
import { ActionModal } from "@/protoFleet/features/hostedAccounts/components/ActionModal";
import { fleetUsernameHelperText, validateURLScheme } from "@/shared/components/MiningPools/PoolForm/constants";
import { ConfigurationForm } from "@/shared/components/PoolConfigurations/ConfigurationForm";

export const ConfigurationEditor = ({
  original,
  devicePools,
  sourceUnavailable = false,
  onSaved,
  onDismiss,
}: {
  original?: Configuration;
  devicePools?: ReportedPool[];
  sourceUnavailable?: boolean;
  onSaved: (configuration: Configuration, operationId: string) => void;
  onDismiss: () => void;
}) => {
  const { client, accountId } = usePoolConfigurationClient();
  const [name, setName] = useState(original?.name ?? "");
  // Device usernames already include any worker suffix. Start with new slots
  // and literal usernames so applying the copy cannot append a second suffix.
  const [pools, setPools] = useState(
    () =>
      devicePools?.map(({ url, username }) => ({ ...blankPool(), url, username, workerTemplate: "" })) ??
      configurationDraft(original),
  );
  const [review, setReview] = useState<ReviewEditResponse>();
  const validPool = (pool: PoolDraft) =>
    !!pool.url &&
    !validateURLScheme(pool.url) &&
    !!pool.username.trim() &&
    (!pool.preservePassword || canPreservePassword(pool, original));
  const valid = !sourceUnavailable && !!name.trim() && pools.length > 0 && pools.length <= 3 && pools.every(validPool);
  const confirm = async (reviewId: string, current: () => boolean) => {
    const saved = await client.confirmReview({ accountId, reviewId });
    if (!current()) return;
    if (!saved.configuration) throw new Error("Saved configuration was not returned. Refresh and try again.");
    onSaved(saved.configuration, saved.operationId);
    onDismiss();
  };
  if (review)
    return (
      <ConfigurationReview
        review={review}
        editing
        changes={original ? configurationChanges(original, name, pools) : undefined}
        onDismiss={() => setReview(undefined)}
        onApplied={(configuration, operationId) => {
          onSaved(configuration, operationId);
          onDismiss();
        }}
      />
    );
  return (
    <ActionModal
      title={original ? "Edit pool configuration" : "Create pool configuration"}
      confirm={original && original.assignedCount > 0n ? "Review changes" : "Save configuration"}
      valid={valid}
      onDismiss={onDismiss}
      onSubmit={async (current) => {
        const configuration = { name: name.trim(), pools: pools.map(poolInput) };
        if (original) {
          const reviewed = await client.reviewEdit({
            accountId,
            configurationId: original.configurationId,
            expectedVersion: original.version,
            configuration,
          });
          if (!current()) return;
          if (reviewed.affectedMiners || reviewed.affectedHashboards) setReview(reviewed);
          else await confirm(reviewed.reviewId, current);
        } else {
          const created = await client.createConfiguration({ accountId, configuration });
          if (!current()) return;
          if (!created.configuration) throw new Error("Saved configuration was not returned. Refresh and try again.");
          onSaved(created.configuration, "");
          onDismiss();
        }
      }}
    >
      {sourceUnavailable ? (
        <p role="alert">Fleet could not refresh the assignment. You can save when the connection returns.</p>
      ) : null}
      {devicePools ? (
        <p className="text-300 text-text-primary-70">
          Saving a copy leaves the device unchanged. Enter any required pool passwords. If this is your first
          configuration, Fleet will use it as the default for future allocations.
        </p>
      ) : null}
      {pools.length > 3 ? <p role="alert">Keep one primary pool and up to two backups before saving.</p> : null}
      <ConfigurationForm
        name={name}
        onChangeName={setName}
        pools={pools}
        onChangePools={setPools}
        newPool={blankPool}
        validateURL={validateURLScheme}
        hasSavedPassword={(pool) =>
          original?.pools.some((saved) => saved.slotId === pool.slotId && saved.hasPassword) ?? false
        }
        canPreservePassword={(pool) => canPreservePassword(pool, original)}
        usernameHelp={(pool) => {
          if (pool.workerTemplate === minerWorkerTemplate) return fleetUsernameHelperText;
          if (pool.workerTemplate) return "Saved worker naming will be preserved.";
          return "This username is applied as entered.";
        }}
        connectionTest={(pool) => <PoolConnectionTest pool={pool} original={original} valid={validPool(pool)} />}
      />
    </ActionModal>
  );
};
