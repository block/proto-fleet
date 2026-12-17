import Card from "@/protoOS/features/diagnostic/components/Card";
import {
  FanIndicatorV2 as FanIndicator,
  HashboardIndicatorV2 as HashboardIndicator,
  PsuIndicatorV2 as PsuIndicator,
} from "@/shared/assets/icons";
import HardwareCardHeader from "@/shared/components/HardwareCardHeader";

interface EmptySlotCardProps {
  type: "fan" | "hashboard" | "psu";
  position: number;
  title: string;
  unavailable?: boolean;
}

function EmptySlotCard({ type, position, title, unavailable }: EmptySlotCardProps) {
  const getComponentIcon = () => {
    switch (type) {
      case "fan":
        return <FanIndicator position={position} />;
      case "hashboard":
        return <HashboardIndicator width="w-4" position={position} />;
      case "psu":
        return <PsuIndicator position={position} />;
    }
  };

  return (
    <Card>
      <HardwareCardHeader title={title} componentIcon={getComponentIcon()} />
      <div className="flex items-center justify-center py-8">
        <p className="text-300 text-text-primary-70">
          {unavailable ? "Board data is unavailable" : `No ${type} detected in this slot`}
        </p>
      </div>
    </Card>
  );
}

export default EmptySlotCard;
