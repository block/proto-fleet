/**
 * Helper functions for status summary computation
 */

import type { GroupedStatusErrors, StatusComponentType } from "./types";
import { COMPONENT_VOCABULARY, getComponentName } from "@/shared/constants/componentVocabulary";

/**
 * Get display name for a component type with optional slot number
 * @param componentType - The component type
 * @param slot - Optional 1-based slot number
 * @returns Formatted name like "Hashboard 1", "PSU 2", "Control board"
 */
export function getComponentDisplayName(componentType: StatusComponentType, slot?: number): string {
  const name = getComponentName(componentType);

  if (slot !== undefined) {
    return `${name} ${slot}`;
  }

  return name;
}

/**
 * Get the singular lowercase form of a component name for use in sentences
 * @param componentType - The component type
 * @returns Singular lowercase name like "hashboard", "PSU", "control board"
 */
export function getComponentSingularName(componentType: StatusComponentType): string {
  return COMPONENT_VOCABULARY[componentType].singular;
}

/**
 * Pure function to compute component status title
 *
 * @param componentType - The component type being viewed
 * @param slot - The specific component slot (1-based)
 * @param errorCount - Number of errors for this specific component
 * @returns Title string or null (null means don't render title, show error instead)
 */
export function computeComponentStatusTitle(
  componentType: StatusComponentType,
  slot: number | undefined,
  errorCount: number,
): string | null {
  // No errors
  if (errorCount === 0) {
    return "All systems are operational";
  }

  // Single error - return null to indicate the UI should show the error message instead
  if (errorCount === 1) {
    return null;
  }

  // Multiple errors
  const displayName = getComponentDisplayName(componentType, slot);

  // "other" type uses "Needs attention" without "has multiple failures" suffix
  if (componentType === "other") {
    return displayName;
  }

  return `${displayName} has multiple failures`;
}

/**
 * Analyze grouped errors to determine error distribution
 */
export function analyzeErrors(groupedErrors: GroupedStatusErrors): {
  componentTypesWithErrors: Array<{
    type: StatusComponentType;
    errors: GroupedStatusErrors[StatusComponentType];
  }>;
} {
  const componentTypesWithErrors: Array<{
    type: StatusComponentType;
    errors: GroupedStatusErrors[StatusComponentType];
  }> = [];

  for (const [type, errors] of Object.entries(groupedErrors)) {
    if (errors.length > 0) {
      componentTypesWithErrors.push({
        type: type as StatusComponentType,
        errors,
      });
    }
  }

  return { componentTypesWithErrors };
}
