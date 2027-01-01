import { type CompleteImportResponse } from "@/protoFleet/api/generated/foremanimport/v1/foremanimport_pb";
import { countLabel } from "@/shared/utils/countLabel";

type ForemanImportCounts = Pick<CompleteImportResponse, "groupsCreated" | "racksCreated" | "tagGroupsCreated">;

/** Joins the items as an English list: "a", "a and b", "a, b, and c". */
const joinList = (items: string[]): string => {
  if (items.length <= 2) {
    return items.join(" and ");
  }
  return `${items.slice(0, -1).join(", ")}, and ${items[items.length - 1]}`;
};

/**
 * The message that tells the user what the Foreman import created.
 * Returns an empty string when the import created nothing.
 */
export const foremanImportSummary = ({
  groupsCreated,
  racksCreated,
  tagGroupsCreated,
}: ForemanImportCounts): string => {
  const parts = [
    groupsCreated > 0 ? countLabel(groupsCreated, "group") : "",
    racksCreated > 0 ? countLabel(racksCreated, "rack") : "",
    tagGroupsCreated > 0 ? countLabel(tagGroupsCreated, "tag group") : "",
  ].filter(Boolean);

  return parts.length > 0 ? `The Foreman import created ${joinList(parts)}.` : "";
};
