import { render, screen } from "@testing-library/react";
import { describe, expect, test } from "vitest";

import Callout from "./Callout";

const renderCallout = (intent: Parameters<typeof Callout>[0]["intent"]) =>
  render(<Callout intent={intent} header="Header" title="Title" prefixIcon={<span>icon</span>} />);

describe("Callout", () => {
  test.each([
    ["information", "bg-intent-info-fill", "text-intent-info-fill"],
    ["success", "bg-intent-success-fill", "text-intent-success-fill"],
    ["warning", "bg-intent-warning-fill", "text-intent-warning-fill"],
    ["danger", "bg-intent-critical-fill", "text-intent-critical-fill"],
  ] as const)("colors the header and the icon of the %s intent", (intent, headerColor, iconColor) => {
    renderCallout(intent);
    expect(screen.getByText("Header")).toHaveClass(headerColor);
    expect(screen.getByText("icon").parentElement).toHaveClass(iconColor);
  });

  test("shows no header, and uses the text color for the icon, for the default intent", () => {
    renderCallout("default");
    expect(screen.queryByText("Header")).not.toBeInTheDocument();
    expect(screen.getByText("icon").parentElement).toHaveClass("text-text-primary");
  });
});
