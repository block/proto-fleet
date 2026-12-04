// @vitest-environment node
import { describe, expect, it } from "vitest";

import { formatActivityActor } from "./formatActor";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

describe("formatActivityActor", () => {
  it("shows the username, then the actor type", () => {
    expect(formatActivityActor({ username: "alice", actorType: "user" })).toBe("alice");
    expect(formatActivityActor({ actorType: "user" })).toBe("User");
    expect(formatActivityActor({ actorType: "system" })).toBe("System");
    expect(formatActivityActor({ actorType: "scheduler" })).toBe("Scheduler");
    expect(formatActivityActor({ actorType: "curtailment" })).toBe("Curtailment");
    expect(formatActivityActor({ actorType: "unknown" })).toBe(INACTIVE_PLACEHOLDER);
    expect(formatActivityActor({ actorType: "" })).toBe(INACTIVE_PLACEHOLDER);
  });
});
