import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import ModuleOnlyHost from "./ModuleOnlyHost";
import { CONTAINER_MODULE_LAYOUT } from "@/protoOS/features/diagnostic/hashboardLayout/layouts";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

const mocks = vi.hoisted(() => ({
  onClose: vi.fn() as (() => void) | undefined,
  telemetryError: undefined as string | undefined,
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({
    minerRoot: "/miners/ct-1",
    adapter: {},
    closeButton: <button>Host close</button>,
    onClose: mocks.onClose,
  }),
}));
vi.mock("@/protoOS/api/hooks/useTelemetry", () => ({ useTelemetry: () => ({ error: mocks.telemetryError }) }));
vi.mock("@/protoOS/api/hooks/useHashboardStatus", () => ({
  useHashboardStatus: () => ({ error: undefined, pending: false }),
}));
vi.mock("@/protoOS/features/diagnostic/hashboardLayout", async (original) => ({
  ...(await original<object>()),
  useHashboardLayout: () => CONTAINER_MODULE_LAYOUT,
}));

const Location = () => {
  const location = useLocation();
  return <span data-testid="location">{location.pathname}</span>;
};

const showHost = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <Location />
      <Routes>
        <Route path="/miners/ct-1/module/:tankId/:moduleId" element={<ModuleOnlyHost />} />
        <Route path="*" element={null} />
      </Routes>
    </MemoryRouter>,
  );

beforeEach(() => {
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 100, 40));
  mocks.onClose = vi.fn();
  mocks.telemetryError = undefined;
  useMinerStore.getState().resetDeviceData();
});

const seedContainer = () => {
  const fixture = tanksFixture(2, 12);
  seedHardware(fixture.hardware);
  useMinerStore.getState().telemetry.mergeTelemetry(fixture.telemetry);
};

describe("ModuleOnlyHost", () => {
  test("shows a loading state with the host close before the topology arrives", () => {
    showHost("/miners/ct-1/module/1/2");
    expect(screen.getByRole("status", { name: "Loading module" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Host close" })).toBeInTheDocument();
  });

  test("shows a closable error when the topology reads fail, then the module after a successful read", () => {
    mocks.telemetryError = "Container map unavailable";
    const view = showHost("/miners/ct-1/module/2/3");
    expect(screen.getByRole("alert")).toHaveTextContent("Unable to load the module.");
    expect(screen.getByRole("button", { name: "Host close" })).toBeInTheDocument();
    expect(screen.queryByRole("status", { name: "Loading module" })).not.toBeInTheDocument();

    mocks.telemetryError = undefined;
    seedContainer();
    view.rerender(
      <MemoryRouter initialEntries={["/miners/ct-1/module/2/3"]}>
        <Routes>
          <Route path="/miners/ct-1/module/:tankId/:moduleId" element={<ModuleOnlyHost />} />
        </Routes>
      </MemoryRouter>,
    );
    expect(within(screen.getByRole("dialog", { name: "Modules" })).getByText("T2-P3")).toBeInTheDocument();
  });

  test("renders only the module modal and closes through the host", () => {
    seedContainer();
    showHost("/miners/ct-1/module/2/3");
    const dialog = screen.getByRole("dialog", { name: "Modules" });
    expect(within(dialog).getByText("T2-P3")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Modules" })).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
    expect(mocks.onClose).toHaveBeenCalledTimes(1);
  });

  test("warns when telemetry fails after topology was loaded", () => {
    seedContainer();
    mocks.telemetryError = "Read failed";
    showHost("/miners/ct-1/module/2/3");
    expect(screen.getByRole("dialog", { name: "Modules" })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not refresh module readings");
  });

  test("keeps sibling selection on the module-only route", () => {
    seedContainer();
    showHost("/miners/ct-1/module/2/3");
    fireEvent.click(screen.getByRole("button", { name: "T2-P3" }));
    fireEvent.click(screen.getByRole("button", { name: "T2-P4" }));
    expect(screen.getByTestId("location")).toHaveTextContent("/miners/ct-1/module/2/4");
  });

  test("reports a module that the controller does not have, with the host close button", () => {
    seedContainer();
    showHost("/miners/ct-1/module/9/1");
    expect(screen.getByText("Module not found.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Host close" })).toBeInTheDocument();
  });

  test("falls back to the modules list without a host close action", () => {
    mocks.onClose = undefined;
    seedContainer();
    showHost("/miners/ct-1/module/1/1");
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.getByTestId("location")).toHaveTextContent("/miners/ct-1/modules");
  });
});
