import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import MinerReparentPicker from "./MinerReparentPicker";
import { PerDeviceBuildingConflictReason } from "@/protoFleet/api/generated/buildings/v1/buildings_pb";
import { PairingStatus } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";

// Building-reparent flow only. The two-step force-clear confirm is the
// part with branching logic: the server enumerates per-device conflicts,
// the client opens the "Move miners between buildings?" dialog ONLY when
// every conflict is clearable, and Continue re-dispatches with
// force_clear_conflicting_rack_membership=true. A mixed response (a
// non-clearable DEVICE_NOT_FOUND) must surface an error toast and never
// open the dialog or retry.

const {
  mockAssignDevicesToSite,
  mockAssignDevicesToBuilding,
  mockAssignDevicesToRack,
  mockGetDeviceSet,
  mockListRacks,
  mockListMinerStateSnapshots,
  mockPushToast,
  mockUpdateToast,
} = vi.hoisted(() => ({
  mockAssignDevicesToSite: vi.fn(),
  mockAssignDevicesToBuilding: vi.fn(),
  mockAssignDevicesToRack: vi.fn(),
  mockGetDeviceSet: vi.fn(),
  mockListRacks: vi.fn(),
  mockListMinerStateSnapshots: vi.fn(),
  mockPushToast: vi.fn(() => 1),
  mockUpdateToast: vi.fn(),
}));

vi.mock("@/protoFleet/api/buildings", () => ({
  useBuildings: () => ({ assignDevicesToBuilding: mockAssignDevicesToBuilding }),
}));
vi.mock("@/protoFleet/api/sites", () => ({
  useSites: () => ({ assignDevicesToSite: mockAssignDevicesToSite }),
}));
vi.mock("@/protoFleet/api/useDeviceSets", () => ({
  useDeviceSets: () => ({
    assignDevicesToRack: mockAssignDevicesToRack,
    getDeviceSet: mockGetDeviceSet,
    listRacks: mockListRacks,
  }),
}));
vi.mock("@/protoFleet/api/clients", () => ({
  fleetManagementClient: { listMinerStateSnapshots: mockListMinerStateSnapshots },
  buildingsClient: {},
}));
vi.mock("@/shared/features/toaster", () => ({
  pushToast: mockPushToast,
  removeToast: vi.fn(),
  updateToast: mockUpdateToast,
  STATUSES: { success: "success", error: "error", loading: "loading", queued: "queued" },
}));

// ParentPickerModal: expose its onConfirm via a button so the test can
// "pick" a target (building id 42). Mirrors the real handleSave contract —
// dismiss on a resolved onConfirm, keep the picker open (swallow) on a
// rejection — so tests can assert the picker stays open when resolution or
// dispatch rejects.
vi.mock("@/protoFleet/components/ParentPickerModal", () => ({
  default: ({
    onConfirm,
    onDismiss,
  }: {
    onConfirm: (ids: bigint[]) => void | Promise<void>;
    onDismiss: () => void;
  }) => (
    <button
      type="button"
      onClick={() => {
        void (async () => {
          try {
            await onConfirm([42n]);
            onDismiss();
          } catch {
            /* keep picker open for retry */
          }
        })();
      }}
    >
      pick-target
    </button>
  ),
}));

// Dialog: render the title and its buttons so the test can assert the
// confirm dialog appeared and click Continue.
// The confirm dialogs of the picker use the real `ConfirmDialog`. The other
// dialogs use this double of `Dialog`.
vi.mock("@/shared/components/Dialog", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/shared/components/Dialog")>()),
  default: ({ title, buttons }: { title: string; buttons: { text: string; onClick: () => void }[] }) => (
    <div>
      <span>{title}</span>
      {buttons.map((b) => (
        <button type="button" key={b.text} onClick={b.onClick}>
          {b.text}
        </button>
      ))}
    </div>
  ),
}));

const renderPicker = () =>
  render(
    <MinerReparentPicker
      kind="building"
      deviceIdentifiers={["d1"]}
      selectionMode="subset"
      sourceLabel="1 miner"
      successMessage={(count) => `Moved ${count} miner(s).`}
      onClose={vi.fn()}
    />,
  );

const DIALOG_TITLE = "Move miners between buildings?";

const renderAllSitePicker = () =>
  render(
    <MinerReparentPicker
      kind="site"
      deviceIdentifiers={[]}
      selectionMode="all"
      totalCount={2}
      sourceLabel="All miners"
      successMessage={(count) => `Moved ${count} miner(s).`}
      onClose={vi.fn()}
    />,
  );

describe("MinerReparentPicker — all-mode placement selection", () => {
  beforeEach(() => {
    mockAssignDevicesToSite.mockReset();
    mockListRacks.mockReset();
    mockListMinerStateSnapshots.mockReset();
    mockPushToast.mockReset();
    mockPushToast.mockReturnValue(1);
  });

  it("resolves all selected miners with the same visible pairing-status scope as the miner table", async () => {
    mockListRacks.mockImplementation(({ onSuccess }) => onSuccess([]));
    mockListMinerStateSnapshots
      .mockResolvedValueOnce({
        miners: [{ deviceIdentifier: "d1", pairingStatus: PairingStatus.PAIRED }],
        cursor: "next",
      })
      .mockResolvedValueOnce({
        miners: [{ deviceIdentifier: "d2", pairingStatus: PairingStatus.AUTHENTICATION_NEEDED }],
        cursor: "",
      });
    mockAssignDevicesToSite.mockImplementationOnce(({ onSuccess }) => {
      onSuccess(2n);
    });

    renderAllSitePicker();
    fireEvent.click(screen.getByText("pick-target"));

    await waitFor(() => expect(mockAssignDevicesToSite).toHaveBeenCalledTimes(1));

    expect(mockListMinerStateSnapshots.mock.calls[0][0].filter.pairingStatuses).toEqual([
      PairingStatus.PAIRED,
      PairingStatus.AUTHENTICATION_NEEDED,
      PairingStatus.DEFAULT_PASSWORD,
    ]);
    expect(mockListMinerStateSnapshots.mock.calls[1][0].cursor).toBe("next");
    expect(mockAssignDevicesToSite.mock.calls[0][0].deviceIdentifiers).toEqual(["d1", "d2"]);
  });
});

describe("MinerReparentPicker — resolution failure keeps the picker open", () => {
  beforeEach(() => {
    mockAssignDevicesToSite.mockReset();
    mockListRacks.mockReset();
    mockListMinerStateSnapshots.mockReset();
    mockPushToast.mockReset();
    mockPushToast.mockReturnValue(1);
    mockUpdateToast.mockReset();
  });

  it("does not dismiss or dispatch when all-mode snapshot resolution fails", async () => {
    const onClose = vi.fn();
    mockListRacks.mockImplementation(({ onSuccess }) => onSuccess([]));
    // Paging RPC rejects (e.g. transport error or over-cap throw).
    mockListMinerStateSnapshots.mockRejectedValue(new Error("boom"));

    render(
      <MinerReparentPicker
        kind="site"
        deviceIdentifiers={[]}
        selectionMode="all"
        totalCount={2}
        sourceLabel="All miners"
        successMessage={(count) => `Moved ${count} miner(s).`}
        onClose={onClose}
      />,
    );
    fireEvent.click(screen.getByText("pick-target"));

    // Error surfaced on the loading toast (post-failure signal), then
    // onConfirm rejected so the picker stays open and nothing dispatched.
    await waitFor(() => expect(mockUpdateToast).toHaveBeenCalledWith(1, expect.objectContaining({ status: "error" })));
    expect(onClose).not.toHaveBeenCalled();
    expect(mockAssignDevicesToSite).not.toHaveBeenCalled();
  });
});

describe("MinerReparentPicker — building force-clear flow", () => {
  beforeEach(() => {
    mockAssignDevicesToBuilding.mockReset();
    mockPushToast.mockReset();
    mockPushToast.mockReturnValue(1);
  });

  it("all-clearable conflicts open the confirm dialog; Continue re-dispatches with force=true", async () => {
    // First dispatch (force=false) returns a single clearable conflict.
    mockAssignDevicesToBuilding.mockImplementationOnce(({ onError }) => {
      onError("", [
        { deviceIdentifier: "d1", reason: PerDeviceBuildingConflictReason.DEVICE_IN_RACK_AT_OTHER_BUILDING },
      ]);
    });
    // Second dispatch (force=true) succeeds.
    mockAssignDevicesToBuilding.mockImplementationOnce(({ onSuccess }) => {
      onSuccess(1n, 1n);
    });

    renderPicker();
    fireEvent.click(screen.getByText("pick-target"));

    expect(await screen.findByText(DIALOG_TITLE)).toBeInTheDocument();

    fireEvent.click(screen.getByText("Continue"));

    await waitFor(() => expect(mockAssignDevicesToBuilding).toHaveBeenCalledTimes(2));
    const secondCall = mockAssignDevicesToBuilding.mock.calls[1][0];
    expect(secondCall.forceClearConflictingRackMembership).toBe(true);
    expect(secondCall.targetBuildingId).toBe(42n);
    expect(secondCall.deviceIdentifiers).toEqual(["d1"]);
  });

  it("a non-clearable DEVICE_NOT_FOUND surfaces an error toast and does NOT open the dialog or retry", async () => {
    mockAssignDevicesToBuilding.mockImplementationOnce(({ onError }) => {
      onError("", [
        { deviceIdentifier: "d1", reason: PerDeviceBuildingConflictReason.DEVICE_IN_RACK_AT_OTHER_BUILDING },
        { deviceIdentifier: "d2", reason: PerDeviceBuildingConflictReason.DEVICE_NOT_FOUND },
      ]);
    });

    renderPicker();
    fireEvent.click(screen.getByText("pick-target"));

    await waitFor(() =>
      expect(mockPushToast).toHaveBeenCalledWith(
        expect.objectContaining({ status: "error", message: expect.stringContaining("non-clearable") }),
      ),
    );
    expect(screen.queryByText(DIALOG_TITLE)).not.toBeInTheDocument();
    expect(mockAssignDevicesToBuilding).toHaveBeenCalledTimes(1);
  });
});

const RACK_STRIP_TITLE = "Move miners to an unassigned rack?";

const renderRackPicker = () =>
  render(
    <MinerReparentPicker
      kind="rack"
      deviceIdentifiers={["d1"]}
      selectionMode="subset"
      miners={{ d1: { deviceIdentifier: "d1" } as never }}
      sourceLabel="1 miner"
      successMessage={(count) => `Moved ${count} miner(s).`}
      onClose={vi.fn()}
    />,
  );

describe("MinerReparentPicker — add-to-rack site-strip flow", () => {
  beforeEach(() => {
    mockAssignDevicesToRack.mockReset();
    mockGetDeviceSet.mockReset();
    mockListMinerStateSnapshots.mockReset();
    mockPushToast.mockReset();
    mockPushToast.mockReturnValue(1);
    // Target rack: site-less, no grid capacity limit (rows*cols = 0 →
    // overflow check is a no-op).
    mockGetDeviceSet.mockImplementation(({ onSuccess }) =>
      onSuccess({
        id: 42n,
        label: "R42",
        deviceCount: 0,
        typeDetails: { case: "rackInfo", value: { rows: 0, columns: 0 } },
      }),
    );
    mockListMinerStateSnapshots.mockResolvedValue({ miners: [], cursor: "" });
  });

  it("site-strip conflict opens the confirm dialog; Continue re-dispatches with force=true", async () => {
    mockAssignDevicesToRack.mockImplementationOnce(({ onConflicts }) => {
      onConflicts([{ deviceIdentifier: "d1", reason: 1 }]);
    });
    mockAssignDevicesToRack.mockImplementationOnce(({ onSuccess }) => {
      onSuccess(1n, 1n, 0n);
    });

    renderRackPicker();
    fireEvent.click(screen.getByText("pick-target"));

    expect(await screen.findByText(RACK_STRIP_TITLE)).toBeInTheDocument();
    fireEvent.click(screen.getByText("Continue"));

    await waitFor(() => expect(mockAssignDevicesToRack).toHaveBeenCalledTimes(2));
    const secondCall = mockAssignDevicesToRack.mock.calls[1][0];
    expect(secondCall.forceClearConflictingSite).toBe(true);
    expect(secondCall.targetRackId).toBe(42n);
  });

  it("no conflict adds directly with no dialog", async () => {
    mockAssignDevicesToRack.mockImplementationOnce(({ onSuccess }) => {
      onSuccess(1n, 0n, 0n);
    });

    renderRackPicker();
    fireEvent.click(screen.getByText("pick-target"));

    await waitFor(() => expect(mockAssignDevicesToRack).toHaveBeenCalledTimes(1));
    expect(screen.queryByText(RACK_STRIP_TITLE)).not.toBeInTheDocument();
    expect(mockPushToast).toHaveBeenCalledWith(expect.objectContaining({ status: "success" }));
  });
});
