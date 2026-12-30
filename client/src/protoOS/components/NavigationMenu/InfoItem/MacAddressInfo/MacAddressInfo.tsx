import { useMemo } from "react";

import InfoItem, { type InfoValueProps } from "../InfoItem";
import { getMacAddressDisplay } from "@/shared/utils/stringUtils";

const MacAddressInfo = ({ loading, value }: InfoValueProps) => {
  const displayValue = useMemo(() => getMacAddressDisplay(value), [value]);

  return (
    <InfoItem
      label="MAC Address"
      loading={loading}
      value={displayValue}
      divider={false}
      testId="mac-address-info-item"
    />
  );
};

export default MacAddressInfo;
