import type { ReactNode } from "react";
import clsx from "clsx";
import { InventoryCell } from "./InventoryCell";
import type { InventoryItem } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

export default function TankInventoryCard({
  item,
  onClick,
  actions,
}: {
  item: InventoryItem;
  /** Absent when the tank has no view to open; the card is then disabled. */
  onClick?: () => void;
  actions?: ReactNode;
}) {
  return (
    <div className="relative h-full rounded-2xl bg-surface-overlay" data-testid="tank-inventory-card">
      <button
        type="button"
        className={clsx(
          "flex h-full w-full flex-col rounded-2xl p-6 text-left focus-visible:outline-2 focus-visible:outline-core-accent-fill",
          onClick ? "cursor-pointer transition-opacity hover:opacity-80" : "opacity-50",
        )}
        onClick={onClick}
        disabled={!onClick}
      >
        <div className="w-full pr-8">
          <InventoryCell item={item} column="name" />
        </div>
        <div className="py-3 text-200 text-text-primary-70">
          {item.assetCount.toString()} {item.assetCount === 1n ? "module" : "modules"}
        </div>
        <div className="w-full">
          <InventoryCell item={item} column="health" />
        </div>
        <div className="mt-auto grid w-full grid-cols-2 gap-3 pt-4">
          <InventoryCell item={item} column="hashrate" showCoverage={false} />
          <InventoryCell item={item} column="power" showCoverage={false} />
        </div>
      </button>
      {actions ? <div className="absolute top-3 right-3">{actions}</div> : null}
    </div>
  );
}
