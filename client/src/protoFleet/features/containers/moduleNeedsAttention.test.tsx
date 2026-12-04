import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { buildContainerOverview } from "./buildContainerOverview";
import { InventoryCell } from "./InventoryCell";
import { ModuleIssues } from "./ModuleIssues";
import { getModuleStatusPresentation } from "./moduleStatusPresentation";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

// Fleet derives the module state from current issues. Each surface must show
// that state, and must not derive a second status from the issue list.
const module = (state: string) =>
  create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 101n },
    name: "CT1 T1 M1",
    position: 1,
    state,
    listStats: { brokenCount: state === "error" ? 1 : 0, sleepingCount: state === "inactive" ? 1 : 0 },
    ancestors: [
      { kind: EntityKind.CONTAINER, id: 7n },
      { kind: EntityKind.TANK, id: 81n },
    ],
    moduleIssues: {
      observedAt: timestampFromDate(new Date()),
      complete: true,
      items: [
        {
          component: "hashboard",
          componentId: "aa:bb",
          cause: "HASHBOARD_ERROR_CAUSE_ASIC_ENUMERATION",
          severity: "fault",
          observedAt: timestampFromDate(new Date()),
        },
      ],
    },
  });

const header = (item: ReturnType<typeof module>) => {
  const status = getModuleStatusPresentation(item.state);
  return <ModuleIssues item={item} statusKnown statusCircle={status.indicator} status={status.label} />;
};

const tankGridState = (item: ReturnType<typeof module>) =>
  buildContainerOverview(
    {
      container: create(ContainerSchema, { id: 7n }),
      tanks: [create(InventoryItemSchema, { ref: { kind: EntityKind.TANK, id: 81n }, position: 1, assetCount: 1n })],
      modules: [item],
    },
    "C",
  ).tanks[0].slots?.[0].state;

it("shows a module with a Major issue as Needs attention on every surface", () => {
  const item = module("error");

  const list = render(<InventoryCell item={item} column="status" />);
  expect(list.container).toHaveTextContent("Needs attention");
  list.unmount();

  expect(tankGridState(item)).toBe("attention");

  const health = render(<InventoryCell item={item} column="health" />);
  expect(
    health.getByRole("img", { name: "Health: 0 healthy, 1 need attention, 0 offline, 0 sleeping" }),
  ).toBeInTheDocument();
  health.unmount();

  render(header(item));
  fireEvent.click(screen.getByRole("button", { name: "CT1 T1 M1 health: Needs attention" }));
  expect(screen.getByTestId("module-issues")).toHaveTextContent("Hashboard · Asic enumeration");
});

it("keeps the detail header on the list state when a sleeping module has an issue", () => {
  const item = module("inactive");

  const list = render(<InventoryCell item={item} column="status" />);
  expect(list.container).toHaveTextContent("Sleeping");
  list.unmount();

  expect(tankGridState(item)).toBe("sleeping");

  render(header(item));
  // The issue stays available in the dialog.
  fireEvent.click(screen.getByRole("button", { name: "CT1 T1 M1 health: Sleeping" }));
  expect(screen.getByTestId("module-issues")).toHaveTextContent("Hashboard · Asic enumeration");
});
