import { render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import TemperatureValue from "./TemperatureValue";
import useMinerStore from "@/protoOS/store/useMinerStore";

describe("ProtoOS TemperatureValue", () => {
  afterEach(() => {
    useMinerStore.getState().ui.setTemperatureUnit("C");
  });

  it("shows the value in the temperature unit of the ProtoOS preferences", () => {
    useMinerStore.getState().ui.setTemperatureUnit("F");

    const { container } = render(<TemperatureValue value={45} />);

    expect(container).toHaveTextContent("113.0 °F");
  });

  it("shows Celsius when the preference is Celsius", () => {
    useMinerStore.getState().ui.setTemperatureUnit("C");

    const { container } = render(<TemperatureValue value={45} />);

    expect(container).toHaveTextContent("45.0 °C");
  });
});
