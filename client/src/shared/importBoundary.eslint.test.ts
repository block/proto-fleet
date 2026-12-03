// @vitest-environment node
// Uses the ESLint programmatic API plus Node's fs/path, which the default jsdom
// environment polyfills with browser shims — force Node for this file.
import { describe, expect, it } from "vitest";
import { createImportBoundaryProbe } from "@/tests/eslintProbe";

// Guards the `no-restricted-imports` boundary in eslint.config.js that keeps
// src/shared free of imports from the two applications. No file in src/shared
// has such an import, so a glob change that stops the rule would otherwise go
// unnoticed. These tests lint synthetic snippets through the real config.

const boundaryViolations = createImportBoundaryProbe("shared must not import from protoOS or protoFleet");

describe("shared layer boundary (eslint no-restricted-imports)", () => {
  it.each([
    "@/protoOS/store",
    "@/protoOS",
    "@/protoFleet/api/useOnboardedStatus",
    "@/protoFleet",
    "../../protoOS/store",
    "../../protoOS",
    "../../protoFleet/api/useOnboardedStatus",
    "../../protoFleet",
  ])("rejects a shared import of %s", async (specifier) => {
    const violations = await boundaryViolations(
      `import value from "${specifier}";\n`,
      "src/shared/components/__boundaryProbe__.tsx",
    );
    expect(violations).toHaveLength(1);
  });

  it.each(["@/shared/components/Button", "../Button"])("allows a shared import of %s", async (specifier) => {
    const violations = await boundaryViolations(
      `import Button from "${specifier}";\n`,
      "src/shared/components/__boundaryProbe__.tsx",
    );
    expect(violations).toHaveLength(0);
  });

  it("does not apply the shared rule to application code", async () => {
    const violations = await boundaryViolations(
      `import { useMinerStore } from "@/protoOS/store";\n`,
      "src/protoOS/components/__boundaryProbe__.tsx",
    );
    expect(violations).toHaveLength(0);
  });
});
