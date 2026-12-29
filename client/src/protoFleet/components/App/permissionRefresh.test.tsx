import { MemoryRouter, Route, Routes } from "react-router-dom";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import { isNavItemAllowedByPermissions, secondaryNavItems } from "@/protoFleet/config/navItems";
import SettingsLayout from "@/protoFleet/features/settings/components/SettingsLayout";
import { useCheckAuthentication } from "@/protoFleet/store/hooks/useAuthentication";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const mocks = vi.hoisted(() => ({ refresh: vi.fn() }));
vi.mock("@/protoFleet/api/clients", () => ({ authClient: { getSessionPermissions: mocks.refresh } }));
vi.mock("@/protoFleet/components/SecondaryNavigation", () => ({ default: () => null }));
vi.mock("@/protoFleet/routing/useActiveSite", () => ({ useActiveSite: () => ({ activeSite: { kind: "all" } }) }));
vi.mock("@/shared/utils/prefetchRoutes", () => ({ prefetchRoutes: () => () => {} }));

function RestoredApp() {
  const { loading, hasAccess, permissionsError, retryPermissions } = useCheckAuthentication();
  const permissions = useFleetStore((state) => state.auth.permissions);
  if (permissionsError) return <button onClick={retryPermissions}>Retry permissions</button>;
  if (loading || !hasAccess) return <p>Loading permissions</p>;
  return (
    <Routes>
      <Route
        path="/"
        element={
          <nav>
            {secondaryNavItems
              .filter((item) => isNavItemAllowedByPermissions(item, permissions))
              .map((item) => (
                <a key={item.path} href={item.path}>
                  {item.label}
                </a>
              ))}
          </nav>
        }
      />
      <Route
        path="/settings/blocking-operations"
        element={
          <SettingsLayout>
            <p>Recovery page</p>
          </SettingsLayout>
        }
      />
      <Route path="/settings/preferences" element={<p>Preferences page</p>} />
      <Route path="/edit" element={<input aria-label="Draft" />} />
      <Route path="/auth" element={<p>Sign in</p>} />
    </Routes>
  );
}

beforeEach(async () => {
  mocks.refresh.mockReset();
  localStorage.clear();
  useFleetStore.getState().auth.logout();
  localStorage.setItem(
    "proto-fleet-auth",
    JSON.stringify({
      state: {
        auth: {
          isAuthenticated: true,
          sessionExpiry: new Date(Date.now() + 60_000),
          sessionGeneration: 7,
          username: "owner",
          role: "SUPER_ADMIN",
          permissions: ["role:manage"],
          permissionsScope: "org",
        },
      },
      version: 0,
    }),
  );
  await useFleetStore.persist.rehydrate();
});

it.each(["/", "/settings/blocking-operations"])("refreshes a pre-upgrade session before rendering %s", async (path) => {
  let finish!: (value: { permissions: string[] }) => void;
  mocks.refresh.mockReturnValue(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  render(
    <MemoryRouter initialEntries={[path]}>
      <RestoredApp />
    </MemoryRouter>,
  );
  expect(screen.getByText("Loading permissions")).toBeInTheDocument();
  expect(screen.queryByText("Preferences page")).not.toBeInTheDocument();
  await act(async () => finish({ permissions: ["devicewrite:recover"] }));
  if (path === "/") expect(await screen.findByRole("link", { name: "Blocking operations" })).toBeInTheDocument();
  else expect(await screen.findByText("Recovery page")).toBeInTheDocument();
  expect(mocks.refresh).toHaveBeenCalledTimes(1);
});

it("refreshes site permissions separately and clears them on logout", async () => {
  const sitePermissions = { "7": { permissions: ["site:read", "fleet:read", "miner:read", "miner:rename"] } };
  mocks.refresh.mockResolvedValue({ permissions: [], sitePermissions });
  render(
    <MemoryRouter initialEntries={["/edit"]}>
      <RestoredApp />
    </MemoryRouter>,
  );
  await screen.findByRole("textbox", { name: "Draft" });
  expect(useFleetStore.getState().auth.permissions).toEqual([]);
  expect(useFleetStore.getState().auth.sitePermissions).toEqual(sitePermissions);
  expect(localStorage.getItem("proto-fleet-auth")).not.toContain("miner:rename");
  act(() => useFleetStore.getState().auth.logout());
  expect(useFleetStore.getState().auth.sitePermissions).toEqual({});
});

it("applies revoked permissions before the route guard", async () => {
  useFleetStore.getState().auth.setPermissions(["devicewrite:recover"]);
  mocks.refresh.mockResolvedValue({ permissions: [] });
  render(
    <MemoryRouter initialEntries={["/settings/blocking-operations"]}>
      <RestoredApp />
    </MemoryRouter>,
  );
  expect(await screen.findByText("Preferences page")).toBeInTheDocument();
  expect(screen.queryByText("Recovery page")).not.toBeInTheDocument();
});

it("preserves the mounted page when password or username updates change the session", async () => {
  mocks.refresh.mockReturnValue(new Promise(() => {})).mockResolvedValueOnce({ permissions: ["devicewrite:recover"] });
  render(
    <MemoryRouter initialEntries={["/edit"]}>
      <RestoredApp />
    </MemoryRouter>,
  );
  const draft = await screen.findByRole("textbox", { name: "Draft" });
  fireEvent.change(draft, { target: { value: "Unsaved changes" } });

  act(() => useFleetStore.getState().auth.setSessionExpiry(new Date(Date.now() + 120_000)));
  expect(screen.getByRole("textbox", { name: "Draft" })).toBe(draft);
  act(() => useFleetStore.getState().auth.setUsername("renamed-owner"));
  expect(screen.getByRole("textbox", { name: "Draft" })).toHaveValue("Unsaved changes");
  expect(mocks.refresh).toHaveBeenCalledTimes(1);
});

it("refreshes again after logout and a new login", async () => {
  let finish!: (value: { permissions: string[] }) => void;
  mocks.refresh.mockResolvedValueOnce({ permissions: [] }).mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  render(
    <MemoryRouter initialEntries={["/edit"]}>
      <RestoredApp />
    </MemoryRouter>,
  );
  await screen.findByRole("textbox", { name: "Draft" });
  act(() => useFleetStore.getState().auth.logout());
  act(() => {
    const auth = useFleetStore.getState().auth;
    auth.setUsername("owner");
    auth.setSessionExpiry(new Date(Date.now() + 60_000));
    auth.setIsAuthenticated(true);
  });
  expect(screen.getByText("Loading permissions")).toBeInTheDocument();
  await act(async () => finish({ permissions: ["devicewrite:recover"] }));
  expect(await screen.findByRole("textbox", { name: "Draft" })).toBeInTheDocument();
  expect(mocks.refresh).toHaveBeenCalledTimes(2);
});

it("keeps protected content hidden after a transient failure and allows retry", async () => {
  mocks.refresh
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({ permissions: ["devicewrite:recover"] });
  render(
    <MemoryRouter initialEntries={["/settings/blocking-operations"]}>
      <RestoredApp />
    </MemoryRouter>,
  );
  fireEvent.click(await screen.findByRole("button", { name: "Retry permissions" }));
  expect(await screen.findByText("Recovery page")).toBeInTheDocument();
});

it("does not apply a late response after logout", async () => {
  let finish!: (value: { permissions: string[] }) => void;
  mocks.refresh.mockReturnValue(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  render(
    <MemoryRouter>
      <RestoredApp />
    </MemoryRouter>,
  );
  act(() => useFleetStore.getState().auth.logout());
  await act(async () => finish({ permissions: ["devicewrite:recover"] }));
  expect(useFleetStore.getState().auth.permissions).toEqual([]);
});

it("clears an expired session", async () => {
  mocks.refresh.mockRejectedValue(new ConnectError("expired", Code.Unauthenticated));
  render(
    <MemoryRouter>
      <RestoredApp />
    </MemoryRouter>,
  );
  await waitFor(() => expect(useFleetStore.getState().auth.isAuthenticated).toBe(false));
});
