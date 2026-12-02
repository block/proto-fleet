import type { MinerStateSnapshot } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

type MinerModelProps = {
  miner: MinerStateSnapshot;
};

const MinerModel = ({ miner }: MinerModelProps) => {
  return <span>{miner.model || INACTIVE_PLACEHOLDER}</span>;
};

export default MinerModel;
