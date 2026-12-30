import { type PowerDialogProps, PowerProgress } from "./PowerDialog";
import { useDeviceType } from "@/protoOS/store";

const EnteringSleepDialog = ({ open }: PowerDialogProps) => {
  const isContainer = useDeviceType() === "container";

  return (
    <PowerProgress
      open={open}
      title={isContainer ? "Stopping mining" : "Entering sleep mode"}
      subtitle={
        isContainer
          ? "The container is stopping mining. This may take a few seconds."
          : "Your miner is entering sleep mode. This may take a few seconds."
      }
      testId="entering-sleep-dialog"
    />
  );
};

export default EnteringSleepDialog;
