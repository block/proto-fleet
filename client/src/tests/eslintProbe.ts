import { ESLint } from "eslint";
import { existsSync } from "fs";
import { dirname, resolve } from "path";
import { fileURLToPath } from "url";

// Walk up from this file to locate the client dir that owns eslint.config.js,
// so the probe works regardless of the vitest `root` / cwd setting.
const findClientRoot = () => {
  let dir = dirname(fileURLToPath(import.meta.url));
  for (let i = 0; i < 8; i++) {
    if (existsSync(resolve(dir, "eslint.config.js"))) return dir;
    const parent = dirname(dir);
    if (parent === dir) break;
    dir = parent;
  }
  throw new Error("Could not locate eslint.config.js above the test helper");
};

let eslint: ESLint | undefined;

/**
 * Makes a function that lints a code sample through the real ESLint
 * configuration, as if the sample were the file at `filePath`. The function
 * returns the `no-restricted-imports` messages that contain `message`.
 *
 * A test file that uses the probe must start with the comment
 * `// @vitest-environment node`, because ESLint needs the Node file system.
 */
export const createImportBoundaryProbe = (message: string) => async (code: string, filePath: string) => {
  if (!eslint) {
    const clientRoot = findClientRoot();
    eslint = new ESLint({ cwd: clientRoot, overrideConfigFile: resolve(clientRoot, "eslint.config.js") });
  }
  const [result] = await eslint.lintText(code, { filePath });
  return result.messages.filter((m) => m.ruleId === "no-restricted-imports" && m.message.includes(message));
};
