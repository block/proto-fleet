import { expect, it } from "vitest";
import { filterActionsKeepingDividers } from "./filterActionsKeepingDividers";

it("preserves boundaries across removed sections without changing frozen inputs", () => {
  const actions: readonly { label: string; hidden: boolean; showGroupDivider?: boolean }[] = Object.freeze([
    Object.freeze({ label: "Hidden first group", hidden: true, showGroupDivider: true }),
    Object.freeze({ label: "Keep", hidden: false }),
    Object.freeze({ label: "Hidden section end", hidden: true, showGroupDivider: true }),
    Object.freeze({ label: "Hidden whole section", hidden: true, showGroupDivider: true }),
    Object.freeze({ label: "Next", hidden: false }),
  ]);
  const result = filterActionsKeepingDividers(actions, (action) => !action.hidden);
  expect(result).toEqual([
    { label: "Keep", hidden: false, showGroupDivider: true },
    { label: "Next", hidden: false },
  ]);
  expect(actions[1]).not.toHaveProperty("showGroupDivider");
  expect(filterActionsKeepingDividers(actions, () => false)).toEqual([]);
});
