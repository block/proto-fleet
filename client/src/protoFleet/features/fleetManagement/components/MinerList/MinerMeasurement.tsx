import { Measurement } from "@/protoFleet/api/generated/common/v1/measurement_pb";
import { getLatestMeasurementWithData } from "@/protoFleet/utils/measurementUtils";
import SkeletonBar from "@/shared/components/SkeletonBar";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { getDisplayValue } from "@/shared/utils/stringUtils";

type MinerMeasurementProps = {
  measurement: Measurement[] | undefined | null;
  unit: string;
  className?: string;
};

export const MinerMetricValue = ({ value, unit }: { value?: number | string; unit: string }) =>
  value === undefined ? (
    <>{INACTIVE_PLACEHOLDER}</>
  ) : (
    <>
      {getDisplayValue(value)} {unit}
    </>
  );

const MinerMeasurement = ({ measurement, unit, className }: MinerMeasurementProps) => {
  // undefined = telemetry not loaded yet (show skeleton)
  if (measurement === undefined) {
    return <SkeletonBar className={className || "w-full pr-10"} />;
  }

  // null = miner is inactive/offline (show placeholder)
  if (measurement === null) {
    return <>{INACTIVE_PLACEHOLDER}</>;
  }

  // Empty array = empty cell for pool/auth required miners
  if (measurement.length === 0) {
    return null;
  }

  const latestValue = getLatestMeasurementWithData(measurement)?.value;

  return <MinerMetricValue value={latestValue} unit={unit} />;
};

export default MinerMeasurement;
