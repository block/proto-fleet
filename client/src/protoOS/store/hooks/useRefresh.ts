import { useCallback } from "react";

import { authTokensFromSlice } from "../slices/authSlice";
import useMinerStore from "../useMinerStore";
import type { ErrorProps } from "@/protoOS/api/apiResponseTypes";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { accessTokenExpiryTime } from "@/shared/utils/utility";

interface RefreshProps {
  onError?: (err: ErrorProps) => void;
  onSuccess?: (accessToken: string) => void | Promise<void>;
  refreshToken: string;
}

/**
 * Returns the function that gets a new access token with a refresh token and
 * writes it to the session. The module is in the store, because the
 * authentication hooks of the store are its only callers. Thus the store does
 * not import a hook of the `api` layer.
 */
const useRefresh = () => {
  const { adapter } = useMinerHosting();
  const setAuthTokens = useMinerStore((state) => state.auth.setAuthTokens);

  const refresh = useCallback(
    async ({ refreshToken, onSuccess, onError }: RefreshProps) => {
      if (!adapter) return;
      await adapter
        .refreshAccessToken(refreshToken)
        .then(({ accessToken: accessTokenValue }) => {
          const authTokens = authTokensFromSlice(useMinerStore.getState().auth);
          // Drop stale responses: if the store's refresh token changed while
          // this request was in flight (logout, password rotation, login as a
          // different user), writing A's access token on top of B's refresh
          // token mixes sessions and breaks subsequent calls. Report the drop
          // through onError. Then each caller of the shared refresh request
          // (`useSharedRefresh` in useAuth.ts) gets a failure. The status is
          // not a 401, so `handleAuthErrors` does not log out.
          if (authTokens.refreshToken?.value !== refreshToken) {
            onError?.({
              status: 0,
              error: { message: "refresh response dropped: session changed mid-flight" },
            });
            return;
          }
          setAuthTokens({
            ...authTokens,
            accessToken: {
              value: accessTokenValue,
              expiry: accessTokenExpiryTime(),
            },
          });
          // Catch to prevent retry errors from triggering refresh's onError (which logs out).
          return Promise.resolve(onSuccess?.(accessTokenValue)).catch((err) => {
            console.warn("Retry after token refresh failed:", err);
          });
        })
        .catch((err: any) => {
          onError?.(err);
        });
    },
    [setAuthTokens, adapter],
  );

  return refresh;
};

export { useRefresh };
