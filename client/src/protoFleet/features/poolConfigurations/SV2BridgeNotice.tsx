import { Info } from "@/shared/assets/icons";
import Callout from "@/shared/components/Callout";
import { countLabel } from "@/shared/utils/countLabel";

export const SV2BridgeNotice = ({ count }: { count: bigint | number }) => {
  const n = BigInt(count);
  if (n <= 0n) return null;
  return (
    <Callout
      intent="information"
      prefixIcon={<Info />}
      testId="sv2-bridge-callout"
      title="Stratum V2 translation bridge"
      subtitle={`Fleet will run a local Stratum V1-to-V2 translation bridge in the background for ${countLabel(n, "miner")} without native Stratum V2 firmware.`}
    />
  );
};
