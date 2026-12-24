import { type PowerDialogProps, PowerProgress } from "./PowerDialog";

const RebootingDialog = ({ open }: PowerDialogProps) => (
  <PowerProgress
    open={open}
    title="Rebooting miner"
    subtitle="Your miner is rebooting. This may take a few minutes."
    testId="rebooting-dialog"
  />
);

export default RebootingDialog;
