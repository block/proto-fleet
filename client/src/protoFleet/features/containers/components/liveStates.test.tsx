import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import FanCard from "./FanCard";
import TankModuleGrid from "./TankModuleGrid";
import { previewModuleSlots } from "./tankModuleSlots";

describe("unavailable observations", () => {
  it("uses known preview states for boards and keeps unavailable board states unknown", () => {
    const slots = previewModuleSlots(6, 1, ["healthy", "sleeping", "offline", "attention", "isolated"], "Tank 1");
    render(<TankModuleGrid cols={6} rows={1} label="Tank 1" slots={slots} />);

    const modules = screen.getAllByTestId("tank-module");
    const boardStates = modules.map((module) =>
      [...module.querySelectorAll("[data-board-state]")].map((board) => board.getAttribute("data-board-state")),
    );
    expect(boardStates).toEqual([
      ["healthy", "healthy", "healthy"],
      ["sleeping", "sleeping", "sleeping"],
      ["offline", "offline", "offline"],
      ["unknown", "unknown", "unknown"],
      ["unknown", "unknown", "unknown"],
      ["unknown", "unknown", "unknown"],
    ]);
    expect(modules[5]).toHaveAttribute("data-module-state", "unknown");
  });
  it("shows an unavailable fan reading without an unsupported switch", () => {
    render(<FanCard label="Fan 1" on={undefined} speedPercent={undefined} powerLabel="—" />);
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    expect(screen.queryByText("0 W")).not.toBeInTheDocument();
    expect(screen.getByText("— W")).toBeInTheDocument();
  });
});
