import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import TemperatureValue from "./TemperatureValue";

describe("TemperatureValue", () => {
  it("shows a Celsius value with one decimal place", () => {
    const { container } = render(<TemperatureValue value={45} temperatureUnit="C" />);

    expect(container).toHaveTextContent("45.0 °C");
  });

  it("converts the value when the unit is Fahrenheit", () => {
    const { container } = render(<TemperatureValue value={45} temperatureUnit="F" />);

    expect(container).toHaveTextContent("113.0 °F");
  });

  it("shows N/A for a null value", () => {
    const { container } = render(<TemperatureValue value={null} temperatureUnit="C" />);

    expect(container).toHaveTextContent("N/A");
  });

  it("shows a skeleton while the value is not loaded", () => {
    render(<TemperatureValue value={undefined} temperatureUnit="C" />);

    expect(screen.getByTestId("skeleton-bar")).toBeInTheDocument();
  });
});
