import { useCallback, useState } from "react";
import { create } from "@bufbuild/protobuf";
import { ConnectError } from "@connectrpc/connect";

import {
  buildPlan,
  clientTypeLabel,
  defaultTargets,
  existingPrefix,
  issueLines,
  minerStatusText,
  poolLine,
  targetLabel,
  targetNew,
  targetOwn,
  type Targets,
  targetSkip,
} from "./plan";
import { foremanImportClient } from "@/protoFleet/api/clients";
import {
  CustomerImportAction,
  type CustomerImportClientResult,
  type CustomerImportResult,
  type ForemanClient,
  ImportCustomersRequestSchema,
  ListForemanClientsRequestSchema,
  PreviewCustomerImportRequestSchema,
} from "@/protoFleet/api/generated/foremanimport/v1/foremanimport_pb";
import type { Account } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { useRpcErrorReporter } from "@/protoFleet/api/useRpcErrorReporter";
import { variants } from "@/shared/components/Button";
import Checkbox from "@/shared/components/Checkbox";
import Input from "@/shared/components/Input";
import Modal from "@/shared/components/Modal";
import Select from "@/shared/components/Select";

type Step = "key" | "targets" | "preview" | "result";

interface Props {
  // Account that is the parent of the client accounts.
  accountId: string;
  // Client accounts that exist. The user can select one as a target.
  accounts: Account[];
  onDismiss: () => void;
  // Called after an import changed accounts or allocations.
  onImported: () => void;
}

const count = (value: number, singular: string, plural: string) =>
  `${value.toLocaleString()} ${value === 1 ? singular : plural}`;

const ClientResult = ({ result, applied }: { result: CustomerImportClientResult; applied: boolean }) => {
  const ownMiners = result.action === CustomerImportAction.OWN_MINERS;
  const lines = issueLines(result);
  const pools = poolLine(result);
  return (
    <li
      className="flex flex-col gap-1 rounded-lg border border-border-5 p-3"
      data-testid="foreman-import-client-result"
    >
      <div className="text-emphasis-300 text-text-primary">
        {result.foremanClientName} → {targetLabel(result, applied)}
      </div>
      <div className="text-300 text-text-primary-70">
        {ownMiners
          ? `${count(result.minersUnchanged, "miner stays", "miners stay")} with your own account.`
          : `${count(result.minersAllocated, "miner", "miners")} ${applied ? "allocated" : "to allocate"}. ${count(result.minersUnchanged, "miner", "miners")} already allocated to this client.`}
      </div>
      {pools ? (
        <div
          className={`text-300 ${pools.warning ? "text-intent-warning-fill" : "text-text-primary-70"}`}
          data-testid="foreman-import-pools"
        >
          {pools.text}
        </div>
      ) : null}
      {lines.map((line) => (
        <div key={line} className="text-300 text-intent-warning-fill">
          {line}
        </div>
      ))}
      {result.error ? <div className="text-300 text-intent-critical-fill">{result.error}</div> : null}
      {result.issues.length > 0 ? (
        <details className="text-200 text-text-primary-70">
          <summary className="cursor-pointer">
            Show {result.issues.length === lines.length ? "the" : "the first"}{" "}
            {count(result.issues.length, "miner", "miners")}
          </summary>
          <ul className="mt-1 flex flex-col gap-0.5">
            {result.issues.map((issue) => (
              <li key={`${issue.macAddress}-${issue.name}-${issue.status}`}>
                {issue.name || issue.macAddress || issue.ipAddress}:{" "}
                {minerStatusText(issue.status, issue.ownerAccountName)}
              </li>
            ))}
          </ul>
        </details>
      ) : null}
    </li>
  );
};

const ForemanCustomerImport = ({ accountId, accounts, onDismiss, onImported }: Props) => {
  const reportRpcError = useRpcErrorReporter();
  const [step, setStep] = useState<Step>("key");
  const [apiKey, setApiKey] = useState("");
  const [clients, setClients] = useState<ForemanClient[]>([]);
  const [targets, setTargets] = useState<Targets>({});
  const [importTags, setImportTags] = useState(true);
  const [allowPoolRemoval, setAllowPoolRemoval] = useState(false);
  const [result, setResult] = useState<CustomerImportResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const run = useCallback(
    async (action: () => Promise<void>) => {
      setBusy(true);
      setError("");
      try {
        await action();
      } catch (caught) {
        if (caught instanceof ConnectError) {
          reportRpcError(caught, { onError: setError, fallback: "An unexpected error occurred" });
        } else {
          setError(getErrorMessage(caught));
        }
      } finally {
        setBusy(false);
      }
    },
    [reportRpcError],
  );

  const plan = () => buildPlan({ apiKey, accountId, clients, targets, importTags, allowPoolRemoval });
  const selected = clients.filter((client) => (targets[client.id] ?? targetSkip) !== targetSkip).length;

  const listClients = () =>
    run(async () => {
      const response = await foremanImportClient.listForemanClients(
        create(ListForemanClientsRequestSchema, { apiKey, accountId }),
      );
      setClients(response.clients);
      setTargets(defaultTargets(response.clients));
      setStep("targets");
    });

  const preview = () =>
    run(async () => {
      const response = await foremanImportClient.previewCustomerImport(
        create(PreviewCustomerImportRequestSchema, { plan: plan() }),
      );
      setResult(response.result ?? null);
      setStep("preview");
    });

  const importCustomers = () =>
    run(async () => {
      const response = await foremanImportClient.importCustomers(
        create(ImportCustomersRequestSchema, { plan: plan() }),
      );
      setResult(response.result ?? null);
      setStep("result");
      onImported();
    });

  const targetOptions = [
    { value: targetSkip, label: "Do not import" },
    { value: targetOwn, label: "My own miners" },
    { value: targetNew, label: "New client" },
    ...accounts.map((account) => ({ value: existingPrefix + account.accountId, label: `Client: ${account.name}` })),
  ];

  const buttons = {
    key: [
      {
        text: "Continue",
        variant: variants.primary,
        // The window stays open for the next step.
        dismissModalOnClick: false,
        onClick: () => void listClients(),
        disabled: !apiKey || busy,
        loading: busy,
      },
    ],
    targets: [
      {
        text: "Preview",
        variant: variants.primary,
        // The window stays open for the next step.
        dismissModalOnClick: false,
        onClick: () => void preview(),
        disabled: selected === 0 || busy,
        loading: busy,
      },
    ],
    preview: [
      { text: "Back", variant: variants.secondary, onClick: () => setStep("targets"), disabled: busy },
      {
        text: "Import",
        variant: variants.primary,
        // The window stays open for the next step.
        dismissModalOnClick: false,
        onClick: () => void importCustomers(),
        disabled: busy,
        loading: busy,
      },
    ],
    // The primary button of the window calls onDismiss.
    result: [{ text: "Done", variant: variants.primary }],
  }[step];

  const descriptions: Record<Step, string> = {
    key: "Create client accounts from your Foreman clients and allocate their miners. Fleet uses the API key for this import only and does not keep it.",
    targets: "Select what each Foreman client becomes in Fleet. The next step shows the result before a change occurs.",
    preview: "No change has occurred. Examine the result, then select Import.",
    result: "The import is complete. You can do the import again safely.",
  };

  return (
    <Modal
      open
      title="Import from Foreman"
      description={descriptions[step]}
      onDismiss={busy ? undefined : onDismiss}
      buttons={buttons}
      testId="foreman-customer-import"
    >
      <div className="flex flex-col gap-4 p-4">
        {step === "key" ? (
          <Input
            id="foremanCustomerApiKey"
            label="Foreman API key"
            type="password"
            initValue={apiKey}
            onChange={setApiKey}
          />
        ) : null}

        {step === "targets" ? (
          <>
            {clients.length === 0 ? (
              <div className="text-300 text-text-primary-70">The API key can read no Foreman client.</div>
            ) : null}
            <ul className="flex flex-col gap-3">
              {clients.map((client) => (
                <li key={client.id} className="flex flex-col gap-2" data-testid="foreman-import-client">
                  <div className="text-300 text-text-primary">
                    <span className="text-emphasis-300">{client.name}</span>
                    <span className="text-text-primary-70">
                      {" · "}
                      {[clientTypeLabel(client.type), count(client.minerCount, "miner", "miners")]
                        .filter(Boolean)
                        .join(" · ")}
                    </span>
                  </div>
                  <Select
                    id={`foreman-target-${client.id}`}
                    label={`Target for ${client.name}`}
                    options={targetOptions}
                    value={targets[client.id] ?? targetSkip}
                    onChange={(value) => setTargets((current) => ({ ...current, [client.id]: value }))}
                    disabled={busy}
                  />
                </li>
              ))}
            </ul>
            <label className="flex items-start gap-3 text-300 text-text-primary">
              <Checkbox
                ariaLabel="Import tags as groups"
                className="shrink-0"
                checked={importTags}
                onChange={(event) => setImportTags(event.target.checked)}
              />
              <span>
                Import tags as groups
                <span className="block text-text-primary-70">
                  Each Foreman tag becomes a group that has the tag name.
                </span>
              </span>
            </label>
            <label className="flex items-start gap-3 text-300 text-text-primary">
              <Checkbox
                ariaLabel="Allocate miners to clients that have no default pool configuration"
                className="shrink-0"
                checked={allowPoolRemoval}
                onChange={(event) => setAllowPoolRemoval(event.target.checked)}
              />
              <span>
                Allocate miners to clients that have no default pool configuration
                <span className="block text-text-primary-70">
                  Fleet removes the pools from these miners. If you do not select this, the import creates the client
                  and holds its miners.
                </span>
              </span>
            </label>
          </>
        ) : null}

        {(step === "preview" || step === "result") && result ? (
          <>
            <ul className="flex flex-col gap-3">
              {result.clients.map((client) => (
                <ClientResult key={client.foremanClientId} result={client} applied={step === "result"} />
              ))}
            </ul>
            {result.clients.some((client) => client.minersHeld > 0) ? (
              <div className="text-300 text-text-primary" data-testid="foreman-import-held">
                Fleet removes the pools from a miner when the miner goes to a client that has no default pool
                configuration. A member of the team of each client must add a pool configuration. Then do the import
                again to allocate the held miners.
              </div>
            ) : null}
            {importTags ? (
              <div className="text-300 text-text-primary-70" data-testid="foreman-import-tags">
                {step === "result"
                  ? `The import created ${count(result.tagGroups, "group", "groups")} from tags.`
                  : `${count(result.tagGroups, "tag has", "tags have")} paired miners. The import creates a group for each tag that has no group.`}
              </div>
            ) : null}
          </>
        ) : null}

        {error ? (
          <div role="alert" className="text-300 text-intent-critical-fill">
            {error}
          </div>
        ) : null}
      </div>
    </Modal>
  );
};

export default ForemanCustomerImport;
