import { type PowerDialogProps, PowerProgress } from "./PowerDialog";
import { useDeviceType } from "@/protoOS/store";

const WakingDialog = ({ open }: PowerDialogProps) => {
  const isContainer = useDeviceType() === "container";

  return (
    <PowerProgress
      open={open}
      title={isContainer ? "Starting mining" : "Waking up miner"}
      subtitle="This may take a few seconds."
      testId="waking-dialog"
    />
  );
};

export default WakingDialog;
