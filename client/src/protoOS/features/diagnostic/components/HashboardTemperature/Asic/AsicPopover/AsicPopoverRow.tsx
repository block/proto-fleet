import Row from "@/shared/components/Row";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

interface AsicPopoverRowProps {
  label: string;
  value?: string | number;
}

const AsicPopoverRow = ({ label, value }: AsicPopoverRowProps) => {
  return (
    <Row className="flex items-center" divider={false} compact>
      <div className="grow text-emphasis-300 text-text-primary">{label}</div>
      <div className="text-300 text-text-primary">{value ?? INACTIVE_PLACEHOLDER}</div>
    </Row>
  );
};

export default AsicPopoverRow;
