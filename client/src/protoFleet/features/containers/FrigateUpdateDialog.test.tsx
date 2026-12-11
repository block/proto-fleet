import { render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import userEvent from "@testing-library/user-event";
import type { UpdatableKind } from "./frigateUpdate";
import FrigateUpdateDialog from "./FrigateUpdateDialog";
import {
  FrigateInstallationType,
  FrigatePackageKind,
  FrigatePackageSchema,
  type GetSupportResponse,
  GetSupportResponseSchema,
  InstanceSupportSchema,
  ProtoOSBundleSource,
  ProtoOSJobState,
} from "@/protoFleet/api/generated/frigateupdate/v1/frigateupdate_pb";
import { STATUSES } from "@/shared/features/toaster";

const mocks = vi.hoisted(() => ({
  listPackages: vi.fn(),
  getSupport: vi.fn(),
  startUpdate: vi.fn(),
  saveUpdateToken: vi.fn(),
  pushToast: vi.fn(),
  permissions: [] as string[],
}));

vi.mock("@/protoFleet/api/useFrigatePackages", () => ({
  useFrigatePackages: () => ({ listPackages: mocks.listPackages }),
}));
vi.mock("@/protoFleet/api/useFrigateUpdates", () => ({
  useFrigateUpdateActions: () => ({
    getSupport: mocks.getSupport,
    startUpdate: mocks.startUpdate,
    saveUpdateToken: mocks.saveUpdateToken,
  }),
}));
vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  useHasPermission: (permission: string) => mocks.permissions.includes(permission),
}));
vi.mock("@/shared/features/toaster", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/shared/features/toaster")>()),
  pushToast: mocks.pushToast,
}));

const PACKAGE_A = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const PACKAGE_B = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";

const KEY_ID = `sha256:${"cd".repeat(32)}`;
const UNCHECKED = /Fleet did not verify this package's signature/;

const pkg = (id: string, version: string, releaseKeyId = KEY_ID) =>
  create(FrigatePackageSchema, {
    id,
    kind: FrigatePackageKind.CONTROLLER_SOFTWARE,
    version,
    architecture: "arm64",
    filename: `frigate_${version}_arm64.deb`,
    releaseKeyId,
    storedOnThisHost: true,
  });

const PROTO_OS_PACKAGE = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const protoOSPackage = () =>
  create(FrigatePackageSchema, {
    id: PROTO_OS_PACKAGE,
    kind: FrigatePackageKind.PROTO_OS,
    version: "0.6.2~internal.14",
    architecture: "all",
    filename: "proto-os_v0.6.2-internal.14_all.deb",
    releaseKeyId: KEY_ID,
    storedOnThisHost: true,
  });

const readyInstance = (instanceId: string, overrides: Record<string, unknown> = {}) =>
  create(InstanceSupportSchema, {
    instanceId,
    runningVersion: "1.3.0",
    architecture: "arm64",
    installationType: FrigateInstallationType.DEBIAN_PACKAGE,
    helperAvailable: true,
    selfCoordinationSupported: true,
    remoteTriggerAllowed: true,
    etcdMembersTotal: 3,
    etcdMembersHealthy: 3,
    ...overrides,
  });

const eligible = (): GetSupportResponse =>
  create(GetSupportResponseSchema, {
    eligible: true,
    instances: [readyInstance("frigate-a"), readyInstance("frigate-b")],
  });

const container = { deviceIdentifier: "ct1/board", name: "Container 1" };

const renderDialog = (kind: UpdatableKind = FrigatePackageKind.CONTROLLER_SOFTWARE) => {
  const onClose = vi.fn();
  const onStarted = vi.fn();
  render(<FrigateUpdateDialog container={container} kind={kind} onClose={onClose} onStarted={onStarted} />);
  return { onClose, onStarted };
};

const choosePackage = async (user: ReturnType<typeof userEvent.setup>, version: string) => {
  await user.click(await screen.findByRole("button", { name: "Package" }));
  await user.click(await screen.findByRole("option", { name: new RegExp(version) }));
};

const startButton = () => screen.getByRole("button", { name: "Start update" });

beforeEach(() => {
  vi.clearAllMocks();
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(20, 20, 240, 40));
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      observe = vi.fn();
      disconnect = vi.fn();
    },
  );
  mocks.listPackages.mockResolvedValue([pkg(PACKAGE_A, "1.4.0"), pkg(PACKAGE_B, "1.3.5")]);
  mocks.getSupport.mockImplementation(async () => eligible());
  mocks.startUpdate.mockResolvedValue({ jobId: "job-1" });
  mocks.saveUpdateToken.mockResolvedValue(true);
  mocks.permissions = ["miner:pair"];
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("FrigateUpdateDialog", () => {
  it("states plainly that both controllers stop mining control briefly and together", async () => {
    renderDialog();
    expect(screen.getByTestId("frigate-update-disruption")).toHaveTextContent(
      "Both controllers stop mining control together, briefly.",
    );
  });

  it("shows each controller's readiness", async () => {
    renderDialog();

    const controllers = await screen.findByRole("list", { name: "Controllers" });
    expect(within(controllers).getAllByRole("listitem")).toHaveLength(2);
    expect(within(controllers).getByText("frigate-a")).toBeInTheDocument();
    expect(within(controllers).getAllByText("Version 1.3.0, arm64")).toHaveLength(2);
    expect(within(controllers).getAllByText("Ready")).toHaveLength(2);
  });

  it("explains a disabled remote trigger as an action, with the code, and keeps starting disabled", async () => {
    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "UPDATE_REMOTE_TRIGGER_DISABLED",
        ineligibleReason: "remote trigger is disabled",
        instances: [readyInstance("frigate-a"), readyInstance("frigate-b", { remoteTriggerAllowed: false })],
      }),
    );
    const user = userEvent.setup();
    renderDialog();
    await choosePackage(user, "1.4.0");

    const callout = await screen.findByTestId("frigate-update-ineligible");
    expect(callout).toHaveTextContent("set update.allow_remote_trigger to true");
    expect(callout).toHaveTextContent("Code: UPDATE_REMOTE_TRIGGER_DISABLED");
    const rows = within(screen.getByRole("list", { name: "Controllers" })).getAllByRole("listitem");
    expect(rows[1]).toHaveTextContent("update.allow_remote_trigger");
    expect(rows[0]).toHaveTextContent("Ready");
    expect(startButton()).toBeDisabled();
  });

  it("names the controller whose ProtoOS install blocks a controller software update", async () => {
    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "FLEET_UPDATE_IN_PROGRESS",
        ineligibleReason: "controller frigate-b is already installing ProtoOS update job-0",
        instances: [
          readyInstance("frigate-a"),
          readyInstance("frigate-b", {
            protoOs: { job: { jobId: "job-0", state: ProtoOSJobState.PROTO_OS_JOB_STATE_QUEUED } },
          }),
        ],
      }),
    );
    renderDialog();

    const callout = await screen.findByTestId("frigate-update-ineligible");
    expect(callout).toHaveTextContent("Another update is already in progress for this container.");
    const rows = within(screen.getByRole("list", { name: "Controllers" })).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("Ready");
    expect(rows[1]).toHaveTextContent(
      "A ProtoOS update is running on this controller. Wait for it to finish, then check again.",
    );
    expect(rows[1]).not.toHaveTextContent("Ready");
    expect(startButton()).toBeDisabled();
  });

  it("explains an unsupported helper and an unknown code with the server's reason", async () => {
    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "UPDATE_HELPER_UNAVAILABLE",
        instances: [readyInstance("frigate-a", { helperAvailable: false }), readyInstance("frigate-b")],
      }),
    );
    renderDialog();
    expect(await screen.findByTestId("frigate-update-ineligible")).toHaveTextContent("update helper is not available");

    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "FLEET_NEW_REASON",
        ineligibleReason: "The pair is in a state Fleet doesn't know.",
        instances: [],
      }),
    );
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Check again" }));
    const callout = await screen.findByText("The pair is in a state Fleet doesn't know.");
    expect(callout).toBeInTheDocument();
    expect(screen.getByText("Code: FLEET_NEW_REASON")).toBeInTheDocument();
  });

  it("keeps the server's detail alongside the text for a known code", async () => {
    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "FLEET_INSUFFICIENT_SPACE",
        ineligibleReason: "controller frigate-b has 100 bytes free for staging; the package needs 200",
        instances: [readyInstance("frigate-a"), readyInstance("frigate-b")],
      }),
    );
    renderDialog();
    const callout = await screen.findByTestId("frigate-update-ineligible");
    expect(callout).toHaveTextContent("A controller doesn't have enough free disk space for the package.");
    expect(callout).toHaveTextContent("controller frigate-b has 100 bytes free for staging; the package needs 200");
    expect(callout).toHaveTextContent("Code: FLEET_INSUFFICIENT_SPACE");
  });

  it("falls back to a generic message when the server gives no reason", async () => {
    mocks.getSupport.mockResolvedValue(create(GetSupportResponseSchema, { eligible: false, instances: [] }));
    renderDialog();
    expect(await screen.findByTestId("frigate-update-ineligible")).toHaveTextContent(
      "This container can't be updated right now.",
    );
  });

  it("shows a support check failure with a way to try again", async () => {
    // The reason Fleet gives for a container behind a Fleet Node that is too old.
    const reason =
      "The Fleet Node that manages this container does not support controller software updates. Upgrade the Fleet Node, then try again.";
    mocks.getSupport.mockRejectedValueOnce(new ConnectError(reason, Code.FailedPrecondition));
    const user = userEvent.setup();
    renderDialog();

    expect(await screen.findByTestId("frigate-update-support-error")).toHaveTextContent(reason);
    await user.click(screen.getByRole("button", { name: "Check again" }));
    expect(await screen.findByRole("list", { name: "Controllers" })).toBeInTheDocument();
  });

  it("reads support again for the chosen package", async () => {
    const user = userEvent.setup();
    renderDialog();
    await screen.findByRole("list", { name: "Controllers" });
    expect(mocks.getSupport.mock.calls[0].slice(0, 2)).toEqual(["ct1/board", undefined]);

    await choosePackage(user, "1.4.0");

    await waitFor(() => expect(mocks.getSupport.mock.lastCall?.slice(0, 2)).toEqual(["ct1/board", PACKAGE_A]));
  });

  it("points to Settings when there are no packages", async () => {
    mocks.listPackages.mockResolvedValue([]);
    renderDialog();
    expect(await screen.findByText(/No controller software package is uploaded/)).toBeInTheDocument();
    expect(startButton()).toBeDisabled();
  });

  it("offers only packages stored on this Fleet host and says why others are missing", async () => {
    mocks.listPackages.mockResolvedValue([
      { ...pkg(PACKAGE_B, "1.5.0"), storedOnThisHost: false },
      pkg(PACKAGE_A, "1.4.0"),
    ]);
    renderDialog();
    expect(await screen.findByText(/1 package is stored on another Fleet host/)).toBeInTheDocument();
    // The one usable package is preselected; the other is never offered.
    await waitFor(() => expect(mocks.getSupport.mock.lastCall?.[1]).toBe(PACKAGE_A));
    expect(screen.queryByText(/1\.5\.0/)).not.toBeInTheDocument();
  });

  it("does not claim nothing was uploaded when every package is on another host", async () => {
    mocks.listPackages.mockResolvedValue([{ ...pkg(PACKAGE_B, "1.5.0"), storedOnThisHost: false }]);
    renderDialog();
    expect(await screen.findByText(/stored on another Fleet host/)).toBeInTheDocument();
    expect(screen.queryByText(/No controller software package is uploaded/)).not.toBeInTheDocument();
    expect(startButton()).toBeDisabled();
  });

  it("preselects the only package", async () => {
    mocks.listPackages.mockResolvedValue([pkg(PACKAGE_A, "1.4.0")]);
    renderDialog();
    await waitFor(() => expect(mocks.getSupport.mock.lastCall?.[1]).toBe(PACKAGE_A));
    await waitFor(() => expect(startButton()).toBeEnabled());
  });

  it("says when Fleet did not verify the chosen package's signature, and still lets it start", async () => {
    mocks.listPackages.mockResolvedValue([pkg(PACKAGE_A, "1.4.0", ""), pkg(PACKAGE_B, "1.3.5")]);
    const user = userEvent.setup();
    renderDialog();
    await screen.findByRole("list", { name: "Controllers" });
    expect(screen.queryByText(UNCHECKED)).not.toBeInTheDocument();

    await choosePackage(user, "1.4.0");
    expect(await screen.findByText(UNCHECKED)).toBeInTheDocument();
    await waitFor(() => expect(startButton()).toBeEnabled());

    await choosePackage(user, "1.3.5");
    await waitFor(() => expect(screen.queryByText(UNCHECKED)).not.toBeInTheDocument());
  });

  it("will not start without a package", async () => {
    renderDialog();
    await screen.findByRole("list", { name: "Controllers" });
    expect(startButton()).toBeDisabled();
  });

  it("starts the update with an idempotency key, reports it, and closes", async () => {
    const user = userEvent.setup();
    const { onClose, onStarted } = renderDialog();
    await choosePackage(user, "1.4.0");
    await waitFor(() => expect(startButton()).toBeEnabled());

    await user.click(startButton());

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(mocks.startUpdate).toHaveBeenCalledWith({
      deviceIdentifier: "ct1/board",
      packageId: PACKAGE_A,
      idempotencyKey: expect.stringMatching(/^[0-9a-f-]{36}$/),
    });
    expect(onStarted).toHaveBeenCalledWith({ jobId: "job-1" });
    expect(mocks.pushToast).toHaveBeenCalledWith({
      message: "Container 1: controller software update started.",
      status: STATUSES.success,
    });
  });

  it("reuses the idempotency key when the same update is resubmitted after a failure", async () => {
    mocks.startUpdate
      .mockRejectedValueOnce(new ConnectError("deadline exceeded", Code.DeadlineExceeded))
      .mockResolvedValueOnce({ jobId: "job-1" });
    const user = userEvent.setup();
    const { onClose } = renderDialog();
    await choosePackage(user, "1.4.0");
    await waitFor(() => expect(startButton()).toBeEnabled());

    await user.click(startButton());
    expect(await screen.findByRole("alert")).toHaveTextContent("deadline exceeded");
    expect(onClose).not.toHaveBeenCalled();
    await user.click(startButton());

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    const [first, second] = mocks.startUpdate.mock.calls;
    expect(second[0].idempotencyKey).toBe(first[0].idempotencyKey);
  });

  it("uses a new key when the operator picks a different package", async () => {
    mocks.startUpdate.mockRejectedValue(new ConnectError("unavailable", Code.Unavailable));
    const user = userEvent.setup();
    renderDialog();
    await choosePackage(user, "1.4.0");
    await waitFor(() => expect(startButton()).toBeEnabled());
    await user.click(startButton());
    await screen.findByRole("alert");

    await choosePackage(user, "1.3.5");
    await waitFor(() => expect(startButton()).toBeEnabled());
    await user.click(startButton());
    await waitFor(() => expect(mocks.startUpdate).toHaveBeenCalledTimes(2));

    const [first, second] = mocks.startUpdate.mock.calls;
    expect(second[0].packageId).toBe(PACKAGE_B);
    expect(second[0].idempotencyKey).not.toBe(first[0].idempotencyKey);
  });

  it("does not offer a ProtoOS package for a controller software update", async () => {
    mocks.listPackages.mockResolvedValue([pkg(PACKAGE_A, "1.4.0"), protoOSPackage()]);
    const user = userEvent.setup();
    renderDialog();

    await user.click(await screen.findByRole("button", { name: "Package" }));
    expect(screen.getByRole("option", { name: /1\.4\.0/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /0\.6\.2/ })).not.toBeInTheDocument();
  });
});

describe("FrigateUpdateDialog for ProtoOS", () => {
  const protoOSInstance = (instanceId: string, overrides: Record<string, unknown> = {}) =>
    create(InstanceSupportSchema, {
      instanceId,
      runningVersion: "1.3.0",
      remoteTriggerAllowed: true,
      protoOs: {
        selfSupported: true,
        servedSource: ProtoOSBundleSource.PROTO_OS_BUNDLE_SOURCE_PACKAGE,
        servedReleaseTag: "v0.6.1",
      },
      ...overrides,
    });

  beforeEach(() => {
    mocks.listPackages.mockResolvedValue([pkg(PACKAGE_A, "1.4.0"), protoOSPackage()]);
    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: true,
        instances: [protoOSInstance("frigate-a"), protoOSInstance("frigate-b")],
      }),
    );
  });

  it("names ProtoOS and says that the controllers keep running and a committed install can't be cancelled", async () => {
    renderDialog(FrigatePackageKind.PROTO_OS);

    expect(screen.getByRole("dialog", { name: "Update ProtoOS: Container 1" })).toBeInTheDocument();
    const warning = screen.getByTestId("frigate-update-disruption");
    expect(warning).toHaveTextContent("The controllers and mining keep running during the update.");
    expect(warning).toHaveTextContent(
      "Each controller installs the package as soon as it has its copy, so you can't stop the update after it starts.",
    );
    expect(warning).not.toHaveTextContent("stop mining control");
  });

  it("offers only ProtoOS packages and checks the controllers against the chosen one", async () => {
    renderDialog(FrigatePackageKind.PROTO_OS);

    // The only ProtoOS package is preselected; the controller software package is never offered.
    await waitFor(() => expect(mocks.getSupport.mock.lastCall?.slice(0, 2)).toEqual(["ct1/board", PROTO_OS_PACKAGE]));
    expect(screen.queryByText(/1\.4\.0/)).not.toBeInTheDocument();
  });

  it("shows the ProtoOS each controller serves, without the controller software checks", async () => {
    renderDialog(FrigatePackageKind.PROTO_OS);

    const controllers = await screen.findByRole("list", { name: "Controllers" });
    expect(within(controllers).getAllByText("ProtoOS v0.6.1")).toHaveLength(2);
    expect(within(controllers).getAllByText("Ready")).toHaveLength(2);
    expect(within(controllers).queryByText(/update helper/)).not.toBeInTheDocument();
  });

  it("shows the server's reason for a ProtoOS refusal, with the code, and keeps starting disabled", async () => {
    const reason =
      "controller frigate-b does not accept ProtoOS packages from Fleet: the root update helper can't install the proto-os package";
    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "FLEET_PROTOOS_UNSUPPORTED",
        ineligibleReason: reason,
        instances: [
          protoOSInstance("frigate-a"),
          protoOSInstance("frigate-b", {
            protoOs: {
              selfSupported: false,
              supportMessage: "the root update helper can't install the proto-os package",
            },
          }),
        ],
      }),
    );
    renderDialog(FrigatePackageKind.PROTO_OS);

    const callout = await screen.findByTestId("frigate-update-ineligible");
    expect(callout).toHaveTextContent(reason);
    expect(callout).toHaveTextContent("Code: FLEET_PROTOOS_UNSUPPORTED");
    expect(callout).not.toHaveTextContent("Update its controller software");
    const rows = within(screen.getByRole("list", { name: "Controllers" })).getAllByRole("listitem");
    expect(rows[1]).toHaveTextContent("A controller doesn't accept ProtoOS updates from Fleet.");
    expect(rows[1]).toHaveTextContent("the root update helper can't install the proto-os package");
    expect(rows[1]).not.toHaveTextContent("Update its controller software");
    expect(startButton()).toBeDisabled();
  });

  it("keeps the server's advice to update a controller that gives no reason for a ProtoOS refusal", async () => {
    const reason =
      "controller frigate-b does not accept ProtoOS packages from Fleet; update its controller software first";
    mocks.getSupport.mockResolvedValue(
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "FLEET_PROTOOS_UNSUPPORTED",
        ineligibleReason: reason,
        instances: [protoOSInstance("frigate-a"), protoOSInstance("frigate-b", { protoOs: { selfSupported: false } })],
      }),
    );
    renderDialog(FrigatePackageKind.PROTO_OS);

    expect(await screen.findByTestId("frigate-update-ineligible")).toHaveTextContent(reason);
    const rows = within(screen.getByRole("list", { name: "Controllers" })).getAllByRole("listitem");
    expect(rows[1]).toHaveTextContent(
      "A controller doesn't accept ProtoOS updates from Fleet. Update its controller software first.",
    );
    expect(startButton()).toBeDisabled();
  });

  it("shows no verdict until a ProtoOS package is chosen, because the verdict without one is for controller software", async () => {
    const second = { ...protoOSPackage(), id: PACKAGE_B, version: "0.6.1" };
    mocks.listPackages.mockResolvedValue([protoOSPackage(), second]);
    mocks.getSupport.mockImplementation(async (_device: string, packageId?: string) =>
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: packageId ? "FLEET_PROTOOS_REPOSITORY_UNTRUSTED" : "UPDATE_HELPER_UNAVAILABLE",
        instances: [protoOSInstance("frigate-a")],
      }),
    );
    const user = userEvent.setup();
    renderDialog(FrigatePackageKind.PROTO_OS);

    expect(await screen.findByRole("list", { name: "Controllers" })).toBeInTheDocument();
    expect(screen.queryByTestId("frigate-update-ineligible")).not.toBeInTheDocument();

    await choosePackage(user, "0.6.1");

    expect(await screen.findByTestId("frigate-update-ineligible")).toHaveTextContent(
      "A controller doesn't accept ProtoOS releases from the repository of this package.",
    );
  });

  it("says when no ProtoOS package is uploaded", async () => {
    mocks.listPackages.mockResolvedValue([pkg(PACKAGE_A, "1.4.0")]);
    renderDialog(FrigatePackageKind.PROTO_OS);
    expect(await screen.findByText(/No ProtoOS package is uploaded/)).toBeInTheDocument();
    expect(startButton()).toBeDisabled();
  });

  it("starts a full ProtoOS update, never a package check only, and reports it", async () => {
    const user = userEvent.setup();
    const { onClose, onStarted } = renderDialog(FrigatePackageKind.PROTO_OS);
    await waitFor(() => expect(startButton()).toBeEnabled());

    await user.click(startButton());

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(mocks.startUpdate).toHaveBeenCalledWith({
      deviceIdentifier: "ct1/board",
      packageId: PROTO_OS_PACKAGE,
      idempotencyKey: expect.stringMatching(/^[0-9a-f-]{36}$/),
    });
    expect(onStarted).toHaveBeenCalledWith({ jobId: "job-1" });
    expect(mocks.pushToast).toHaveBeenCalledWith({
      message: "Container 1: ProtoOS update started.",
      status: STATUSES.success,
    });
  });

  describe("update token", () => {
    const TOKEN = "update-token-1";
    const tokenMissing = () =>
      create(GetSupportResponseSchema, {
        eligible: false,
        ineligibleCode: "UPDATE_UNAUTHENTICATED",
        ineligibleReason:
          "controller frigate-a does not accept ProtoOS packages from Fleet: proto-os updates from a direct MDK caller need the update token as a bearer credential",
        instances: [
          protoOSInstance("frigate-a", { protoOs: { selfSupported: false } }),
          protoOSInstance("frigate-b", { protoOs: { selfSupported: false } }),
        ],
      });
    const tokenField = () => screen.getByLabelText("Update token");
    const saveButton = () => screen.getByRole("button", { name: "Save token" });

    it("says that the controllers need their update token and offers one field to save it", async () => {
      mocks.getSupport.mockResolvedValue(tokenMissing());
      renderDialog(FrigatePackageKind.PROTO_OS);

      expect(await screen.findByTestId("frigate-update-ineligible")).toHaveTextContent(
        "Fleet doesn't have the update token of the controllers, so they refuse ProtoOS updates.",
      );
      expect(tokenField()).toHaveAttribute("type", "password");
      expect(screen.getAllByLabelText("Update token")).toHaveLength(1);
      expect(saveButton()).toBeDisabled();
      expect(startButton()).toBeDisabled();
    });

    it("saves the token with re-authentication, reads support again and leaves no token on the page", async () => {
      let saved = false;
      mocks.saveUpdateToken.mockImplementation(async () => {
        saved = true;
        return true;
      });
      mocks.getSupport.mockImplementation(async () =>
        saved
          ? create(GetSupportResponseSchema, {
              eligible: true,
              instances: [protoOSInstance("frigate-a"), protoOSInstance("frigate-b")],
            })
          : tokenMissing(),
      );
      const user = userEvent.setup();
      renderDialog(FrigatePackageKind.PROTO_OS);
      await screen.findByTestId("update-token-form");
      const reads = mocks.getSupport.mock.calls.length;

      await user.type(tokenField(), TOKEN);
      await user.click(saveButton());

      await waitFor(() => expect(startButton()).toBeEnabled());
      expect(mocks.saveUpdateToken).toHaveBeenCalledWith("ct1/board", TOKEN);
      expect(mocks.getSupport.mock.calls.length).toBeGreaterThan(reads);
      expect(mocks.pushToast).toHaveBeenCalledWith({
        message: "Container 1: update token saved.",
        status: STATUSES.success,
      });
      expect(screen.queryByTestId("update-token-form")).not.toBeInTheDocument();
      expect(document.body.innerHTML).not.toContain(TOKEN);
    });

    it("says when the controllers still refuse after a save, with the field empty", async () => {
      mocks.getSupport.mockResolvedValue(tokenMissing());
      const user = userEvent.setup();
      renderDialog(FrigatePackageKind.PROTO_OS);
      await screen.findByTestId("update-token-form");

      await user.type(tokenField(), TOKEN);
      await user.click(saveButton());

      expect(await screen.findByText(/The controllers didn't accept the saved token/)).toBeInTheDocument();
      expect(tokenField()).toHaveValue("");
      expect(document.body.innerHTML).not.toContain(TOKEN);
    });

    it("says when Fleet couldn't save the token, and clears the field", async () => {
      mocks.getSupport.mockResolvedValue(tokenMissing());
      mocks.saveUpdateToken.mockResolvedValue(false);
      const user = userEvent.setup();
      renderDialog(FrigatePackageKind.PROTO_OS);
      await screen.findByTestId("update-token-form");

      await user.type(tokenField(), TOKEN);
      await user.click(saveButton());

      expect(await screen.findByText(/Fleet couldn't save the update token/)).toBeInTheDocument();
      expect(tokenField()).toHaveValue("");
      expect(document.body.innerHTML).not.toContain(TOKEN);
    });

    it("tells an operator without permission to pair miners who can save the token, with no field", async () => {
      mocks.getSupport.mockResolvedValue(tokenMissing());
      mocks.permissions = [];
      renderDialog(FrigatePackageKind.PROTO_OS);

      expect(await screen.findByTestId("update-token-no-permission")).toHaveTextContent(
        "You can't save the update token, because you don't have permission to pair miners.",
      );
      expect(screen.queryByLabelText("Update token")).not.toBeInTheDocument();
    });

    it("says the same when the server refuses the save for lack of permission", async () => {
      mocks.getSupport.mockResolvedValue(tokenMissing());
      mocks.saveUpdateToken.mockRejectedValue(new ConnectError("permission denied", Code.PermissionDenied));
      const user = userEvent.setup();
      renderDialog(FrigatePackageKind.PROTO_OS);
      await screen.findByTestId("update-token-form");

      await user.type(tokenField(), TOKEN);
      await user.click(saveButton());

      expect(await screen.findByRole("alert")).toHaveTextContent(
        "You can't save the update token, because you don't have permission to pair miners.",
      );
    });

    it("says that the controllers have no update token and points to the docs, with no field", async () => {
      mocks.getSupport.mockResolvedValue(
        create(GetSupportResponseSchema, {
          eligible: false,
          ineligibleCode: "UPDATE_AUTH_NOT_CONFIGURED",
          ineligibleReason: "controller frigate-a does not accept ProtoOS packages from Fleet",
          instances: [protoOSInstance("frigate-a", { protoOs: { selfSupported: false } })],
        }),
      );
      renderDialog(FrigatePackageKind.PROTO_OS);

      expect(await screen.findByTestId("frigate-update-ineligible")).toHaveTextContent(
        "The controllers have no update token, so they refuse ProtoOS updates from Fleet.",
      );
      expect(screen.getByRole("link", { name: "How to give the controllers an update token" })).toHaveAttribute(
        "href",
        expect.stringContaining("frigate-server-updates.md#protoos-packages"),
      );
      expect(screen.queryByLabelText("Update token")).not.toBeInTheDocument();
    });
  });
});
