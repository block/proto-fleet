import InfoItem from "../InfoItem";

export interface MinerNameInfoProps {
  loading?: boolean;
  value?: string;
}

const MinerNameInfo = ({ label, loading, value }: MinerNameInfoProps & { label: string }) => {
  return (
    <InfoItem
      label={label}
      loading={loading ? !value : false}
      value={value}
      divider={false}
      testId="miner-name-info-item"
    />
  );
};

export default MinerNameInfo;
