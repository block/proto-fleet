import { Link, useLocation } from "react-router-dom";
import { clsx } from "clsx";

import {
  getActiveSecondaryNavPath,
  isNavItemAllowedByPermissions,
  type SecondaryNavItem,
} from "@/protoFleet/config/navItems";
import { useHostedAccounts } from "@/protoFleet/features/hostedAccounts/HostedAccountsContext";
import { useNavFeatureEnabled } from "@/protoFleet/hooks/useNavFeatureEnabled";
import { usePermissions, useRole } from "@/protoFleet/store";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";
import { stripLeadingSlash } from "@/shared/utils/stringUtils";

type SecondaryNavigationProps = {
  items: SecondaryNavItem[];
  parentPath?: string;
};

const SecondaryNavigation = ({ items, parentPath }: SecondaryNavigationProps) => {
  const { pathname } = useLocation();
  const { isPhone } = useWindowDimensions();
  const permissions = usePermissions();
  const role = useRole();
  const featureEnabled = useNavFeatureEnabled();
  const directory = useHostedAccounts();

  // Phones expose Settings sections in the drawer; larger screens use this navigation.
  if (isPhone) return null;

  // Filter items by current-path parent, required permission, and feature gate.
  const visibleItems = items.filter((item) => {
    const _pathname = stripLeadingSlash(parentPath ?? pathname);
    const _parent = stripLeadingSlash(item.parent);
    const pathMatch = _pathname === _parent || _pathname.startsWith(`${_parent}/`);
    const permissionMatch = isNavItemAllowedByPermissions(item, permissions, role);
    const featureMatch = !item.requiredFeature || featureEnabled[item.requiredFeature];
    const accountMatch = !item.requiresHostedAccounts || (directory?.hostAccess && directory.accounts.length > 0);
    const reportingMatch = !item.requiresReportingAccess || directory?.reportingAccess;
    return pathMatch && permissionMatch && featureMatch && accountMatch && reportingMatch;
  });

  const activePath = getActiveSecondaryNavPath(visibleItems, pathname);

  // if current route has no secondary nav items
  // dont render anything
  if (visibleItems.length === 0) return null;

  const visibleGroups = visibleItems.reduce<Array<{ section?: string; items: SecondaryNavItem[] }>>((groups, item) => {
    const lastGroup = groups[groups.length - 1];
    if (lastGroup && lastGroup.section === item.section) {
      lastGroup.items.push(item);
      return groups;
    }

    groups.push({ section: item.section, items: [item] });
    return groups;
  }, []);

  return (
    <nav aria-label="Settings">
      <ul
        data-testid="secondary-nav"
        className="flex min-h-[calc(100vh-(--spacing(1))*15)] w-[176px] shrink-0 flex-col gap-8 px-3 pt-6 text-text-primary-70"
      >
        {visibleGroups.map((group, groupIndex) => {
          return (
            <li key={group.section ?? `group-${groupIndex}`}>
              {group.section ? (
                <div className="px-2 pb-2 text-300 font-medium text-text-primary-50">{group.section}</div>
              ) : null}
              <ul className="flex flex-col">
                {group.items.map((item) => (
                  <li key={item.path}>
                    <Link
                      to={"/" + stripLeadingSlash(item.path)}
                      aria-current={activePath === item.path ? "page" : undefined}
                      className={clsx("block rounded-lg px-2 py-1 text-emphasis-300 text-text-primary-70", {
                        "bg-core-primary-5": activePath === item.path,
                      })}
                    >
                      {item.label}
                    </Link>
                  </li>
                ))}
              </ul>
            </li>
          );
        })}
      </ul>
    </nav>
  );
};

export default SecondaryNavigation;
