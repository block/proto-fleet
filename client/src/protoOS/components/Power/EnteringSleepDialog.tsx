import { useDeviceType } from "@/protoOS/store";
import Dialog from "@/shared/components/Dialog";

interface EnteringSleepDialogProps {
  open?: boolean;
}

const EnteringSleepDialog = ({ open }: EnteringSleepDialogProps) => {
  const isContainer = useDeviceType() === "container";

  return (
    <Dialog
      open={open}
      title={isContainer ? "Stopping mining" : "Entering sleep mode"}
      preventScroll
      subtitle={
        isContainer
          ? "The container is stopping mining. This may take a few seconds."
          : "Your miner is entering sleep mode. This may take a few seconds."
      }
      subtitleSize="text-300"
      loading
      testId="entering-sleep-dialog"
    />
  );
};

export default EnteringSleepDialog;
