import { pluralize } from "@/shared/utils/countLabel";

export const targetSelectPlaceholderLabel = "Select";

export function getTargetButtonLabel(count: number, singular: string): string {
  if (count === 0) {
    return targetSelectPlaceholderLabel;
  }

  const noun = pluralize(count, singular);
  return `${count} ${noun}`;
}
