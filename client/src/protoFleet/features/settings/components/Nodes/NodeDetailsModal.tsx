import type { ReactNode } from "react";
import { compareHaRanges, discoveryBlockedReason, discoveryRangesLabel } from "./getNodeDisplayStatus";
import { nodeDiagnostics } from "./nodeDiagnostics";
import NodeRefreshStatus from "./NodeRefreshStatus";
import NodeRole from "./NodeRole";
import NodeStatusBadge from "./NodeStatusBadge";
import NodeVersion from "./NodeVersion";
import { PairedDeviceCount } from "./PairedDevices";
import { FleetNodeHARole } from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import type { FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import { Alert, Copy } from "@/shared/assets/icons";
import Button, { sizes, variants } from "@/shared/components/Button";
import Callout from "@/shared/components/Callout";
import Modal from "@/shared/components/Modal";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { copyToClipboardWithToast } from "@/shared/features/toaster/copyToClipboardWithToast";
import { getRelativeTimeFromEpoch } from "@/shared/utils/datetime";

interface NodeDetailsModalProps {
  node: FleetNodeItem;
  peerNode?: FleetNodeItem;
  lastRefresh?: Date;
  onRetry?: () => void;
  canFindMiners: boolean;
  onDismiss: () => void;
  onViewDevices: () => void;
  onFindMiners: () => void;
  onRevoke?: () => void;
}

const DetailField = ({ label, children }: { label: string; children: ReactNode }) => (
  <div className="flex items-start justify-between gap-4 py-3 first:pt-0 last:pb-0 phone:flex-col phone:gap-1">
    <dt className="shrink-0 text-text-primary-50">{label}</dt>
    <dd className="max-w-full min-w-0 text-right wrap-anywhere text-text-primary phone:text-left">{children}</dd>
  </div>
);

const CopyableIdentity = ({ label, value }: { label: string; value: string }) => (
  <span className="flex items-center justify-end gap-2 phone:justify-start">
    <code className="min-w-0 font-mono text-200 break-all">{value || INACTIVE_PLACEHOLDER}</code>
    {value ? (
      <Button
        variant={variants.ghost}
        prefixIcon={<Copy />}
        ariaLabel={`Copy ${label.toLowerCase()}`}
        onClick={() => {
          void copyToClipboardWithToast(value, {
            copied: `${label} copied to clipboard`,
            failed: `Failed to copy ${label.toLowerCase()}`,
          });
        }}
      />
    ) : null}
  </span>
);

const NodeDetailsModal = ({
  node,
  peerNode,
  lastRefresh,
  onRetry,
  canFindMiners,
  onDismiss,
  onViewDevices,
  onFindMiners,
  onRevoke,
}: NodeDetailsModalProps) => {
  const isHaMember = node.haRole !== FleetNodeHARole.FLEET_NODE_HA_ROLE_UNSPECIFIED;
  const isStandby = node.haRole === FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY;
  const blockedReason = onRetry ? "Refresh node data to check discovery." : discoveryBlockedReason(node);
  const haRanges = onRetry ? "unavailable" : compareHaRanges(node, peerNode);
  return (
    <Modal open manageFocus dialogLabel={node.name} onDismiss={onDismiss} title={node.name} testId="node-details-modal">
      <div className="flex flex-col gap-4 text-300">
        <NodeRefreshStatus lastRefresh={lastRefresh} onRetry={onRetry} />
        <dl className="divide-y divide-border-5">
          <DetailField label="Fleet server">{window.location.hostname}</DetailField>
          <DetailField label="Role">
            <NodeRole node={node} />
          </DetailField>
          <DetailField label="Connection">
            <NodeStatusBadge node={node} />
          </DetailField>
          <DetailField label="Last heartbeat">
            <span title={node.lastSeenAt?.toLocaleString()}>
              {node.lastSeenAt ? getRelativeTimeFromEpoch(node.lastSeenAt.getTime()) : "Never"}
            </span>
          </DetailField>
          <DetailField label="Discovery ranges">{discoveryRangesLabel(node)}</DetailField>
          <DetailField label="Discovery">{blockedReason ?? "Ready to scan"}</DetailField>
          <DetailField label="Paired devices">
            <PairedDeviceCount node={node} onClick={onViewDevices} />
          </DetailField>
          <DetailField label="IP addresses">
            {node.ipAddresses.length
              ? node.ipAddresses.map((ip) => (
                  <div key={ip} className="break-all">
                    {ip}
                  </div>
                ))
              : INACTIVE_PLACEHOLDER}
          </DetailField>
          <DetailField label="Version">
            <NodeVersion node={node} showUpgradeLabel />
          </DetailField>
          <DetailField label="Enrolled by">{node.enrolledBy || INACTIVE_PLACEHOLDER}</DetailField>
          <DetailField label="Registered">{node.createdAt?.toLocaleString() ?? INACTIVE_PLACEHOLDER}</DetailField>
        </dl>
        {isHaMember ? (
          <dl className="divide-y divide-border-5" data-testid="node-ha-details">
            <DetailField label={isStandby ? "Standby for" : "Standby node"}>
              {peerNode?.name || node.haPeerNodeName || node.haPeerNodeId || INACTIVE_PLACEHOLDER}
            </DetailField>
            <DetailField label="Peer connection">
              {peerNode ? (peerNode.controlStreamConnected ? "Connected" : "Disconnected") : "Unavailable"}
            </DetailField>
            <DetailField label="Standby readiness">{node.haStandbyReady ? "Key ready" : "Key not ready"}</DetailField>
            {node.haStatusReason ? <DetailField label="HA status">{node.haStatusReason}</DetailField> : null}
            <DetailField label="HA discovery ranges">
              {haRanges === "mismatch" ? (
                <Callout
                  intent="warning"
                  prefixIcon={<Alert />}
                  title="HA ranges differ"
                  subtitle="Configure the same ranges on both nodes."
                />
              ) : haRanges === "match" ? (
                "Ranges match"
              ) : (
                "Comparison unavailable"
              )}
            </DetailField>
          </dl>
        ) : null}
        <details className="rounded-xl border border-border-5 bg-surface-base p-4">
          <summary className="cursor-pointer text-emphasis-300 text-text-primary">Technical details</summary>
          <dl className="mt-3 divide-y divide-border-5">
            <DetailField label="Identity fingerprint">
              <CopyableIdentity label="Identity fingerprint" value={node.identityFingerprint} />
            </DetailField>
            <DetailField label="Node ID">
              <CopyableIdentity label="Node ID" value={node.fleetNodeId} />
            </DetailField>
          </dl>
        </details>
        <Button
          variant={variants.textOnly}
          size={sizes.textOnly}
          prefixIcon={<Copy />}
          text="Copy diagnostics"
          className="self-start"
          onClick={() => {
            void copyToClipboardWithToast(nodeDiagnostics(node, peerNode), {
              copied: "Node diagnostics copied to clipboard",
              failed: "Failed to copy node diagnostics",
            });
          }}
        />
        {canFindMiners || onRevoke ? (
          <div className="flex items-center justify-end gap-3 pt-2 phone:flex-col phone:items-stretch">
            {onRevoke ? (
              <Button
                variant={variants.secondaryDanger}
                size={sizes.compact}
                text="Revoke"
                onClick={onRevoke}
                className="mr-auto phone:mr-0 phone:w-full"
              />
            ) : null}
            {canFindMiners ? (
              <Button
                variant={variants.primary}
                size={sizes.compact}
                text="Find miners"
                disabled={!!blockedReason}
                onClick={onFindMiners}
                className="phone:w-full"
              />
            ) : null}
          </div>
        ) : null}
      </div>
    </Modal>
  );
};

export default NodeDetailsModal;
