import { describe, expect, it } from "vitest";

import { httpStatus, isMissingEndpointStatus } from "./errors";

describe("httpStatus", () => {
  it("gives the status of a failed request", () => {
    expect(httpStatus({ status: 503, error: { message: "Unavailable" } })).toBe(503);
    expect(httpStatus(Object.assign(new Error("Not found"), { status: 404 }))).toBe(404);
  });

  it.each([undefined, null, new TypeError("Failed to fetch"), "text", {}])(
    "is undefined for a failure that has no status: %s",
    (failure) => {
      expect(httpStatus(failure)).toBeUndefined();
    },
  );
});

describe("isMissingEndpointStatus", () => {
  it.each([404, 405, 501])("is true for %i", (status) => {
    expect(isMissingEndpointStatus(status)).toBe(true);
  });

  it.each([undefined, 0, 200, 400, 401, 403, 408, 429, 500, 502, 503, 504])("is false for %s", (status) => {
    expect(isMissingEndpointStatus(status)).toBe(false);
  });
});
