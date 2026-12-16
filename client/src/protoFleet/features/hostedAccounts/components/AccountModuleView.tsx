import { useCallback, useMemo, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";

import { accountModuleSource } from "../accountModuleSource";
import { useRequiredAccountScope } from "../AccountScope";
import { ACCOUNT_READ_TIMEOUT_MS } from "../api";
import { accountPath, can } from "../capabilities";
import { useAccountQuery } from "../useAccountQuery";
import { AccountState } from "./AccountState";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import { ConfigurationSelector } from "@/protoFleet/features/poolConfigurations/ConfigurationSelector";
// eslint-disable-next-line no-restricted-imports -- ProtoOS embedding exception; see client/AGENTS.md
import { FleetAdapter } from "@/protoOS/api/adapters/fleet";
// eslint-disable-next-line no-restricted-imports -- ProtoOS embedding exception; see client/AGENTS.md
import { MinerHostingProvider } from "@/protoOS/contexts/MinerHostingContext";
// eslint-disable-next-line no-restricted-imports -- ProtoOS embedding exception; see client/AGENTS.md
import { ModuleOnlyView } from "@/protoOS/router";
import { Dismiss } from "@/shared/assets/icons";
import Breadcrumb from "@/shared/components/Breadcrumb";
import Button, { sizes, variants } from "@/shared/components/Button";

/** One module that the account holds, in the read-only ProtoOS module view. */
const AccountModuleView = () => {
  const scope = useRequiredAccountScope();
  const { account, client, readOnly } = scope;
  const { assetId = "" } = useParams();
  const navigate = useNavigate();
  const [changingPools, setChangingPools] = useState(false);
  const valid = /^[1-9]\d*$/.test(assetId);
  const moduleId = valid ? BigInt(assetId) : 0n;
  const assetsPath = accountPath(account.accountId, "assets");
  // Revalidate admission as well as the readings fetched by the adapter.
  const load = useCallback(
    (signal: AbortSignal) =>
      client.getAccountModuleView(
        { accountId: account.accountId, moduleId },
        { timeoutMs: ACCOUNT_READ_TIMEOUT_MS, signal },
      ),
    [account.accountId, client, moduleId],
  );
  const query = useAccountQuery(load, valid, true, POLL_INTERVAL_MS);
  const adapter = useMemo(
    () => FleetAdapter.fromSource(accountModuleSource(client, account.accountId, moduleId)),
    [client, account.accountId, moduleId],
  );
  const view = query.data?.module;
  const asset = view?.asset;
  const canChangePools = !!asset?.canChangePools && can(account, 4n) && !readOnly;
  if (changingPools && !canChangePools) setChangingPools(false);
  const close = () => navigate(assetsPath);
  const name = asset?.name || "Module";

  if (!view)
    return (
      <div className="flex flex-col gap-6">
        <Breadcrumb segments={[{ label: "Mining assets", to: assetsPath }, { label: "Module" }]} />
        <AccountState loading={query.loading} error={query.error} retry={query.refresh} />
        {!valid || (!query.loading && !query.error) ? (
          <p>
            This module is unavailable in this account. Retained chart history does not grant access to current details.
          </p>
        ) : null}
      </div>
    );

  return (
    <>
      <MinerHostingProvider
        // Unique per account and module, so a change of module clears the ProtoOS store.
        baseUrl={`/accounts/${encodeURIComponent(account.accountId)}/modules/${assetId}`}
        minerRoot={assetsPath}
        closeButton={
          <div className="flex min-w-0 items-center gap-3">
            <Button
              ariaLabel="Close"
              variant={variants.secondary}
              size={sizes.base}
              prefixIcon={<Dismiss />}
              onClick={close}
            />
            <span className="truncate text-heading-100 text-text-primary">{name}</span>
          </div>
        }
        onClose={close}
        mode="fleet"
        metadata={{ minerName: name }}
        adapter={adapter}
      >
        <ModuleOnlyView
          tankId={String(view.tankPosition)}
          moduleId={String(view.modulePosition)}
          headerActions={
            <>
              {query.error ? (
                <div className="w-full">
                  <AccountState error={query.error} retry={query.refresh} title="Could not refresh module" />
                </div>
              ) : null}
              {canChangePools ? (
                <Button
                  variant={variants.secondary}
                  size={sizes.compact}
                  text="Edit pool"
                  onClick={() => setChangingPools(true)}
                />
              ) : null}
            </>
          }
        />
      </MinerHostingProvider>
      {changingPools && asset ? (
        <ConfigurationSelector
          deviceIds={[]}
          boards={{ moduleIds: [asset.id] }}
          onDismiss={() => setChangingPools(false)}
          onApplied={query.refresh}
        />
      ) : null}
    </>
  );
};

export default AccountModuleView;
