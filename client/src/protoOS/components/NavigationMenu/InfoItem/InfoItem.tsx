import CopyableValue from "./CopyableValue";
import Row from "@/shared/components/Row";
import SkeletonBar from "@/shared/components/SkeletonBar";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

export interface InfoItemProps {
  divider?: boolean;
  label: string;
  loading?: boolean;
  testId?: string;
  value?: string;
}

const InfoItem = ({ divider, label, loading, testId, value }: InfoItemProps) => {
  return (
    <Row divider={divider} compact className="group/copyable flex items-center" testId={testId}>
      <div className="min-w-0 grow">
        <div className="relative text-200 text-text-primary-70">{label}</div>
        <div className="font-mono text-mono-text-50 leading-[14px] text-text-primary-30">
          {loading ? (
            <SkeletonBar className="h-[14px]! w-2/3" />
          ) : value ? (
            <CopyableValue label={label} value={value} />
          ) : (
            INACTIVE_PLACEHOLDER
          )}
        </div>
      </div>
    </Row>
  );
};

export default InfoItem;
