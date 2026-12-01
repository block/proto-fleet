import { fireEvent, render } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";
import SegmentedControl from "./SegmentedControl";

describe("Segmented control", () => {
  const segments = [
    {
      key: "active",
      title: "Active",
    },
    {
      key: "archive",
      title: "Archive",
    },
  ];

  test("renders with provided segments", () => {
    const { getByRole } = render(<SegmentedControl segments={segments} onSelect={vi.fn()} />);
    segments.forEach((segment) => {
      expect(getByRole("button", { name: segment.title })).toBeInTheDocument();
    });
  });

  test.each(["sliding", "wrapping"] as const)("updates the pressed segment in the %s variant", (variant) => {
    const onSelect = vi.fn();
    const { getByRole } = render(<SegmentedControl variant={variant} segments={segments} onSelect={onSelect} />);
    const active = getByRole("button", { name: "Active" });
    const archive = getByRole("button", { name: "Archive" });

    expect(active).toHaveAttribute("aria-pressed", "true");
    expect(archive).toHaveAttribute("aria-pressed", "false");

    fireEvent.mouseDown(archive);

    expect(onSelect).toHaveBeenCalledWith("archive");
    expect(active).toHaveAttribute("aria-pressed", "false");
    expect(archive).toHaveAttribute("aria-pressed", "true");
  });

  test("applies active class to the selected segment", () => {
    const { getByRole } = render(<SegmentedControl segments={segments} onSelect={vi.fn()} />);
    expect(getByRole("button", { name: "Active" })).toHaveClass("text-emphasis-200");
    expect(getByRole("button", { name: "Archive" })).toHaveClass("text-200 text-text-primary-30");
  });

  test("renders a sliding indicator by default", () => {
    const { getByTestId } = render(<SegmentedControl segments={segments} onSelect={vi.fn()} />);
    expect(getByTestId("segmented-control-indicator")).toBeInTheDocument();
  });

  test("highlights the pressed button without a sliding indicator in the wrapping variant", () => {
    const { getByRole, queryByTestId } = render(
      <SegmentedControl variant="wrapping" segments={segments} onSelect={vi.fn()} />,
    );
    const active = getByRole("button", { name: "Active" });
    const archive = getByRole("button", { name: "Archive" });

    expect(queryByTestId("segmented-control-indicator")).not.toBeInTheDocument();
    expect(active).toHaveClass("bg-surface-elevated-base shadow-100");
    expect(archive).not.toHaveClass("bg-surface-elevated-base");

    fireEvent.mouseDown(archive);

    expect(active).not.toHaveClass("bg-surface-elevated-base");
    expect(archive).toHaveClass("bg-surface-elevated-base shadow-100");
  });

  test("uses formatted segment titles as button names", () => {
    const { getByRole } = render(
      <SegmentedControl
        segments={[
          {
            key: "temperature",
            title: (
              <>
                Temperature <span>°C</span>
              </>
            ),
          },
        ]}
        onSelect={vi.fn()}
      />,
    );
    expect(getByRole("button", { name: "Temperature °C" })).toBeInTheDocument();
  });

  test("does not break when no segments are provided", () => {
    const { container } = render(<SegmentedControl segments={[]} onSelect={vi.fn()} />);
    expect(container).toBeEmptyDOMElement();
  });
});
