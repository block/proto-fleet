import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { ProtoOSStatusModal as StatusModal } from "@/protoOS/components/StatusModal";
import { hashboardIdentityMetadata } from "@/protoOS/components/StatusModal/utils";
import TemperatureValue from "@/protoOS/components/TemperatureValue";
import { useHashboardLayout } from "@/protoOS/features/diagnostic/hashboardLayout";
import {
  useAsicDataTransform,
  useHashboardSlot,
  useMinerHashboard,
  useMinerHashboardAsics,
  useMinerStore,
  useModuleModel,
} from "@/protoOS/store";
import { useErrorsByRef } from "@/protoOS/store/hooks/useMinerStatus";
import { efficiencyValue } from "@/protoOS/store/utils/efficiency";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import { Alert } from "@/shared/assets/icons";
import { iconSizes } from "@/shared/assets/icons/constants";
import AsicTablePreview from "@/shared/components/AsicTablePreview";
import Button from "@/shared/components/Button";
import Checkbox from "@/shared/components/Checkbox";
import EfficiencyValue from "@/shared/components/EfficiencyValue";
import HashboardCard from "@/shared/components/HashboardCard";
import HashRateValue from "@/shared/components/HashRateValue";
import PowerValue from "@/shared/components/PowerValue";
import RowActionsMenu, { type RowAction } from "@/shared/components/RowActionsMenu";
import ComponentMetadata from "@/shared/components/StatusModal/ComponentMetadata";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

interface HashboardStatusCardProps {
  /** Board identity value: MAC address or serial number. */
  identifier: string;
  actions?: RowAction[];
  selection?: { checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void };
  viewTo?: string;
  onView?: () => void;
  /** Keeps the View action from navigating away, for a host with work in flight. */
  viewDisabled?: boolean;
}

function HashboardStatusCard({
  identifier,
  viewTo,
  onView,
  viewDisabled,
  actions,
  selection,
}: HashboardStatusCardProps) {
  // Fetch data directly from store
  const hashboardData = useMinerHashboard(identifier);
  const slot = useHashboardSlot(identifier);
  const asics = useMinerHashboardAsics(identifier);
  const navigate = useNavigate();
  const [showComponentStatusModal, setShowComponentStatusModal] = useState(false);
  const layout = useHashboardLayout();
  const moduleModel = useModuleModel();

  // Transform protoOS asic data to shared component format
  const asicData = useAsicDataTransform(asics);

  const handleViewClick = () => {
    if (onView) onView();
    else navigate(viewTo ?? encodeURIComponent(identifier));
  };

  // Compute display values from store data
  const avgAsicTemp = hashboardData?.averageAsicTemperature?.latest?.value ?? undefined;
  const maxAsicTemp = hashboardData?.maximumAsicTemperature?.latest?.value ?? undefined;
  const power = hashboardData?.power?.latest?.value ?? undefined;
  const hashrate = hashboardData?.hashrate?.latest?.value ?? undefined;
  const position = slot || 0;
  const name = layout.card.title(slot);

  const board = useMinerStore((state) => state.hardware.hashboards.get(getHashboardId(identifier)));
  const component = board?.ref;
  const errors = useErrorsByRef(component);
  const hasErrors =
    errors.length > 0 ||
    hashboardData?.health === "fault" ||
    hashboardData?.health === "degraded" ||
    (hashboardData?.reportedIssueCount ?? 0) > 0;

  const temperatures = [
    {
      label: "ASIC avg",
      value: avgAsicTemp === undefined ? INACTIVE_PLACEHOLDER : <TemperatureValue value={avgAsicTemp} />,
    },
    {
      label: "ASIC high",
      value: maxAsicTemp === undefined ? INACTIVE_PLACEHOLDER : <TemperatureValue value={maxAsicTemp} />,
    },
  ];
  const rateStat = {
    label: layout.card.showEfficiency ? "Total hashrate" : "Hashrate",
    value: hashrate === undefined ? INACTIVE_PLACEHOLDER : <HashRateValue value={hashrate} />,
  };
  const powerStat = {
    label: layout.card.showEfficiency ? "Total power" : "Power",
    value:
      power === undefined ? (
        INACTIVE_PLACEHOLDER
      ) : layout.card.showEfficiency ? (
        `${(power / 1000).toFixed(1)} kW`
      ) : (
        <PowerValue value={power} />
      ),
  };
  const efficiency = efficiencyValue(power, hashrate, hashboardData?.efficiency?.latest?.value);
  const stats = layout.card.showEfficiency
    ? [
        {
          label: "Efficiency",
          value: efficiency === null ? INACTIVE_PLACEHOLDER : <EfficiencyValue value={efficiency} />,
        },
        rateStat,
        powerStat,
        ...temperatures,
      ]
    : [...temperatures, powerStat, rateStat];

  const viewButton = (
    <Button variant="secondary" size="compact" disabled={viewDisabled} onClick={handleViewClick}>
      View
    </Button>
  );
  return (
    <>
      <HashboardCard
        title={name}
        selectionControl={
          selection ? (
            <Checkbox
              checked={selection.checked}
              disabled={selection.disabled}
              ariaLabel={`Select ${name}`}
              onChange={(event) => selection.onChange(event.target.checked)}
            />
          ) : undefined
        }
        statusIcon={
          hasErrors ? (
            <span role="img" aria-label={`${name} needs attention`}>
              <Alert className="text-intent-critical-fill" width={iconSizes.small} />
            </span>
          ) : null
        }
        position={layout.card.showSlotIndicator ? position : undefined}
        totalSlots={layout.card.totalSlots}
        threeColumns={layout.card.showEfficiency}
        metrics={stats}
        onInfoClick={component ? () => setShowComponentStatusModal(true) : undefined}
        actions={
          actions?.length ? (
            <div className="flex items-center gap-3">
              {viewButton}
              <RowActionsMenu actions={actions} ariaLabel={`Actions for ${name}`} />
            </div>
          ) : (
            viewButton
          )
        }
      >
        {board && (board.identity.kind === "mac" || moduleModel === "ct1") ? (
          <ComponentMetadata metadata={hashboardIdentityMetadata(board)} />
        ) : null}
        <AsicTablePreview asics={asicData} minSize={layout.grid.minSize} rowHeight={layout.card.previewRowHeight} />
      </HashboardCard>
      {showComponentStatusModal && component ? (
        <StatusModal
          open={showComponentStatusModal}
          onClose={() => setShowComponentStatusModal(false)}
          componentAddress={component}
          showBackButton={false}
        />
      ) : null}
    </>
  );
}

export default HashboardStatusCard;
