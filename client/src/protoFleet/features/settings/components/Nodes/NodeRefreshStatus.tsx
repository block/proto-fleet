import { Alert } from "@/shared/assets/icons";
import Callout from "@/shared/components/Callout";

interface NodeRefreshStatusProps {
  lastRefresh?: Date;
  onRetry?: () => void;
}

const NodeRefreshStatus = ({ lastRefresh, onRetry }: NodeRefreshStatusProps) => {
  const timestamp = lastRefresh ? (
    <p className="text-200 text-text-primary-70">
      Last successful refresh: <time dateTime={lastRefresh.toISOString()}>{lastRefresh.toLocaleString()}</time>
    </p>
  ) : null;
  if (!onRetry) return timestamp;

  return (
    <div role="alert">
      <Callout
        intent={lastRefresh ? "warning" : "danger"}
        prefixIcon={<Alert />}
        title={lastRefresh ? "Could not refresh nodes. The data may be out of date." : "Could not load nodes."}
        subtitle={timestamp}
        buttonText="Retry"
        buttonOnClick={onRetry}
      />
    </div>
  );
};

export default NodeRefreshStatus;
