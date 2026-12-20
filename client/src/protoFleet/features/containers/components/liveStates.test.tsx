import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import TankModuleGrid from "./TankModuleGrid";

describe("unavailable observations", () => {
  it("does not treat missing module observations as healthy", () => {
    render(<TankModuleGrid cols={2} rows={1} modules={["healthy"]} label="Tank 1" />);
    expect(screen.getAllByTestId("tank-module")[1]).toHaveAttribute("data-module-state", "unknown");
  });
});
