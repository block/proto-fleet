import LogsComponent from "@/shared/components/Logs/Logs";
import { mockLogs } from "@/shared/components/Logs/mocks/logs";

export const Logs = () => {
  return (
    <div className="-mt-4 ml-4 w-[calc(100%-240px)]">
      <LogsComponent logsData={mockLogs} fetchMaxLogs={() => Promise.resolve(mockLogs)} />
    </div>
  );
};

export default {
  title: "Proto OS/Logs",
};
