import InfoItem from "../InfoItem";

export interface LocationInfoProps {
  loading?: boolean;
  // Placement levels (site, building, rack), already filtered to non-empty
  // values by the caller. Rendered stacked under a single "Location" label.
  values?: string[];
}

const LocationInfo = ({ loading, values = [] }: LocationInfoProps) => (
  <InfoItem label="Location" loading={loading} value={values} divider={false} testId="location-info-item" />
);

export default LocationInfo;
