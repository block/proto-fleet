import { useCallback } from "react";

import { authClient } from "@/protoFleet/api/clients";
import type {
  DeactivateUserRequest,
  ResetUserPasswordRequest,
  UpdateUserRoleRequest,
} from "@/protoFleet/api/generated/auth/v1/auth_pb";
import { useRpcErrorReporter } from "@/protoFleet/api/useRpcErrorReporter";

interface ListUsersProps {
  onSuccess?: (
    users: Array<{
      userId: string;
      username: string;
      passwordUpdatedAt: Date | null;
      lastLoginAt: Date | null;
      role: string;
      requiresPasswordChange: boolean;
    }>,
  ) => void;
  onError?: (message: string) => void;
  onFinally?: () => void;
}

interface ResetUserPasswordProps {
  userId: ResetUserPasswordRequest["userId"];
  onSuccess?: (tempPassword: string) => void;
  onError?: (message: string) => void;
  onFinally?: () => void;
}

interface DeactivateUserProps {
  userId: DeactivateUserRequest["userId"];
  onSuccess?: () => void;
  onError?: (message: string) => void;
  onFinally?: () => void;
}

interface UpdateUserRoleProps {
  userId: UpdateUserRoleRequest["userId"];
  roleId: UpdateUserRoleRequest["roleId"];
  onSuccess?: () => void;
  onError?: (message: string) => void;
  onFinally?: () => void;
}

const useUserManagement = () => {
  const reportRpcError = useRpcErrorReporter();

  const listUsers = useCallback(
    async ({ onSuccess, onError, onFinally }: ListUsersProps) => {
      await authClient
        .listUsers({})
        .then((response) => {
          const users = response.users.map((user) => ({
            userId: user.userId,
            username: user.username,
            passwordUpdatedAt:
              user.passwordUpdatedAt && user.passwordUpdatedAt.seconds > 0
                ? new Date(Number(user.passwordUpdatedAt.seconds) * 1000)
                : null,
            lastLoginAt:
              user.lastLoginAt && user.lastLoginAt.seconds > 0
                ? new Date(Number(user.lastLoginAt.seconds) * 1000)
                : null,
            role: user.role,
            requiresPasswordChange: user.requiresPasswordChange,
          }));
          onSuccess?.(users);
        })
        .catch((err) => {
          reportRpcError(err, { onError });
        })
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  const resetUserPassword = useCallback(
    async ({ userId, onSuccess, onError, onFinally }: ResetUserPasswordProps) => {
      await authClient
        .resetUserPassword({ userId })
        .then((response) => {
          onSuccess?.(response.temporaryPassword);
        })
        .catch((err) => {
          reportRpcError(err, { onError });
        })
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  const deactivateUser = useCallback(
    async ({ userId, onSuccess, onError, onFinally }: DeactivateUserProps) => {
      await authClient
        .deactivateUser({ userId })
        .then(() => {
          onSuccess?.();
        })
        .catch((err) => {
          reportRpcError(err, { onError });
        })
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  const updateUserRole = useCallback(
    async ({ userId, roleId, onSuccess, onError, onFinally }: UpdateUserRoleProps) => {
      await authClient
        .updateUserRole({ userId, roleId })
        .then(() => {
          onSuccess?.();
        })
        .catch((err) => {
          reportRpcError(err, { onError });
        })
        .finally(() => {
          onFinally?.();
        });
    },
    [reportRpcError],
  );

  return {
    listUsers,
    resetUserPassword,
    deactivateUser,
    updateUserRole,
  };
};

export type UseUserManagementReturn = ReturnType<typeof useUserManagement>;

export { useUserManagement };
