import { useCallback } from "react";

import { invitationClient } from "@/protoFleet/api/clients";
import type {
  CreateTeamInvitationRequest,
  DeleteTeamInvitationRequest,
  RevokeTeamInvitationRequest,
  TeamInvitation,
} from "@/protoFleet/api/generated/invitation/v1/invitation_pb";
import { type RpcCallbacks, useRpcErrorReporter } from "@/protoFleet/api/useRpcErrorReporter";

interface CreateTeamInvitationProps extends RpcCallbacks<string> {
  roleId: CreateTeamInvitationRequest["roleId"];
  // Zero uses the server default of 24 hours, which is also the maximum.
  expiresInSeconds: CreateTeamInvitationRequest["expiresInSeconds"];
}

interface ListTeamInvitationsProps {
  pageToken?: string;
  signal?: AbortSignal;
  onSuccess?: (invitations: TeamInvitation[], nextPageToken: string) => void;
  onError?: (message: string) => void;
  onFinally?: () => void;
}

interface RevokeTeamInvitationProps extends RpcCallbacks {
  invitationId: RevokeTeamInvitationRequest["invitationId"];
}

interface DeleteTeamInvitationProps extends RpcCallbacks {
  invitationId: DeleteTeamInvitationRequest["invitationId"];
}

const TEAM_INVITATION_PAGE_SIZE = 50;
const TEAM_INVITATION_RPC_TIMEOUT_MS = 30_000;

const useTeamInvitations = () => {
  const reportRpcError = useRpcErrorReporter();

  const createTeamInvitation = useCallback(
    async ({ roleId, expiresInSeconds, onSuccess, onError, onFinally }: CreateTeamInvitationProps) => {
      await invitationClient
        .createTeamInvitation({ roleId, expiresInSeconds }, { timeoutMs: TEAM_INVITATION_RPC_TIMEOUT_MS })
        .then((response) => {
          onSuccess?.(response.token);
        })
        .catch((err) => reportRpcError(err, { onError }))
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  const listTeamInvitations = useCallback(
    async ({ pageToken = "", signal, onSuccess, onError, onFinally }: ListTeamInvitationsProps) => {
      await invitationClient
        .listTeamInvitations(
          { pageSize: TEAM_INVITATION_PAGE_SIZE, pageToken },
          { timeoutMs: TEAM_INVITATION_RPC_TIMEOUT_MS, signal },
        )
        .then((response) => {
          onSuccess?.(response.invitations, response.nextPageToken);
        })
        .catch((err) => reportRpcError(err, { signal, onError }))
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  const revokeTeamInvitation = useCallback(
    async ({ invitationId, onSuccess, onError, onFinally }: RevokeTeamInvitationProps) => {
      await invitationClient
        .revokeTeamInvitation({ invitationId }, { timeoutMs: TEAM_INVITATION_RPC_TIMEOUT_MS })
        .then(() => {
          onSuccess?.();
        })
        .catch((err) => reportRpcError(err, { onError }))
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  const deleteTeamInvitation = useCallback(
    async ({ invitationId, onSuccess, onError, onFinally }: DeleteTeamInvitationProps) => {
      await invitationClient
        .deleteTeamInvitation({ invitationId }, { timeoutMs: TEAM_INVITATION_RPC_TIMEOUT_MS })
        .then(() => {
          onSuccess?.();
        })
        .catch((err) => reportRpcError(err, { onError }))
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  return { createTeamInvitation, listTeamInvitations, revokeTeamInvitation, deleteTeamInvitation };
};

export type UseTeamInvitationsReturn = ReturnType<typeof useTeamInvitations>;

export { useTeamInvitations };
