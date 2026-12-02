// @vitest-environment node
// Uses the ESLint programmatic API plus Node's fs/path, which the default jsdom
// environment polyfills with browser shims — force Node for this file.
import { describe, expect, it } from "vitest";
import { createImportBoundaryProbe } from "@/tests/eslintProbe";

// Guards the `no-restricted-imports` boundary in eslint.config.js that keeps
// the ProtoFleet `api` and `store` layers free of imports from the features.
// No production file in these layers has such an import, so a pattern change
// that stops the rule would otherwise go unnoticed. These tests lint synthetic
// snippets through the real config.

const featureViolations = createImportBoundaryProbe("api and store layers must not import from features");
const protoOSViolations = createImportBoundaryProbe("protoFleet must not import from protoOS");

const importOf = (specifier: string) => `import value from "${specifier}";\n`;

describe("ProtoFleet api and store layer boundary (eslint no-restricted-imports)", () => {
  it.each([
    ["@/protoFleet/features/energy/curtailmentState", "src/protoFleet/api/__boundaryProbe__.ts"],
    ["@/protoFleet/features", "src/protoFleet/api/__boundaryProbe__.ts"],
    ["../features/energy/curtailmentState", "src/protoFleet/api/__boundaryProbe__.ts"],
    ["../features", "src/protoFleet/api/__boundaryProbe__.ts"],
    ["@/protoFleet/features/auth/session", "src/protoFleet/store/hooks/__boundaryProbe__.ts"],
    ["../../features/auth/session", "src/protoFleet/store/hooks/__boundaryProbe__.ts"],
    ["../features/auth/session", "src/protoFleet/store/__boundaryProbe__.ts"],
  ])("rejects an import of %s in %s", async (specifier, filePath) => {
    expect(await featureViolations(importOf(specifier), filePath)).toHaveLength(1);
  });

  it.each([
    "@/protoFleet/utils/minerTarget",
    "@/protoFleet/api/clients",
    "@/shared/features/toaster",
    "./clients",
    "../store",
  ])("allows an import of %s in the api layer", async (specifier) => {
    expect(await featureViolations(importOf(specifier), "src/protoFleet/api/__boundaryProbe__.ts")).toHaveLength(0);
  });

  it("does not apply the rule to other ProtoFleet layers", async () => {
    const code = importOf("@/protoFleet/features/energy/curtailmentState");
    expect(await featureViolations(code, "src/protoFleet/components/__boundaryProbe__.tsx")).toHaveLength(0);
    expect(await featureViolations(code, "src/protoFleet/features/alerts/__boundaryProbe__.tsx")).toHaveLength(0);
  });

  it("does not apply the rule to the test file that has the exception", async () => {
    const code = importOf("@/protoFleet/features/settings/components/ReleaseChannels/behaviorUtils");
    expect(await featureViolations(code, "src/protoFleet/api/useReleaseChannels.test.tsx")).toHaveLength(0);
  });

  it.each([
    "src/protoFleet/api/__boundaryProbe__.ts",
    "src/protoFleet/store/hooks/__boundaryProbe__.ts",
    "src/protoFleet/api/useReleaseChannels.test.tsx",
  ])("keeps the protoOS boundary in %s", async (filePath) => {
    expect(await protoOSViolations(importOf("@/protoOS/store"), filePath)).toHaveLength(1);
  });
});
