import clsx from "clsx";
import CopyableValue from "./CopyableValue";
import Row from "@/shared/components/Row";
import SkeletonBar from "@/shared/components/SkeletonBar";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

export interface InfoItemProps {
  divider?: boolean;
  label: string;
  loading?: boolean;
  testId?: string;
  value?: string | string[];
}

const InfoItem = ({ divider, label, loading, testId, value }: InfoItemProps) => {
  const stacked = Array.isArray(value);

  return (
    <Row divider={divider} compact className="group/copyable flex items-center" testId={testId}>
      <div className="min-w-0 grow">
        <div className="relative text-200 text-text-primary-70">{label}</div>
        <div
          className={clsx(
            "font-mono text-mono-text-50 text-text-primary-30",
            stacked ? "leading-[16px]" : "leading-[14px]",
          )}
        >
          {loading ? (
            <SkeletonBar className="h-[14px]! w-2/3" />
          ) : !value?.length ? (
            INACTIVE_PLACEHOLDER
          ) : stacked ? (
            value.map((line, index) => <CopyableValue key={`${index}-${line}`} label={label} value={line} />)
          ) : (
            <CopyableValue label={label} value={value} />
          )}
        </div>
      </div>
    </Row>
  );
};

export interface InfoValueProps {
  loading?: boolean;
  value?: string;
}

// The name, IP address and firmware stay visible while a refresh is in progress.
export const RefreshableInfoItem = ({
  loading,
  value,
  ...props
}: InfoValueProps & { label: string; testId: string }) => (
  <InfoItem {...props} divider={false} loading={loading ? !value : false} value={value} />
);

export default InfoItem;
