import { useCallback, useEffect, useMemo, useState } from "react";
import { useLocation } from "react-router-dom";
import { authTokensFromSlice, authTokensView } from "../slices/authSlice";
import useMinerStore from "../useMinerStore";
import { useRefresh } from "./useRefresh";
import { ErrorProps } from "@/protoOS/api/apiResponseTypes";
import { isDefaultPasswordActiveError } from "@/protoOS/api/defaultPasswordContract";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { isAuthRequiredPath } from "@/protoOS/routeAuth";

// =============================================================================
// Auth State Selectors
// =============================================================================

export const useAuthTokens = () => {
  const session = useMinerStore((state) => state.auth.session);
  return useMemo(() => authTokensView(session), [session]);
};

// =============================================================================
// Auth Action Selectors
// =============================================================================

export const useSetAuthTokens = () => useMinerStore((state) => state.auth.setAuthTokens);
export const useLogout = () => useMinerStore((state) => state.auth.logout);

// =============================================================================
// Token Refresh
// =============================================================================

/**
 * The refresh token of the session that the store has now. It is empty when
 * the store has no session. A token refresh keeps it, and a login changes it.
 */
const sessionRefreshToken = () => authTokensFromSlice(useMinerStore.getState().auth).refreshToken.value;

/** Gives `true` when the store has a session. */
export const hasAuthSession = () => sessionRefreshToken() !== "";

/**
 * Records the session that the store has now. The returned function gives
 * `true` while the store has that session.
 */
export const captureAuthSession = () => {
  const refreshToken = sessionRefreshToken();
  return () => sessionRefreshToken() === refreshToken;
};

/**
 * The result of one refresh request: the new access token, or the failure and
 * the refresh token that the request sent.
 */
type RefreshResult = { accessToken: string } | { error: ErrorProps; refreshToken: string };

// Shared in-flight refresh: each caller that needs a new access token awaits
// the same /auth/refresh call. The callers are the parallel 401s from
// concurrent polls + writes, and the access checks of the mounted components.
// A boolean short-circuit would hand back onError(originalError) to every late
// arrival, killing useAuthRetry's retry on any write unlucky enough to 401
// while another hook's refresh is running.
// Resolves to `undefined` when no request was sent, because the adapter is not
// ready.
let refreshInFlight: Promise<RefreshResult | undefined> | null = null;

export const __resetRefreshInFlightForTest = () => {
  refreshInFlight = null;
};

/**
 * Returns the function that refreshes the access token. It starts a refresh
 * request only when none is in flight. It applies no rule for a failure: each
 * caller has its own rule.
 *
 * A new request sends `refreshToken`. Without it, the request sends the
 * refresh token that the store has at the time of the call.
 */
const useSharedRefresh = () => {
  const refresh = useRefresh();

  return useCallback(
    (refreshToken?: string) => {
      if (!refreshInFlight) {
        const sentRefreshToken = refreshToken ?? sessionRefreshToken();
        refreshInFlight = new Promise<RefreshResult | undefined>((resolve) => {
          const request = refresh({
            refreshToken: sentRefreshToken,
            onSuccess: (accessToken) => resolve({ accessToken }),
            onError: (error) => resolve({ error, refreshToken: sentRefreshToken }),
          });
          // `refresh` calls no callback when the adapter is not ready. Settle
          // then also, so that a later caller is not blocked.
          void request.then(() => resolve(undefined));
        }).finally(() => {
          refreshInFlight = null;
        });
      }
      return refreshInFlight;
    },
    [refresh],
  );
};

// =============================================================================
// Auth Error Handling
// =============================================================================

interface HandleAuthErrorsProps {
  error: ErrorProps;
  onError?: (err: ErrorProps) => void;
  onSuccess?: (accessToken: string) => void | Promise<void>;
}

export const useAuthErrors = () => {
  const logout = useLogout();
  const setShowLoginModal = useMinerStore((state) => state.ui.setShowLoginModal);
  const setDefaultPasswordActive = useMinerStore((state) => state.minerStatus.setDefaultPasswordActive);
  const refreshAccessToken = useSharedRefresh();
  const { isFleetHosted } = useMinerHosting();

  const handleAuthErrors = useCallback(
    ({ error, onError, onSuccess }: HandleAuthErrorsProps) => {
      if (isFleetHosted) {
        onError?.(error);
        return;
      }

      // 403 with DEFAULT_PASSWORD_ACTIVE means the device still has its factory
      // password. Surface this in the store so the UI can prompt a password change.
      if (isDefaultPasswordActiveError(error)) {
        setDefaultPasswordActive(true);
        onError?.(error);
        return;
      }

      if (error?.status === 401) {
        return refreshAccessToken().then((result) => {
          if (result && "accessToken" in result) {
            return onSuccess?.(result.accessToken);
          }
          // The login is not valid only when the refresh request also gets a
          // 401. A different failure keeps the session.
          if (result?.error?.status === 401) {
            // That 401 is for the session that sent the refresh token. A
            // login during the request started a new session: keep it.
            const currentRefreshToken = sessionRefreshToken();
            const hasNewSession = currentRefreshToken !== "" && currentRefreshToken !== result.refreshToken;
            if (!hasNewSession) {
              logout();
              setShowLoginModal(true);
            }
          }
          onError?.(error);
        });
      }
      onError?.(error);
    },
    [isFleetHosted, refreshAccessToken, logout, setShowLoginModal, setDefaultPasswordActive],
  );

  return useMemo(
    () => ({
      handleAuthErrors,
    }),
    [handleAuthErrors],
  );
};

// =============================================================================
// Access Token Management
// =============================================================================

export const useAccessToken = (shouldCheckAccess: boolean = true) => {
  const refreshAccessToken = useSharedRefresh();
  const authTokens = useAuthTokens();
  const setShowLoginModal = useMinerStore((state) => state.ui.setShowLoginModal);
  const logout = useLogout();
  const pausedAuthAction = useMinerStore((state) => state.ui.pausedAuthAction);
  const passwordSet = useMinerStore((state) => state.minerStatus.lifecycle.passwordSet);

  // returns undefined if access is not needed
  // returns true if access token is valid
  // returns false if refresh token is invalid
  const [hasAccess, setHasAccess] = useState<boolean | undefined>(undefined);

  const dateNow = new Date();
  const dateAccessToken = new Date(authTokens.accessToken.expiry);
  const dateRefreshToken = new Date(authTokens.refreshToken.expiry);
  const isValidAccessToken = dateAccessToken > dateNow;
  const isValidRefreshToken = dateRefreshToken > dateNow;
  const location = useLocation();
  const routeRequiresAuth = useMemo(() => isAuthRequiredPath(location.pathname), [location.pathname]);
  // Only surface the login modal when the device actually has credentials to
  // log into. Before onboarding completes (passwordSet === false) the user
  // needs the onboarding flow, and while status is still loading
  // (passwordSet === undefined) the App-level redirect may not have run yet —
  // in both cases showing a modal traps the user with no way out.
  const canShowLoginModal = passwordSet === true;

  const checkAccess = useCallback(() => {
    if (!shouldCheckAccess) {
      return;
    }

    if (isValidAccessToken && isValidRefreshToken) {
      setHasAccess(true);
      setShowLoginModal(false);
      return;
    }

    const shouldShowModal = canShowLoginModal && (routeRequiresAuth || pausedAuthAction !== null);

    // refresh token is expired, show login modal
    if (!isValidRefreshToken) {
      logout();
      setHasAccess(false);
      setShowLoginModal(shouldShowModal);
      return;
    }

    // If access token has expired but refresh token is valid, refresh the access token
    if (!isValidAccessToken && isValidRefreshToken) {
      void refreshAccessToken(authTokens.refreshToken.value).then((result) => {
        // No request was sent, because the adapter is not ready. This check
        // runs again when the adapter is ready.
        if (!result) return;
        if ("accessToken" in result) {
          setHasAccess(true);
          setShowLoginModal(false);
          return;
        }
        // Each failure of the refresh ends the session here, also a failure
        // that is not a 401.
        logout();
        setHasAccess(false);
        setShowLoginModal(shouldShowModal);
      });
    }
  }, [
    authTokens,
    setShowLoginModal,
    refreshAccessToken,
    isValidAccessToken,
    isValidRefreshToken,
    shouldCheckAccess,
    routeRequiresAuth,
    pausedAuthAction,
    canShowLoginModal,
    logout,
  ]);

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- re-run access check on dependency change; auth state updates are the effect's purpose
    checkAccess();
  }, [checkAccess]);

  return { checkAccess, hasAccess, setHasAccess, routeRequiresAuth };
};
