import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { GroupedStatusErrors } from "./types";
import {
  computeMinerIssues,
  computeMinerStatus,
  computeMinerStatusSummary,
  useMinerIssues,
  useMinerStatus,
  useMinerStatusSummary,
} from "./useStatusSummary";
import { computeComponentStatusTitle, getComponentDisplayName, getComponentSingularName } from "./utils";

const emptyErrors: GroupedStatusErrors = {
  hashboard: [],
  psu: [],
  fan: [],
  controlBoard: [],
  other: [],
};

describe("getComponentDisplayName", () => {
  it("should return capitalized name without index", () => {
    expect(getComponentDisplayName("hashboard")).toBe("Hashboard");
    expect(getComponentDisplayName("psu")).toBe("PSU");
    expect(getComponentDisplayName("fan")).toBe("Fan");
    expect(getComponentDisplayName("controlBoard")).toBe("Control board");
  });

  it("should return capitalized name with 1-based index", () => {
    expect(getComponentDisplayName("hashboard", 1)).toBe("Hashboard 1");
    expect(getComponentDisplayName("hashboard", 3)).toBe("Hashboard 3");
    expect(getComponentDisplayName("psu", 1)).toBe("PSU 1");
    expect(getComponentDisplayName("fan", 2)).toBe("Fan 2");
    expect(getComponentDisplayName("controlBoard", 1)).toBe("Control board 1");
  });
});

describe("getComponentSingularName", () => {
  it("should return singular lowercase names", () => {
    expect(getComponentSingularName("hashboard")).toBe("hashboard");
    expect(getComponentSingularName("psu")).toBe("PSU");
    expect(getComponentSingularName("fan")).toBe("fan");
    expect(getComponentSingularName("controlBoard")).toBe("control board");
  });
});

describe("computeMinerStatusSummary", () => {
  describe("no errors", () => {
    it('should return condensed="Hashing" when online and not sleeping', () => {
      const result = computeMinerStatusSummary(emptyErrors, false);
      expect(result.condensed).toBe("Hashing");
      expect(result.title).toBe("All systems are operational");
      expect(result.subtitle).toBeUndefined();
    });

    it('should return condensed="Sleeping" when sleeping', () => {
      const result = computeMinerStatusSummary(emptyErrors, true);
      expect(result.condensed).toBe("Sleeping");
      expect(result.title).toBe("All systems are operational");
    });

    it('should return condensed="Offline" when offline (takes priority over sleeping)', () => {
      const result = computeMinerStatusSummary(emptyErrors, true, true);
      expect(result.condensed).toBe("Offline");
      expect(result.title).toBe("Miner is offline");
      expect(result.subtitle).toBeUndefined();
    });

    it('should return condensed="Needs Authentication" when needsAuthentication is true', () => {
      const result = computeMinerStatusSummary(emptyErrors, false, false, true);
      expect(result.condensed).toBe("Needs Authentication");
      expect(result.title).toBe("Authentication required");
    });

    it('should return condensed="Needs mining pool" when needsMiningPool is true', () => {
      const result = computeMinerStatusSummary(emptyErrors, false, false, false, true);
      expect(result.condensed).toBe("Needs mining pool");
      expect(result.title).toBe("Mining pool required");
    });

    it("should prioritize offline > needsAuthentication > sleeping > needsMiningPool", () => {
      // All flags true - offline wins
      const offlineWins = computeMinerStatusSummary(emptyErrors, true, true, true, true);
      expect(offlineWins.condensed).toBe("Offline");

      // needsAuth and others (not offline) - needsAuth wins
      const needsAuthWins = computeMinerStatusSummary(emptyErrors, true, false, true, true);
      expect(needsAuthWins.condensed).toBe("Needs Authentication");

      // sleeping and needsMiningPool - sleeping wins
      const sleepingWins = computeMinerStatusSummary(emptyErrors, true, false, false, true);
      expect(sleepingWins.condensed).toBe("Sleeping");
    });

    it('should default to condensed="Hashing" when no flags provided', () => {
      const result = computeMinerStatusSummary(emptyErrors);
      expect(result.condensed).toBe("Hashing");
      expect(result.title).toBe("All systems are operational");
    });
  });

  describe("offline/sleeping takes priority for condensed only", () => {
    it('should return condensed="Sleeping" but title shows error when there are errors', () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
      };
      const result = computeMinerStatusSummary(errors, true);
      expect(result.condensed).toBe("Sleeping");
      expect(result.title).toBe("Hashboard 1 failure");
    });

    it('should return condensed="Offline" and show single error in subtitle when offline', () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
      };
      const result = computeMinerStatusSummary(errors, false, true);
      expect(result.condensed).toBe("Offline");
      expect(result.title).toBe("Miner is offline");
      expect(result.subtitle).toBe("Hashboard 1 failure");
    });

    it('should return condensed="Offline" and show multiple errors in subtitle when offline', () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
        psu: [{ componentType: "psu", slot: 1 }],
      };
      const result = computeMinerStatusSummary(errors, false, true);
      expect(result.condensed).toBe("Offline");
      expect(result.title).toBe("Miner is offline");
      expect(result.subtitle).toBe("Multiple failures");
    });
  });

  describe("single error", () => {
    it.each<{ name: string; errors: Partial<GroupedStatusErrors>; expected: string }>([
      {
        name: "hashboard with slot",
        errors: { hashboard: [{ componentType: "hashboard", slot: 1 }] },
        expected: "Hashboard 1 failure",
      },
      {
        name: "control board without index",
        errors: { controlBoard: [{ componentType: "controlBoard" }] },
        expected: "Control board failure",
      },
      {
        name: "hashboard without slot",
        errors: { hashboard: [{ componentType: "hashboard" }] },
        expected: "Hashboard failure",
      },
    ])('should return "$expected" for $name', ({ errors, expected }) => {
      const result = computeMinerStatusSummary({ ...emptyErrors, ...errors });
      expect(result.condensed).toBe(expected);
      expect(result.title).toBe(expected);
    });
  });

  describe("multiple errors on one component type", () => {
    it.each<{ errors: Partial<GroupedStatusErrors>; expected: string }>([
      {
        errors: {
          hashboard: [
            { componentType: "hashboard", slot: 1 },
            { componentType: "hashboard", slot: 2 },
          ],
        },
        expected: "Multiple hashboard failures",
      },
    ])('should return "$expected"', ({ errors, expected }) => {
      const result = computeMinerStatusSummary({ ...emptyErrors, ...errors });
      expect(result.condensed).toBe(expected);
      expect(result.title).toBe(expected);
    });
  });

  describe("multiple component types with errors", () => {
    it('should return "Multiple failures" when hashboard and PSU have errors', () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
        psu: [{ componentType: "psu", slot: 1 }],
      };
      const result = computeMinerStatusSummary(errors);
      expect(result.condensed).toBe("Multiple failures");
      expect(result.title).toBe("Multiple failures");
    });

    it('should return "Multiple failures" when all component types have errors', () => {
      const errors: GroupedStatusErrors = {
        hashboard: [{ componentType: "hashboard", slot: 1 }],
        psu: [{ componentType: "psu", slot: 1 }],
        fan: [{ componentType: "fan", slot: 1 }],
        controlBoard: [{ componentType: "controlBoard" }],
        other: [],
      };
      const result = computeMinerStatusSummary(errors);
      expect(result.condensed).toBe("Multiple failures");
      expect(result.title).toBe("Multiple failures");
    });
  });
});

describe("computeComponentStatusTitle", () => {
  describe("no errors", () => {
    it('should return "All systems are operational"', () => {
      expect(computeComponentStatusTitle("hashboard", 1, 0)).toBe("All systems are operational");
    });

    it('should return "All systems are operational" for any component type', () => {
      expect(computeComponentStatusTitle("psu", 2, 0)).toBe("All systems are operational");
      expect(computeComponentStatusTitle("fan", undefined, 0)).toBe("All systems are operational");
    });
  });

  describe("single error", () => {
    it("should return null to indicate UI should show error message instead", () => {
      expect(computeComponentStatusTitle("hashboard", 1, 1)).toBeNull();
      expect(computeComponentStatusTitle("psu", 2, 1)).toBeNull();
      expect(computeComponentStatusTitle("fan", 3, 1)).toBeNull();
      expect(computeComponentStatusTitle("controlBoard", undefined, 1)).toBeNull();
    });
  });

  describe("multiple errors", () => {
    it('should return "[Component] [slot] has multiple failures" with slot', () => {
      expect(computeComponentStatusTitle("hashboard", 1, 3)).toBe("Hashboard 1 has multiple failures");
      expect(computeComponentStatusTitle("psu", 2, 2)).toBe("PSU 2 has multiple failures");
      expect(computeComponentStatusTitle("fan", 3, 5)).toBe("Fan 3 has multiple failures");
    });

    it('should return "[Component] has multiple failures" without index', () => {
      expect(computeComponentStatusTitle("controlBoard", undefined, 2)).toBe("Control board has multiple failures");
    });
  });
});

describe("computeMinerStatus", () => {
  describe("priority order", () => {
    it('should return "Offline" when isOffline is true (highest priority)', () => {
      const result = computeMinerStatus(true, false, false);
      expect(result).toBe("Offline");
    });

    it('should return "Offline" even when sleeping and needs attention are also true', () => {
      const result = computeMinerStatus(true, true, true);
      expect(result).toBe("Offline");
    });

    it('should return "Sleeping" when not offline but is sleeping', () => {
      const result = computeMinerStatus(false, true, false);
      expect(result).toBe("Sleeping");
    });

    it('should return "Sleeping" over "Needs attention" when both are true', () => {
      const result = computeMinerStatus(false, true, true);
      expect(result).toBe("Sleeping");
    });

    it('should return "Needs attention" when not offline or sleeping but needs attention', () => {
      const result = computeMinerStatus(false, false, true);
      expect(result).toBe("Needs attention");
    });

    it('should return "Hashing" when no flags are true (default)', () => {
      const result = computeMinerStatus(false, false, false);
      expect(result).toBe("Hashing");
    });
  });
});

describe("computeMinerIssues", () => {
  describe("no issues", () => {
    it("should return no issues when all flags are false and no errors", () => {
      const result = computeMinerIssues(false, false, emptyErrors);
      expect(result.hasIssues).toBe(false);
      expect(result.summary).toBeNull();
    });
  });

  describe("authentication priority", () => {
    it('should return "Authentication required" when needsAuthentication is true', () => {
      const result = computeMinerIssues(true, false, emptyErrors);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Authentication required");
    });

    it("should prioritize auth over pool when both are true", () => {
      const result = computeMinerIssues(true, true, emptyErrors);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Authentication required");
    });

    it("should prioritize auth over hardware errors", () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
      };
      const result = computeMinerIssues(true, false, errors);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Authentication required");
    });
  });

  describe("pool priority", () => {
    it('should return "Pool required" when needsMiningPool is true and no auth needed', () => {
      const result = computeMinerIssues(false, true, emptyErrors);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Pool required");
    });

    it("should prioritize pool over hardware errors", () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
      };
      const result = computeMinerIssues(false, true, errors);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Pool required");
    });
  });

  describe("firmware status", () => {
    it('should return "Updating firmware" when isUpdating is true', () => {
      const result = computeMinerIssues(false, false, emptyErrors, true, false);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Updating firmware");
    });

    it('should return "Reboot required" when isRebootRequired is true', () => {
      const result = computeMinerIssues(false, false, emptyErrors, false, true);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Reboot required");
    });

    it("should prioritize auth over firmware status", () => {
      const result = computeMinerIssues(true, false, emptyErrors, true, false);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Authentication required");
    });

    it("should prioritize pool over firmware status", () => {
      const result = computeMinerIssues(false, true, emptyErrors, false, true);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Pool required");
    });

    it("should prioritize updating over reboot required", () => {
      const result = computeMinerIssues(false, false, emptyErrors, true, true);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Updating firmware");
    });

    it("should prioritize firmware status over hardware errors", () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
      };
      const result = computeMinerIssues(false, false, errors, false, true);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Reboot required");
    });
  });

  describe("hardware errors only", () => {
    it("should return specific component failure for single error", () => {
      const errors: GroupedStatusErrors = {
        ...emptyErrors,
        hashboard: [{ componentType: "hashboard", slot: 1 }],
      };
      const result = computeMinerIssues(false, false, errors);
      expect(result.hasIssues).toBe(true);
      expect(result.summary).toBe("Hashboard 1 failure");
    });
  });
});

describe("status hooks", () => {
  const errors: GroupedStatusErrors = { ...emptyErrors, fan: [{ componentType: "fan", slot: 2 }] };

  it("useMinerStatus returns the result of computeMinerStatus", () => {
    const { result } = renderHook(() => useMinerStatus(false, true, true));
    expect(result.current).toBe(computeMinerStatus(false, true, true));
  });

  it("useMinerIssues returns the result of computeMinerIssues, with the same object between renders", () => {
    const { result, rerender } = renderHook(() => useMinerIssues(false, false, errors));
    expect(result.current).toEqual(computeMinerIssues(false, false, errors));
    const first = result.current;
    rerender();
    expect(result.current).toBe(first);
  });

  it("useMinerStatusSummary returns the result of computeMinerStatusSummary, with the same object between renders", () => {
    const { result, rerender } = renderHook(() => useMinerStatusSummary(errors, false, true));
    expect(result.current).toEqual(computeMinerStatusSummary(errors, false, true));
    const first = result.current;
    rerender();
    expect(result.current).toBe(first);
  });
});
