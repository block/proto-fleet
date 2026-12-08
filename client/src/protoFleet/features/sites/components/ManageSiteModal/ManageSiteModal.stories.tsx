import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react";

import ManageSiteModal from "./ManageSiteModal";
import { buildingsClient, containersClient } from "@/protoFleet/api/clients";
import {
  BuildingSchema,
  BuildingWithCountsSchema,
  ListBuildingsResponseSchema,
} from "@/protoFleet/api/generated/buildings/v1/buildings_pb";
import {
  ContainerPlacementSchema,
  ListContainerPlacementsResponseSchema,
} from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { SiteSchema } from "@/protoFleet/api/generated/sites/v1/sites_pb";
import { emptySiteFormValues } from "@/protoFleet/api/sites";

const SITE_ID = 7n;

const site = create(SiteSchema, { id: SITE_ID, name: "East DC" });

// Unnamed containers get the server's "Container <serial>" fallback name,
// which is the longest label the preview grid shows.
const installMocks = () => {
  (buildingsClient as any).listBuildings = async () =>
    create(ListBuildingsResponseSchema, {
      buildings: [
        create(BuildingWithCountsSchema, {
          building: create(BuildingSchema, { id: 1n, siteId: SITE_ID, name: "Building A" }),
          rackCount: 12n,
        }),
      ],
    });
  (containersClient as any).listContainerPlacements = async () =>
    create(ListContainerPlacementsResponseSchema, {
      containers: [
        create(ContainerPlacementSchema, {
          deviceIdentifier: "ct1-a",
          name: "Container CT1A2024110700123",
          site: { id: SITE_ID },
          tankCount: 2n,
        }),
        create(ContainerPlacementSchema, {
          deviceIdentifier: "ct1-b",
          name: "CT1 North",
          site: { id: SITE_ID },
          tankCount: 2n,
        }),
      ],
    });
};

const ManageSiteModalStory = () => {
  installMocks();
  const noop = () => undefined;
  return (
    <ManageSiteModal
      open
      site={site}
      draft={{ ...emptySiteFormValues(), name: "East DC", powerCapacityMw: 20 }}
      onAssignBuildings={async () => true}
      onRemoveBuilding={async () => true}
      onCreateBuilding={async () => null}
      onEditDetails={noop}
      onDeleteRequested={noop}
      onDismiss={noop}
    />
  );
};

const meta: Meta<typeof ManageSiteModalStory> = {
  title: "Proto Fleet/Sites/ManageSiteModal",
  component: ManageSiteModalStory,
  parameters: { layout: "fullscreen" },
};

export default meta;

type Story = StoryObj<typeof ManageSiteModalStory>;

export const WithContainers: Story = {};
