import { useState } from "react";
import { Link } from "react-router-dom";
import type { FleetNodeDeviceSummary } from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import { type FleetNodeItem, useFleetNodes } from "@/protoFleet/api/useFleetNodes";
import ListPagination from "@/protoFleet/components/ListPagination";
import { MINER_SEARCH_URL_PARAM } from "@/protoFleet/features/fleetManagement/utils/filterUrlParams";
import { useInventoryPermissions } from "@/protoFleet/hooks/useInventoryPermissions";
import { timestampToDate } from "@/protoFleet/utils/timestamp";
import { Alert } from "@/shared/assets/icons";
import Button, { variants } from "@/shared/components/Button";
import Callout from "@/shared/components/Callout";
import Modal from "@/shared/components/Modal";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { usePoll } from "@/shared/hooks/usePoll";

const PAGE_SIZE = 100;

export const PairedDeviceCount = ({ node, onClick }: { node: FleetNodeItem; onClick: () => void }) => (
  <Button
    variant={variants.textOnly}
    ariaLabel={`View paired devices for ${node.name} (${node.pairedDeviceCount})`}
    text={String(node.pairedDeviceCount)}
    onClick={onClick}
    className="underline"
  />
);

const PairedDevices = ({ nodeId }: { nodeId: string }) => {
  const { listFleetNodeDevices } = useFleetNodes();
  const { canReadAny } = useInventoryPermissions({ kind: "all" });
  const [devices, setDevices] = useState<FleetNodeDeviceSummary[] | "error">();
  const [page, setPage] = useState(0);
  const { refetch } = usePoll({
    fetchData: async (signal) => {
      try {
        const pairs = await listFleetNodeDevices(nodeId, signal);
        if (!signal.aborted) setDevices(pairs);
      } catch {
        if (!signal.aborted) setDevices("error");
      }
    },
  });

  if (devices === "error") {
    return (
      <div role="alert">
        <Callout
          intent="danger"
          prefixIcon={<Alert />}
          title="Could not load paired devices."
          buttonText="Retry"
          buttonOnClick={() => {
            setDevices(undefined);
            refetch();
          }}
        />
      </div>
    );
  }
  if (!devices) return <p role="status">Loading paired devices…</p>;
  if (devices.length === 0) return <p>No devices are paired with this node.</p>;

  const start = page * PAGE_SIZE;
  const end = Math.min(start + PAGE_SIZE, devices.length);
  return (
    <>
      <table className="w-full table-fixed text-left text-300 phone:block">
        <thead className="text-text-primary-50 phone:sr-only">
          <tr>
            <th className="w-2/5 pb-2 font-normal">Device identifier</th>
            <th className="pb-2 font-normal">Model or type</th>
            <th className="pb-2 font-normal">Assigned at</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-border-5 phone:block">
          {devices.slice(start, end).map((device) => {
            const identifier = device.deviceIdentifier;
            const assignedAt = device.assignedAt && timestampToDate(device.assignedAt);
            return (
              <tr key={device.deviceId} className="wrap-anywhere phone:flex phone:flex-col phone:gap-1 phone:py-3">
                <td className="tablet:py-3 tablet:pr-4">
                  {/* Pair summaries lack site and proxy eligibility. Let inventory resolve the identifier in scope. */}
                  {identifier && canReadAny ? (
                    <Link
                      to={`/fleet/miners?${new URLSearchParams({ [MINER_SEARCH_URL_PARAM]: identifier })}`}
                      className="underline"
                    >
                      {identifier}
                    </Link>
                  ) : (
                    identifier || INACTIVE_PLACEHOLDER
                  )}
                </td>
                <td className="tablet:pr-4">{device.model.trim() || device.deviceType || INACTIVE_PLACEHOLDER}</td>
                <td className="text-text-primary-70">
                  <span className="hidden phone:inline" aria-hidden>
                    Assigned at:{" "}
                  </span>
                  {assignedAt ? (
                    <time dateTime={assignedAt.toISOString()}>{assignedAt.toLocaleString()}</time>
                  ) : (
                    INACTIVE_PLACEHOLDER
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {devices.length > PAGE_SIZE ? (
        <ListPagination
          firstItemIndex={start + 1}
          lastItemIndex={end}
          total={devices.length}
          itemName="devices"
          hasPreviousPage={page > 0}
          hasNextPage={end < devices.length}
          onPrevious={() => setPage(page - 1)}
          onNext={() => setPage(page + 1)}
        />
      ) : null}
    </>
  );
};

export const PairedDevicesModal = ({ node, onDismiss }: { node: FleetNodeItem; onDismiss: () => void }) => (
  <Modal
    open
    manageFocus
    dialogLabel={`Paired devices for ${node.name}`}
    title="Paired devices"
    description={node.name}
    onDismiss={onDismiss}
  >
    <PairedDevices key={`${node.fleetNodeId}:${node.pairedDeviceCount}`} nodeId={node.fleetNodeId} />
  </Modal>
);
