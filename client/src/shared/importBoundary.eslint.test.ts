// @vitest-environment node
// Uses the ESLint programmatic API plus Node's fs/path, which the default jsdom
// environment polyfills with browser shims — force Node for this file.
import { beforeAll, describe, expect, it } from "vitest";
import { ESLint } from "eslint";
import { existsSync } from "fs";
import { dirname, resolve } from "path";
import { fileURLToPath } from "url";

// Guards the `no-restricted-imports` boundary in eslint.config.js that keeps
// src/shared free of imports from the two applications. No file in src/shared
// has such an import, so a glob change that stops the rule would otherwise go
// unnoticed. These tests lint synthetic snippets through the real config.

// Walk up from this file to locate the client dir that owns eslint.config.js,
// so the test works regardless of the vitest `root` / cwd setting.
const findClientRoot = () => {
  let dir = dirname(fileURLToPath(import.meta.url));
  for (let i = 0; i < 8; i++) {
    if (existsSync(resolve(dir, "eslint.config.js"))) return dir;
    const parent = dirname(dir);
    if (parent === dir) break;
    dir = parent;
  }
  throw new Error("Could not locate eslint.config.js above the test file");
};

const BOUNDARY_MESSAGE = "shared must not import from protoOS or protoFleet";

let eslint: ESLint;

const boundaryViolations = async (code: string, filePath: string) => {
  const [result] = await eslint.lintText(code, { filePath });
  return result.messages.filter((m) => m.ruleId === "no-restricted-imports" && m.message.includes(BOUNDARY_MESSAGE));
};

describe("shared layer boundary (eslint no-restricted-imports)", () => {
  beforeAll(() => {
    const clientRoot = findClientRoot();
    eslint = new ESLint({
      cwd: clientRoot,
      overrideConfigFile: resolve(clientRoot, "eslint.config.js"),
    });
  });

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
