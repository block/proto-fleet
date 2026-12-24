import { PowerWarning, type PowerWarningProps } from "./PowerDialog";

const WarnRebootDialog = (props: PowerWarningProps) => (
  <PowerWarning
    {...props}
    title="Reboot miner?"
    subtitle="Rebooting your miner will take a few minutes. Do not repair or unplug the miner while it's rebooting."
    confirmText="Reboot miner"
    testId="warn-reboot-dialog"
    confirmTestId="reboot-button"
  />
);

export default WarnRebootDialog;
