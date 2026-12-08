import { useEffect } from "react";
import { MemoryRouter, Navigate, Route, Routes, useLocation, useNavigate } from "react-router-dom";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import EmbeddedDeviceWrapper from "./EmbeddedDeviceWrapper";
import { type EmbeddedViewRouteState, rememberEmbeddedView, safeReturnTo } from "./routeState";
// eslint-disable-next-line no-restricted-imports -- the wrapper hosts the protoOS close button slot
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";

const HostedClose = () => <>{useMinerHosting().closeButton}</>;

const Origin = () => {
  const location = useLocation();
  return <div data-testid="origin">{`${location.pathname}${location.search}`}</div>;
};

const renderEmbedded = (entry: string | { pathname: string; state?: EmbeddedViewRouteState }) =>
  render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route
          path="/miners/:id/*"
          element={
            <EmbeddedDeviceWrapper>
              <Routes>
                {/* Mirrors a protoOS index loader redirect, which drops navigation state. */}
                <Route index element={<Navigate to="home" replace />} />
                <Route path="*" element={<HostedClose />} />
              </Routes>
            </EmbeddedDeviceWrapper>
          }
        />
        <Route path="*" element={<Origin />} />
      </Routes>
    </MemoryRouter>,
  );

describe("safeReturnTo", () => {
  it.each([
    ["/fleet/buildings?site=1", "/fleet/buildings?site=1"],
    ["//evil.example", undefined],
    ["/\\evil.example", undefined],
    ["https://evil.example", undefined],
    ["fleet/miners", undefined],
    [42, undefined],
  ])("%s -> %s", (value, expected) => {
    expect(safeReturnTo(value)).toBe(expected);
  });
});

describe("EmbeddedDeviceWrapper close", () => {
  beforeEach(() => {
    // Keep adapter resolution pending so the hosted children stay rendered.
    vi.stubGlobal(
      "fetch",
      vi.fn(() => new Promise(() => undefined)),
    );
  });
  afterEach(() => vi.unstubAllGlobals());

  it("returns to the page of origin with its query", async () => {
    renderEmbedded({
      pathname: "/miners/ct-1/modules",
      state: { kind: "container", returnTo: "/fleet/racks?zone=A", singleMinerMetadata: { minerName: "CT North" } },
    });
    expect(screen.getByText("CT North")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(await screen.findByTestId("origin")).toHaveTextContent("/fleet/racks?zone=A");
  });

  it("keeps the origin across a loader redirect that drops navigation state", async () => {
    rememberEmbeddedView("ct-2", { kind: "container", returnTo: "/fleet/buildings?q=north" });
    renderEmbedded("/miners/ct-2");
    fireEvent.click(await screen.findByRole("button", { name: "Close" }));
    expect(await screen.findByTestId("origin")).toHaveTextContent("/fleet/buildings?q=north");
  });

  it("uses the list for the device kind when there is no valid origin", async () => {
    renderEmbedded({ pathname: "/miners/ct-3/home", state: { kind: "container", returnTo: "//evil.example" } });
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(await screen.findByTestId("origin")).toHaveTextContent("/fleet/buildings");
  });

  it("returns a bookmarked miner view to the miner list", async () => {
    renderEmbedded("/miners/unknown-miner/home");
    expect(screen.getByText("unknown-miner")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(await screen.findByTestId("origin")).toHaveTextContent("/fleet/miners");
  });
});

describe("EmbeddedDeviceWrapper", () => {
  it("remounts the hosted subtree when the miner id changes", () => {
    const onMount = vi.fn();
    const Child = () => {
      useEffect(() => {
        onMount();
      }, []);
      return <div data-testid="embedded-child" />;
    };
    const Switcher = () => {
      const navigate = useNavigate();
      return <button onClick={() => navigate("/miners/miner-2/hashrate")}>switch</button>;
    };

    render(
      <MemoryRouter initialEntries={["/miners/miner-1/hashrate"]}>
        <Switcher />
        <Routes>
          <Route
            path="/miners/:id/*"
            element={
              <EmbeddedDeviceWrapper>
                <Child />
              </EmbeddedDeviceWrapper>
            }
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(onMount).toHaveBeenCalledTimes(1);

    // Same route element, only the :id param changes — without the safeId key
    // the child would stay mounted (keeping miner A's local state).
    fireEvent.click(screen.getByText("switch"));
    expect(onMount).toHaveBeenCalledTimes(2);
  });

  it("keeps an opaque embedded view surface behind the animated content", () => {
    render(
      <MemoryRouter
        initialEntries={[
          {
            pathname: "/miners/miner-1/hashrate",
            state: { singleMinerMetadata: { minerName: "Rig Alpha" } },
          },
        ]}
      >
        <Routes>
          <Route
            path="/miners/:id/*"
            element={
              <EmbeddedDeviceWrapper>
                <div>Embedded miner content</div>
              </EmbeddedDeviceWrapper>
            }
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("single-miner-surface")).toHaveClass("min-h-screen", "bg-surface-base");
    expect(screen.getByTestId("single-miner-content")).toHaveClass("min-h-screen", "bg-surface-base");
  });
});
