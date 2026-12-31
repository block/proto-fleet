import type { ReactNode } from "react";
import List from "@/shared/components/List";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";

export interface LibraryConfiguration {
  configurationId: string;
  name: string;
  pools: ReadonlyArray<{ url: string; username: string }>;
  isDefault?: boolean;
  assignedCount: bigint | number;
}

type Column = "name" | "destination" | "username" | "assigned" | "actions";

const primaryUsername = (configuration: LibraryConfiguration) => (
  <span className="break-all whitespace-pre-wrap" data-dd-privacy="mask">
    {configuration.pools[0]?.username || INACTIVE_PLACEHOLDER}
  </span>
);

export function ConfigurationLibraryTable<T extends LibraryConfiguration>({
  configurations,
  onView,
  renderActions,
  emptyState,
}: {
  configurations: T[];
  onView: (configuration: T) => void;
  renderActions?: (configuration: T) => ReactNode;
  emptyState: ReactNode;
}) {
  const { isPhone, isTablet, isDesktop } = useWindowDimensions();
  const stackAssigned = isPhone || isTablet;
  const columns: Column[] = ["name", "destination"];
  if (isDesktop) columns.push("username");
  if (!stackAssigned) columns.push("assigned");
  if (renderActions) columns.push("actions");
  return (
    <List<T, string, Column>
      items={configurations}
      itemKey="configurationId"
      itemSelectable={false}
      onRowClick={onView}
      stickyFirstColumn={false}
      applyColumnWidthsToCells
      tableClassName="mb-0 w-full"
      activeCols={columns}
      colTitles={{
        name: "Name",
        destination: "Primary pool",
        username: "Username",
        assigned: "Assigned equipment",
        actions: "",
      }}
      colConfig={{
        name: {
          width: "w-auto phone:w-1/3",
          allowWrap: true,
          component: (configuration) => (
            <div className="flex flex-col items-start">
              <div className="sr-only">View configuration details for</div>
              <span className="max-w-full break-words text-text-primary group-focus-visible:underline">
                {configuration.name}
              </span>
              {stackAssigned ? (
                <span className="text-200 text-text-primary-50">{configuration.assignedCount.toString()} assigned</span>
              ) : null}
              {configuration.isDefault ? <span className="text-200 text-text-primary-50">Default</span> : null}
              {configuration.pools.length > 1 ? (
                <span className="text-200 text-text-primary-50">
                  {configuration.pools.length - 1} backup{configuration.pools.length > 2 ? "s" : ""}
                </span>
              ) : null}
            </div>
          ),
        },
        destination: {
          width: "w-auto",
          allowWrap: true,
          component: (configuration) => (
            <>
              <span className="break-all">{configuration.pools[0]?.url || INACTIVE_PLACEHOLDER}</span>
              {!isDesktop && configuration.pools[0]?.username ? (
                <div className="text-200 text-text-primary-50">Username: {primaryUsername(configuration)}</div>
              ) : null}
            </>
          ),
        },
        username: {
          width: "w-auto",
          allowWrap: true,
          component: primaryUsername,
        },
        assigned: {
          width: "w-44",
          component: (configuration) => <span>{configuration.assignedCount.toString()}</span>,
        },
        actions: { width: "w-16", component: (configuration) => renderActions?.(configuration) },
      }}
      noDataElement={emptyState}
    />
  );
}
