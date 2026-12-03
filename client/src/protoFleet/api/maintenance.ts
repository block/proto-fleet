import { useCallback } from "react";
import { type Timestamp, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { maintenanceClient } from "@/protoFleet/api/clients";
import type {
  Assignee,
  RepairTicket,
  RepairTicketDetail,
  RepairTicketSummary,
  TicketAsset,
  TicketAssetSelection,
  TicketComment,
  TicketFilter,
  UpdateTicketTargetRequest,
} from "@/protoFleet/api/generated/maintenance/v1/maintenance_pb";
import {
  RepairLocation,
  SortDirection,
  TicketCategory,
  TicketResolution,
  TicketSortField,
  TicketStatus,
  WarrantyStatus,
} from "@/protoFleet/api/generated/maintenance/v1/maintenance_pb";
import { type AbortableRpcCallbacks, useRpcErrorReporter } from "@/protoFleet/api/useRpcErrorReporter";

export type TicketAssetPage = { assets: TicketAsset[]; nextPageToken: string };

export type ListTicketsProps = AbortableRpcCallbacks<{
  tickets: RepairTicketSummary[];
  nextPageToken: string;
  totalCount: number;
}> & {
  filter?: Partial<TicketFilter>;
  sortField?: TicketSortField;
  sortDirection?: SortDirection;
  pageSize?: number;
  pageToken?: string;
};

export type CreateTicketProps = AbortableRpcCallbacks<RepairTicket | undefined> & {
  category: TicketCategory;
  component: string;
  description: string;
  targets?: Omit<TicketAssetSelection, "$typeName">[];
  clientAccountIds?: string[];
  shareWithClients?: boolean;
  idempotencyKey: string;
  diagnosis?: string;
  urgent?: boolean;
  minerIdentifier?: string;
  alertId?: string;
  assigneeUserId?: bigint;
  warrantyStatus?: WarrantyStatus;
  siteId?: bigint;
  buildingId?: bigint;
  zone?: string;
  rackId?: bigint;
  rackLabel?: string;
  groupLabel?: string;
  notes?: string;
};

export type PartSelection = { inventoryPartId: bigint; partName: string; quantity: number };
export type UpdateTicketProps = AbortableRpcCallbacks<RepairTicket | undefined> & {
  id: bigint;
  status?: TicketStatus;
  expectedUpdatedAt: Timestamp;
  urgent?: boolean;
  assigneeUserId?: bigint;
  clearAssignee?: boolean;
  component?: string;
  diagnosis?: string;
  warrantyStatus?: WarrantyStatus;
  resolution?: TicketResolution;
  resolutionNote?: string;
  repairLocation?: RepairLocation;
  partsSelection?: PartSelection[];
  affectedBoards?: Omit<TicketAssetSelection, "$typeName">[];
  notes?: string;
  rmaVendor?: string;
  rmaTracking?: string;
  rmaEta?: Date;
  clearRmaEta?: boolean;
};

export type TicketVersion = { ticketId: bigint; updatedAt: Timestamp };

export type BulkTicketMutation =
  | { case: "assignToUserId"; value: bigint }
  | { case: "setStatus"; value: TicketStatus }
  | { case: "markUrgent"; value: boolean }
  | {
      case: "bulkClose";
      value: {
        resolution: TicketResolution;
        repairLocation: RepairLocation;
        resolutionNote: string;
      };
    }
  | { case: undefined };

const defaultFilter = (filter?: Partial<TicketFilter>) => ({
  statuses: filter?.statuses ?? [],
  categories: filter?.categories ?? [],
  siteIds: filter?.siteIds ?? [],
  buildingIds: filter?.buildingIds ?? [],
  rackIds: filter?.rackIds ?? [],
  groupLabels: filter?.groupLabels ?? [],
  assigneeUserId: filter?.assigneeUserId,
  urgentOnly: filter?.urgentOnly ?? false,
  searchQuery: filter?.searchQuery ?? "",
  excludeCompleted: filter?.excludeCompleted ?? false,
  overdueOnly: filter?.overdueOnly ?? false,
});

export const useMaintenanceApi = () => {
  const reportRpcError = useRpcErrorReporter();

  const listTickets = useCallback(
    async ({
      signal,
      onSuccess,
      onError,
      onFinally,
      filter,
      sortField = TicketSortField.UNSPECIFIED,
      sortDirection = SortDirection.UNSPECIFIED,
      pageSize = 0,
      pageToken = "",
    }: ListTicketsProps) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.listRepairTickets(
          { filter: defaultFilter(filter), sortField, sortDirection, pageSize, pageToken },
          { signal },
        );
        if (!signal?.aborted)
          onSuccess?.({
            tickets: response.tickets,
            nextPageToken: response.nextPageToken,
            totalCount: response.totalCount,
          });
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const getTicket = useCallback(
    async ({
      id,
      signal,
      onSuccess,
      onError,
      onFinally,
      onNotFound,
    }: AbortableRpcCallbacks<RepairTicketDetail | undefined> & { id: bigint; onNotFound?: () => void }) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.getRepairTicket({ id }, { signal });
        if (!signal?.aborted) onSuccess?.(response.detail);
      } catch (error) {
        if (!signal?.aborted && error instanceof ConnectError && error.code === Code.NotFound) onNotFound?.();
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const createTicket = useCallback(
    async ({
      signal,
      onSuccess,
      onError,
      onFinally,
      category,
      component,
      description,
      targets = [],
      clientAccountIds = [],
      shareWithClients = false,
      idempotencyKey,
      diagnosis = "",
      urgent = false,
      minerIdentifier,
      alertId,
      assigneeUserId,
      warrantyStatus = WarrantyStatus.UNSPECIFIED,
      siteId,
      buildingId,
      zone = "",
      rackId,
      rackLabel = "",
      groupLabel = "",
      notes = "",
    }: CreateTicketProps) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.createRepairTicket(
          {
            category,
            component,
            description,
            targets,
            clientAccountIds,
            shareWithClients,
            idempotencyKey,
            diagnosis,
            urgent,
            minerIdentifier,
            alertId,
            assigneeUserId,
            warrantyStatus,
            siteId,
            buildingId,
            zone,
            rackId,
            rackLabel,
            groupLabel,
            notes,
          },
          { signal },
        );
        if (!signal?.aborted) onSuccess?.(response.ticket);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const updateTicket = useCallback(
    async ({
      signal,
      onSuccess,
      onError,
      onFinally,
      id,
      partsSelection,
      clearAssignee = false,
      ...fields
    }: UpdateTicketProps) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.updateRepairTicket(
          {
            id,
            clearAssignee,
            ...fields,
            rmaEta: fields.rmaEta ? timestampFromDate(fields.rmaEta) : undefined,
            partsSelection: partsSelection === undefined ? undefined : { parts: partsSelection },
          },
          { signal },
        );
        if (!signal?.aborted) onSuccess?.(response.ticket);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const bulkUpdate = useCallback(
    async ({
      ticketIds,
      mutation,
      clearAssignee = false,
      expectedVersions,
      signal,
      onSuccess,
      onError,
      onFinally,
    }: AbortableRpcCallbacks<number> & {
      ticketIds: bigint[];
      mutation: BulkTicketMutation;
      clearAssignee?: boolean;
      expectedVersions: TicketVersion[];
    }) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.bulkUpdateRepairTickets(
          {
            ticketIds,
            mutation,
            clearAssignee,
            expectedVersions,
          },
          { signal },
        );
        if (!signal?.aborted) onSuccess?.(response.updatedCount);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const getStats = useCallback(
    async ({
      filter,
      signal,
      onSuccess,
      onError,
      onFinally,
    }: AbortableRpcCallbacks<Awaited<ReturnType<typeof maintenanceClient.getTicketStats>>> & {
      filter?: Partial<TicketFilter>;
    }) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.getTicketStats({ filter: defaultFilter(filter) }, { signal });
        if (!signal?.aborted) onSuccess?.(response);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const listAssignees = useCallback(
    async ({ signal, onSuccess, onError, onFinally }: AbortableRpcCallbacks<Assignee[]>) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.listAssignees({}, { signal });
        if (!signal?.aborted) onSuccess?.(response.assignees);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const listCompleted = useCallback(
    async ({
      componentFilter,
      assigneeUserIdFilter,
      sortField = TicketSortField.UNSPECIFIED,
      sortDirection = SortDirection.UNSPECIFIED,
      pageSize = 0,
      pageToken = "",
      signal,
      onSuccess,
      onError,
      onFinally,
    }: AbortableRpcCallbacks<{
      tickets: RepairTicketSummary[];
      nextPageToken: string;
      totalCount: number;
      assigneeFacets: Assignee[];
    }> & {
      componentFilter?: string;
      assigneeUserIdFilter?: bigint;
      sortField?: TicketSortField;
      sortDirection?: SortDirection;
      pageSize?: number;
      pageToken?: string;
    }) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.listCompletedTickets(
          { componentFilter, assigneeUserIdFilter, sortField, sortDirection, pageSize, pageToken },
          { signal },
        );
        if (!signal?.aborted)
          onSuccess?.({
            tickets: response.tickets,
            nextPageToken: response.nextPageToken,
            totalCount: response.totalCount,
            assigneeFacets: response.assigneeFacets,
          });
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const createComment = useCallback(
    async ({
      ticketId,
      text,
      idempotencyKey,
      internal = true,
      signal,
      onSuccess,
      onError,
      onFinally,
    }: AbortableRpcCallbacks<TicketComment | undefined> & {
      ticketId: bigint;
      text: string;
      idempotencyKey: string;
      internal?: boolean;
    }) => {
      try {
        if (signal?.aborted) return;
        const response = await maintenanceClient.createTicketComment(
          { ticketId, text, idempotencyKey, internal },
          { signal },
        );
        if (!signal?.aborted) onSuccess?.(response.comment);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const deleteComment = useCallback(
    async ({ commentId, signal, onSuccess, onError, onFinally }: AbortableRpcCallbacks & { commentId: bigint }) => {
      try {
        if (signal?.aborted) return;
        await maintenanceClient.deleteTicketComment({ id: commentId }, { signal });
        if (!signal?.aborted) onSuccess?.();
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const listTicketAssets = useCallback(
    async ({
      siteIds = [],
      includeUnassigned = false,
      ticketId,
      kind,
      search = "",
      pageSize = 50,
      pageToken = "",
      signal,
      onSuccess,
      onError,
      onFinally,
    }: AbortableRpcCallbacks<TicketAssetPage> & {
      siteIds?: bigint[];
      includeUnassigned?: boolean;
      ticketId?: bigint;
      kind?: TicketCategory;
      search?: string;
      pageSize?: number;
      pageToken?: string;
    }) => {
      try {
        const response = await maintenanceClient.listTicketAssetOptions(
          { siteIds, includeUnassigned, ticketId, kind, search, pageSize, pageToken },
          { signal },
        );
        if (!signal?.aborted) onSuccess?.(response);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const updateTarget = useCallback(
    async ({
      signal,
      onSuccess,
      onError,
      onFinally,
      ...input
    }: AbortableRpcCallbacks<RepairTicket | undefined> & Omit<UpdateTicketTargetRequest, "$typeName">) => {
      try {
        const response = await maintenanceClient.updateTicketTarget(input, { signal });
        if (!signal?.aborted) onSuccess?.(response.ticket);
      } catch (error) {
        reportRpcError(error, { signal, onError });
      } finally {
        onFinally?.();
      }
    },
    [reportRpcError],
  );

  const shareTicket = useCallback(
    async ({
      ticketId,
      expectedUpdatedAt,
      signal,
      onSuccess,
      onError,
    }: AbortableRpcCallbacks & { ticketId: bigint; expectedUpdatedAt: Timestamp }) => {
      try {
        await maintenanceClient.shareRepairTicket({ ticketId, expectedUpdatedAt }, { signal });
        onSuccess?.();
      } catch (error) {
        reportRpcError(error, { signal, onError });
      }
    },
    [reportRpcError],
  );
  const setCommentVisibility = useCallback(
    async ({
      ticketId,
      commentId,
      internal,
      expectedUpdatedAt,
      signal,
      onSuccess,
      onError,
    }: AbortableRpcCallbacks & {
      ticketId: bigint;
      commentId: bigint;
      internal: boolean;
      expectedUpdatedAt: Timestamp;
    }) => {
      try {
        await maintenanceClient.setTicketCommentVisibility(
          { ticketId, commentId, internal, expectedUpdatedAt },
          { signal },
        );
        onSuccess?.();
      } catch (error) {
        reportRpcError(error, { signal, onError });
      }
    },
    [reportRpcError],
  );
  return {
    shareTicket,
    setCommentVisibility,
    listTickets,
    listTicketAssets,
    updateTarget,
    getTicket,
    createTicket,
    updateTicket,
    bulkUpdate,
    getStats,
    listAssignees,
    listCompleted,
    createComment,
    deleteComment,
  };
};
