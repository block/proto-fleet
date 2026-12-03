// @vitest-environment node
// Uses the ESLint programmatic API plus Node's fs/path, which the default jsdom
// environment polyfills with browser shims — force Node for this file.
import { describe, expect, it } from "vitest";
import { posix } from "path";
import { createImportBoundaryProbe } from "@/tests/eslintProbe";

// Guards the `no-restricted-imports` boundary in eslint.config.js that keeps
// the ProtoFleet `api` and `store` layers free of imports from the features.
// No production file in these layers has such an import, so a pattern change
// that stops the rule would otherwise go unnoticed. These tests lint synthetic
// snippets through the real config.

const featureViolations = createImportBoundaryProbe("api and store layers must not import from features");
const protoOSViolations = createImportBoundaryProbe("protoFleet must not import from protoOS");

const importOf = (specifier: string) => `import value from "${specifier}";\n`;

// The path that an import in the file `filePath` resolves to. The rule
// examines only the text of the import, so each spelling of a path into the
// features needs a probe.
const resolvedPath = (specifier: string, filePath: string) =>
  specifier.startsWith("@/")
    ? posix.normalize(`src/${specifier.slice(2)}`)
    : posix.join(posix.dirname(filePath), specifier);
const FEATURES_PATH = /^src\/protoFleet\/features(\/|$)/;

const API_FILE = "src/protoFleet/api/__boundaryProbe__.ts";
const STORE_FILE = "src/protoFleet/store/__boundaryProbe__.ts";
const STORE_HOOKS_FILE = "src/protoFleet/store/hooks/__boundaryProbe__.ts";

describe("ProtoFleet api and store layer boundary (eslint no-restricted-imports)", () => {
  it.each([
    // The `@/` alias.
    ["@/protoFleet/features/energy/curtailmentState", API_FILE],
    ["@/protoFleet/features", API_FILE],
    ["@/protoFleet/features/auth/session", STORE_HOOKS_FILE],
    // A relative path that goes up to the `protoFleet` folder.
    ["../features/energy/curtailmentState", API_FILE],
    ["../features", API_FILE],
    ["../../features/auth/session", STORE_HOOKS_FILE],
    ["../features/auth/session", STORE_FILE],
    // A relative path that goes above the `protoFleet` folder and names it again.
    ["../../protoFleet/features/energy/curtailmentState", API_FILE],
    ["../../protoFleet/features", API_FILE],
    ["../../../protoFleet/features/auth/session", STORE_HOOKS_FILE],
    ["../../../src/protoFleet/features/energy/curtailmentState", API_FILE],
    // A path that is not in its shortest form.
    ["./../features/energy/curtailmentState", API_FILE],
    [".././features/energy/curtailmentState", API_FILE],
    ["../api/../features/energy/curtailmentState", API_FILE],
    ["@/protoFleet/api/../features/energy/curtailmentState", API_FILE],
  ])("rejects an import of %s in %s", async (specifier, filePath) => {
    expect(resolvedPath(specifier, filePath)).toMatch(FEATURES_PATH);
    expect(await featureViolations(importOf(specifier), filePath)).toHaveLength(1);
  });

  it.each([
    "@/protoFleet/utils/minerTarget",
    "@/protoFleet/api/clients",
    "@/protoFleet/featuresConfig",
    "@/shared/features/toaster",
    "../../shared/features/toaster",
    "./clients",
    "./features/localModule",
    "../store",
  ])("allows an import of %s in the api layer", async (specifier) => {
    expect(resolvedPath(specifier, API_FILE)).not.toMatch(FEATURES_PATH);
    expect(await featureViolations(importOf(specifier), API_FILE)).toHaveLength(0);
  });

  it("rejects a re-export from the features", async () => {
    const code = `export { curtailmentState } from "../../protoFleet/features/energy/curtailmentState";\n`;
    expect(await featureViolations(code, API_FILE)).toHaveLength(1);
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

  it.each([API_FILE, STORE_HOOKS_FILE, "src/protoFleet/api/useReleaseChannels.test.tsx"])(
    "keeps the protoOS boundary in %s",
    async (filePath) => {
      expect(await protoOSViolations(importOf("@/protoOS/store"), filePath)).toHaveLength(1);
    },
  );
});
