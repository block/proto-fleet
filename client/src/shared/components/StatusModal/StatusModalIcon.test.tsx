import { render } from "@testing-library/react";
import { describe, expect, test } from "vitest";

import StatusModalIcon from "./StatusModalIcon";

describe("StatusModalIcon", () => {
  test.each([
    ["info", "text-text-primary-30"],
    ["success", "text-intent-success-fill"],
    ["warning", "text-intent-warning-fill"],
    ["critical", "text-intent-critical-fill"],
  ] as const)("uses the color of the %s intent", (intent, color) => {
    const { container } = render(
      <StatusModalIcon intent={intent}>
        <span>icon</span>
      </StatusModalIcon>,
    );
    expect(container.firstChild).toHaveClass(color);
  });

  test("uses the gray info color when no intent is given", () => {
    const { container } = render(
      <StatusModalIcon>
        <span>icon</span>
      </StatusModalIcon>,
    );
    expect(container.firstChild).toHaveClass("text-text-primary-30");
  });
});
