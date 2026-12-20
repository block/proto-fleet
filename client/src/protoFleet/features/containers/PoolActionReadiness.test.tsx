import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import PoolActionReadiness from "./PoolActionReadiness";

const getState = vi.hoisted(() => vi.fn());
vi.mock("@/protoFleet/api/clients", () => ({ miningGroupsClient: { getState } }));
const ready = () => ({ supported: true, enabled: true, status: "idle", observedAt: timestampFromDate(new Date()) });
beforeEach(() => {
  getState.mockReset().mockResolvedValue(ready());
});

it("deduplicates containers and bounds concurrent checks for bulk selections", async () => {
  const complete: (() => void)[] = [];
  getState.mockImplementation(() => new Promise((resolve) => complete.push(() => resolve(ready()))));
  render(
    <PoolActionReadiness deviceIdentifiers={["a", "b", "a", "c", "d", "e"]} enabled onClose={vi.fn()}>
      {() => <p>Form</p>}
    </PoolActionReadiness>,
  );
  expect(getState).toHaveBeenCalledTimes(4);
  expect(screen.queryByText("Form")).not.toBeInTheDocument();
  await act(async () => complete.splice(0).forEach((done) => done()));
  expect(getState).toHaveBeenCalledTimes(5);
  await act(async () => complete.splice(0).forEach((done) => done()));
  expect(screen.getByText("Form")).toBeInTheDocument();
});

it.each([
  { supported: false },
  { enabled: false },
  { suspended: true },
  { status: "blocked" },
  { observedAt: undefined },
])("keeps the form closed for unavailable readiness %j", async (change) => {
  getState.mockResolvedValue({ ...ready(), ...change });
  render(
    <PoolActionReadiness deviceIdentifiers={["a"]} enabled onClose={vi.fn()}>
      {() => <p>Form</p>}
    </PoolActionReadiness>,
  );
  await screen.findByRole("alert");
  expect(screen.queryByText("Form")).not.toBeInTheDocument();
  getState.mockResolvedValue(ready());
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await screen.findByText("Form");
});

it("rechecks mode before review and rejects a changed controller", async () => {
  const submit = vi.fn();
  const failed = vi.fn();
  render(
    <PoolActionReadiness deviceIdentifiers={["a"]} enabled onClose={vi.fn()}>
      {(check) => <button onClick={() => void check().then(submit).catch(failed)}>Review</button>}
    </PoolActionReadiness>,
  );
  await screen.findByRole("button", { name: "Review" });
  getState.mockResolvedValue({ ...ready(), enabled: false });
  fireEvent.click(screen.getByRole("button", { name: "Review" }));
  await waitFor(() => expect(failed).toHaveBeenCalledOnce());
  expect(submit).not.toHaveBeenCalled();
  expect(getState).toHaveBeenCalledTimes(2);
});
