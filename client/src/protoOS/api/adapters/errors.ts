import { Code } from "@connectrpc/connect";

export const isAuthenticationError = (error: unknown) => {
  const failure = error as { status?: number; error?: { code?: number } } | undefined;
  return failure?.status === 401 || failure?.error?.code === Code.Unauthenticated;
};

/** The HTTP status of a failed adapter request. It is undefined for a failure that has no status. */
export const httpStatus = (error: unknown) => (error as { status?: number } | undefined)?.status;

/**
 * True for the HTTP status that a device gives when it does not have an
 * endpoint: 404, 405, or 501. A device with older firmware gives one of them
 * for a newer endpoint. A read can then show the data as not available. Each
 * other status is a failure of the request.
 */
export const isMissingEndpointStatus = (status: number | undefined) =>
  status === 404 || status === 405 || status === 501;
