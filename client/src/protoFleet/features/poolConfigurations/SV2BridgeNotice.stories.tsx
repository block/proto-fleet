import { SV2BridgeNotice } from "./SV2BridgeNotice";

export default {
  title: "Proto Fleet/Pool Configurations/SV2BridgeNotice",
  component: SV2BridgeNotice,
};

export const SingleMiner = () => <SV2BridgeNotice count={1} />;

export const MultipleMiners = () => <SV2BridgeNotice count={4} />;
