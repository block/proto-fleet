import { describe, expect, test } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { errorMessage } from "./errorMessage";

const FALLBACK = "The request did not complete.";

describe("errorMessage", () => {
  test("reads the message of an adapter error", () => {
    expect(errorMessage({ status: 500, error: { message: "Fan fault" } }, FALLBACK)).toBe("Fan fault");
  });

  test("reads the message of a Connect error without the code prefix", () => {
    const error = new ConnectError("name is in use", Code.AlreadyExists);
    expect(error.message).toBe("[already_exists] name is in use");
    expect(errorMessage(error, FALLBACK)).toBe("name is in use");
  });

  test("reads the message of a plain error", () => {
    expect(errorMessage(new Error("offline"), FALLBACK)).toBe("offline");
  });

  test("prefers the adapter message", () => {
    expect(errorMessage({ error: { message: "inner" }, message: "outer" }, FALLBACK)).toBe("inner");
  });

  test.each([undefined, null, "text", 42, {}, { error: {} }, { error: { message: "" } }, new Error("")])(
    "returns the fallback for %j",
    (error) => {
      expect(errorMessage(error, FALLBACK)).toBe(FALLBACK);
    },
  );
});
