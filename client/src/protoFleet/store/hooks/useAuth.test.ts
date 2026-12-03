import { beforeEach, describe, expect, it } from "vitest";

import { captureSession } from "./useAuth";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const setAuth = (auth: { username?: string; sessionGeneration?: number; isAuthenticated?: boolean }) =>
  useFleetStore.setState((state) => {
    Object.assign(state.auth, auth);
  });

describe("captureSession", () => {
  beforeEach(() => setAuth({ username: "operator", sessionGeneration: 7, isAuthenticated: true }));

  it("is current while the session does not change", () => {
    const isCurrent = captureSession();
    expect(isCurrent()).toBe(true);
    setAuth({ username: "operator", sessionGeneration: 7, isAuthenticated: true });
    expect(isCurrent()).toBe(true);
  });

  it.each([
    ["a new login", { sessionGeneration: 8 }],
    ["a different user name", { username: "admin" }],
    ["a different authentication state", { isAuthenticated: false }],
  ])("is not current after %s", (_name, change) => {
    const isCurrent = captureSession();
    setAuth(change);
    expect(isCurrent()).toBe(false);
  });

  it("is not current after logout", () => {
    const isCurrent = captureSession();
    useFleetStore.getState().auth.logout();
    expect(isCurrent()).toBe(false);
  });

  it("records the session of each call", () => {
    const first = captureSession();
    setAuth({ sessionGeneration: 8 });
    const second = captureSession();
    expect(first()).toBe(false);
    expect(second()).toBe(true);
  });

  it("is current again when the store has the recorded session again", () => {
    const isCurrent = captureSession();
    setAuth({ username: "admin" });
    setAuth({ username: "operator" });
    expect(isCurrent()).toBe(true);
  });
});
