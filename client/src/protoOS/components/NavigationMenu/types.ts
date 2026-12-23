import { type navigationItems, navigationMenuTypes } from "./constants";
import type { InfoValueProps } from "./InfoItem";
import type { LocationInfoProps } from "./InfoItem/LocationInfo";

export type NavigationMenuType = keyof typeof navigationMenuTypes;

export type NavigationItemValue = (typeof navigationItems)[keyof typeof navigationItems];

export interface NavigationData {
  type: NavigationMenuType;
  ipAddressInfo?: InfoValueProps;
  locationInfo?: LocationInfoProps;
  macInfo?: InfoValueProps;
  minerNameInfo?: InfoValueProps;
  versionInfo?: InfoValueProps;
}
