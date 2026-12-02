import { describe, expect, test } from "vitest";

import { type ComponentType, getComponentName, getComponentTitle } from "./componentVocabulary";

describe("component vocabulary", () => {
  test.each<[ComponentType, string, string]>([
    ["hashboard", "Hashboard", "Hashboard status"],
    ["psu", "PSU", "PSU status"],
    ["fan", "Fan", "Fan status"],
    ["controlBoard", "Control board", "Control board status"],
    ["tank", "Tank", "Tank status"],
    ["other", "Needs attention", "Needs attention"],
  ])("gives the name and the status title of %s", (type, name, title) => {
    expect(getComponentName(type)).toBe(name);
    expect(getComponentTitle(type)).toBe(title);
  });
});
