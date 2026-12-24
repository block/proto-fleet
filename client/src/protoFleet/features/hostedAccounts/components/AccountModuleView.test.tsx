import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";

import AccountWorkspace from "../AccountWorkspace";
import { HostedAccountsContext } from "../HostedAccountsContext";

vi.mock("@/protoFleet/constants/polling", () => ({ POLL_INTERVAL_MS: 50 }));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const now = () => new Date().toISOString();

const moduleView = (canChangePools: boolean) => ({
  module: {
    asset: {
      kind: "MINING_ASSET_KIND_MODULE",
      id: "7",
      name: "Allocated module",
      available: true,
      state: "active",
      hashrateHs: 60e12,
      observedAt: now(),
      canChangePools,
    },
    tankPosition: 2,
    modulePosition: 4,
    slots: [
      {
        position: 1,
        occupancy: "occupied",
        board: {
          hashboardId: "11",
          macAddress: "aa:bb:cc:00:00:01",
          serial: "HB-1",
          state: "active",
          hashrateHs: 30e12,
          temperatureC: 61,
          powerW: 1000,
          observedAt: now(),
        },
      },
      { position: 2, occupancy: "empty" },
      { position: 3, occupancy: "unknown" },
    ],
    psu: { serial: "PSU-1", inputPowerW: 3100, electricalObservedAt: now() },
  },
});

const Location = () => <span data-testid="location">{useLocation().pathname}</span>;

const renderModule = (respond: (method: string) => Response | undefined) => {
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 100, 40));
  vi.stubGlobal(
    "matchMedia",
    vi.fn(() => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() })),
  );
  const calls: { method: string; account: string | null; body: Record<string, unknown> }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: Parameters<typeof fetch>[0], init?: Parameters<typeof fetch>[1]) => {
      const method = String(input).split("/").slice(-1)[0];
      const body = init?.body ? JSON.parse(new TextDecoder().decode(init.body as Uint8Array)) : {};
      calls.push({ method, account: new Headers(init?.headers).get("X-Fleet-Account-ID"), body });
      const response = respond(method);
      if (response) return response;
      const data =
        method === "GetAccount"
          ? { account: { accountId: "client", name: "Customer", depth: 1, effectiveCapabilities: "5" } }
          : {};
      return new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } });
    }),
  );
  render(
    <MemoryRouter initialEntries={["/accounts/client/assets/module/7"]}>
      <Location />
      <HostedAccountsContext.Provider
        value={{
          accounts: [],
          hostAccess: false,
          reportingAccess: false,
          loading: false,
          error: null,
          refresh: vi.fn(),
        }}
      >
        <Routes>
          <Route path="/accounts/:accountId/assets/:kind/:assetId" element={<AccountWorkspace />} />
          <Route path="/accounts/:accountId/:section?" element={<p>Assets list</p>} />
        </Routes>
      </HostedAccountsContext.Provider>
    </MemoryRouter>,
  );
  return calls;
};

const json = (data: unknown) => new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } });

describe("account module view", () => {
  it("opens a held module in the read-only ProtoOS module view", async () => {
    const user = userEvent.setup();
    const calls = renderModule((method) => (method === "GetAccountModuleView" ? json(moduleView(true)) : undefined));

    expect(await screen.findByRole("dialog", { name: "Modules" }, { timeout: 5000 })).toBeInTheDocument();
    expect(calls.find((call) => call.method === "GetAccountModuleView")).toMatchObject({
      account: "client",
      body: { accountId: "client", moduleId: "7" },
    });
    expect(screen.getByText("Board data is unavailable")).toBeInTheDocument();
    expect(screen.getByText("No hashboard detected in this slot")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "T2-P4" }));
    await user.click(await screen.findByRole("button", { name: "T2-P4", pressed: true }));
    expect(screen.getByTestId("location")).toHaveTextContent("/accounts/client/assets/module/7");
    // The view reads only Fleet; it never calls the device.
    expect(calls.some((call) => call.method.startsWith("api-proxy") || call.method === "info")).toBe(false);

    await user.click(screen.getByRole("button", { name: "Edit pool" }));
    // ConfigurationSelector first confirms the actor.
    expect(await screen.findByLabelText("Password")).toBeInTheDocument();
  });

  it("hides the pool action when the account cannot change pools", async () => {
    renderModule((method) => (method === "GetAccountModuleView" ? json(moduleView(false)) : undefined));
    expect(await screen.findByRole("dialog", { name: "Modules" }, { timeout: 5000 })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit pool" })).not.toBeInTheDocument();
  });

  it("keeps host recovery evidence out of the shared hashboard view", async () => {
    const calls = renderModule((method) => (method === "GetAccountModuleView" ? json(moduleView(false)) : undefined));
    const board = await screen.findByRole("article", { name: "Board 1" });
    await userEvent.click(within(board).getByRole("button", { name: "View" }));
    const dialog = await screen.findByRole("dialog", { name: "Hashboards" });
    expect(within(dialog).queryByRole("button", { name: "View evidence" })).not.toBeInTheDocument();
    expect(calls.some(({ method }) => method.endsWith("BoardRecoveryEvidence"))).toBe(false);
  });

  it("reports a module that the account does not hold", async () => {
    renderModule((method) =>
      method === "GetAccountModuleView"
        ? new Response(JSON.stringify({ code: "not_found", message: "module unavailable in selected account" }), {
            status: 404,
            headers: { "Content-Type": "application/json" },
          })
        : undefined,
    );
    await waitFor(() => expect(screen.getByText(/module unavailable in selected account/)).toBeInTheDocument());
    expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument();
  });
});

it.each([
  ["not_found", 404, false],
  ["unavailable", 503, true],
] as const)("revalidates an open module after %s", async (code, status, retained) => {
  let failed = false;
  renderModule((method) =>
    method === "GetAccountModuleView"
      ? failed
        ? new Response(JSON.stringify({ code, message: "Module refresh failed" }), {
            status,
            headers: { "Content-Type": "application/json" },
          })
        : json(moduleView(true))
      : undefined,
  );
  expect(await screen.findByRole("dialog", { name: "Modules" }, { timeout: 5000 })).toBeInTheDocument();
  failed = true;
  await screen.findByText(/Module refresh failed/);
  expect(!!screen.queryByRole("dialog", { name: "Modules" })).toBe(retained);
  expect(!!screen.queryByRole("button", { name: "Edit pool" })).toBe(retained);
  if (retained)
    expect(
      within(screen.getByRole("dialog", { name: "Modules" })).getByText("Could not refresh module"),
    ).toBeInTheDocument();
});

it("reviews and confirms the exact module assignment in the selected account", async () => {
  const user = userEvent.setup();
  const configuration = {
    configurationId: "config-1",
    name: "Available pool",
    version: "1",
    pools: [{ slotId: "slot-1", url: "stratum+tcp://pool.example:3333", username: "payout" }],
  };
  const calls = renderModule((method) => {
    if (method === "GetAccountModuleView") return json(moduleView(true));
    if (method === "ListConfigurations") return json({ configurations: [configuration] });
    if (method === "ReviewAssignment")
      return json({ reviewId: "review-1", configuration, affectedMiners: "0", affectedHashboards: "3" });
    if (method === "ConfirmReview") return json({ configuration });
    return undefined;
  });
  await user.click(await screen.findByRole("button", { name: "Edit pool" }));
  await user.type(screen.getByLabelText("Username"), "pool-operator");
  await user.type(screen.getByLabelText("Password"), "actor-password");
  await user.click(screen.getByRole("button", { name: "Continue" }));
  await user.click(await screen.findByRole("radio", { name: "Available pool" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "Assign" })).toBeEnabled());
  await user.click(screen.getByRole("button", { name: "Assign" }));
  await waitFor(() => expect(calls.find((call) => call.method === "ConfirmReview")).toBeDefined());
  expect(calls.find((call) => call.method === "ReviewAssignment")).toMatchObject({
    account: "client",
    body: { accountId: "client", boards: { moduleIds: ["7"] } },
  });
  expect(calls.find((call) => call.method === "ReviewAssignment")!.body.boards).toEqual({ moduleIds: ["7"] });
  expect(calls.find((call) => call.method === "ConfirmReview")).toMatchObject({
    account: "client",
    body: { accountId: "client", reviewId: "review-1", password: "actor-password" },
  });
});
