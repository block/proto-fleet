import { describe, expect, it } from "vitest";
import { foremanImportSummary } from "./foremanImportSummary";

describe("foremanImportSummary", () => {
  it("returns no message when the import created nothing", () => {
    expect(foremanImportSummary({ groupsCreated: 0, racksCreated: 0, tagGroupsCreated: 0 })).toBe("");
  });

  it("names one type of item", () => {
    expect(foremanImportSummary({ groupsCreated: 0, racksCreated: 1, tagGroupsCreated: 0 })).toBe(
      "The Foreman import created 1 rack.",
    );
  });

  it("keeps the tag groups apart from the site map groups", () => {
    expect(foremanImportSummary({ groupsCreated: 2, racksCreated: 12, tagGroupsCreated: 3 })).toBe(
      "The Foreman import created 2 groups, 12 racks, and 3 tag groups.",
    );
  });

  it('joins two types of item with "and"', () => {
    expect(foremanImportSummary({ groupsCreated: 1, racksCreated: 0, tagGroupsCreated: 2 })).toBe(
      "The Foreman import created 1 group and 2 tag groups.",
    );
  });

  it("names only the tag groups", () => {
    expect(foremanImportSummary({ groupsCreated: 0, racksCreated: 0, tagGroupsCreated: 1 })).toBe(
      "The Foreman import created 1 tag group.",
    );
  });
});
