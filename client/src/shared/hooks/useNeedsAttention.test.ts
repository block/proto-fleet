import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { computeNeedsAttention, useNeedsAttention } from "./useNeedsAttention";

describe("computeNeedsAttention", () => {
  describe("no issues", () => {
    it("should return false when all flags are false and no errors", () => {
      const result = computeNeedsAttention(false, false, []);
      expect(result).toBe(false);
    });

    it("should return false when errors is undefined", () => {
      const result = computeNeedsAttention(false, false, undefined);
      expect(result).toBe(false);
    });
  });

  describe("authentication flag", () => {
    it("should return true when needsAuthentication is true", () => {
      const result = computeNeedsAttention(true, false, []);
      expect(result).toBe(true);
    });

    it("should return true when needsAuthentication is true even with empty errors", () => {
      const result = computeNeedsAttention(true, false, undefined);
      expect(result).toBe(true);
    });
  });

  describe("mining pool flag", () => {
    it("should return true when needsMiningPool is true", () => {
      const result = computeNeedsAttention(false, true, []);
      expect(result).toBe(true);
    });

    it("should return true when needsMiningPool is true even with empty errors", () => {
      const result = computeNeedsAttention(false, true, undefined);
      expect(result).toBe(true);
    });
  });

  describe("hardware errors", () => {
    it("should return true when errors array has items", () => {
      const errors = [{ componentType: "hashboard", slot: 1 }];
      const result = computeNeedsAttention(false, false, errors);
      expect(result).toBe(true);
    });
  });

  describe("device error flag", () => {
    it("should return true when hasDeviceError is true", () => {
      // Act
      const result = computeNeedsAttention(false, false, [], true);

      // Assert
      expect(result).toBe(true);
    });
  });

  describe("firmware status flag", () => {
    it("should return true when hasFirmwareStatus is true", () => {
      const result = computeNeedsAttention(false, false, [], false, true);
      expect(result).toBe(true);
    });

    it("should return false when hasFirmwareStatus is false and no other issues", () => {
      const result = computeNeedsAttention(false, false, [], false, false);
      expect(result).toBe(false);
    });

    it("should default hasFirmwareStatus to false when not provided", () => {
      const result = computeNeedsAttention(false, false, [], false);
      expect(result).toBe(false);
    });
  });

  describe("combined flags", () => {
    it("should return true when all flags are true", () => {
      const errors = [{ componentType: "fan", slot: 1 }];
      const result = computeNeedsAttention(true, true, errors, true);
      expect(result).toBe(true);
    });
  });
});

describe("useNeedsAttention", () => {
  it("should recompute when inputs change", () => {
    const errors = [{ componentType: "hashboard", slot: 1 }];
    const { result, rerender } = renderHook(
      ({ needsAuth, needsPool, errs }) => useNeedsAttention(needsAuth, needsPool, errs),
      {
        initialProps: {
          needsAuth: false,
          needsPool: false,
          errs: errors,
        },
      },
    );

    expect(result.current).toBe(true);

    // Rerender with different errors (empty)
    rerender({
      needsAuth: false,
      needsPool: false,
      errs: [],
    });

    // Result should change
    expect(result.current).toBe(false);
  });
});
