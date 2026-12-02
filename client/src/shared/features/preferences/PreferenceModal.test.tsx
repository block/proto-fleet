import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import PreferenceModal from "./PreferenceModal";

const options = [
  { value: "first", text: "First option", testId: "first-option" },
  { value: "second", text: "Second option", testId: "second-option" },
] as const;

const setup = (value: "first" | "second" = "first") => {
  const onChange = vi.fn();
  const onClickDone = vi.fn();
  render(
    <PreferenceModal
      title="Order"
      options={[...options]}
      value={value}
      onChange={onChange}
      onClickDone={onClickDone}
    />,
  );
  return { onChange, onClickDone };
};

describe("PreferenceModal", () => {
  it("names the dialog with the title and marks the current value", () => {
    setup("second");
    expect(screen.getByRole("dialog", { name: "Order" })).toBeInTheDocument();
    const radios = screen.getAllByRole("radio") as HTMLInputElement[];
    expect(radios.map((radio) => radio.checked)).toEqual([false, true]);
  });

  it("gives the value of the option that the user selects to onChange", () => {
    const { onChange } = setup("first");
    fireEvent.click(screen.getByTestId("second-option"));
    expect(onChange).toHaveBeenCalledExactlyOnceWith("second");
  });

  it("does not call onChange when the user selects the current value again", () => {
    const { onChange } = setup("first");
    fireEvent.click(screen.getByTestId("first-option"));
    expect(onChange).not.toHaveBeenCalled();
  });

  it("calls onClickDone one time from the Done button and one time from the close button", () => {
    const { onClickDone } = setup();
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(onClickDone).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
    expect(onClickDone).toHaveBeenCalledTimes(2);
  });
});
