import eslint from "@eslint/js";
import { fixupPluginRules } from "@eslint/compat";
import typescriptEslint from "@typescript-eslint/eslint-plugin";
import typescriptEslintParser from "@typescript-eslint/parser";
import importX from "eslint-plugin-import-x";
import jsxA11y from "eslint-plugin-jsx-a11y";
import playwright from "eslint-plugin-playwright";
import prettier from "eslint-plugin-prettier";
import eslintConfigPrettier from "eslint-config-prettier";
import react from "eslint-plugin-react";
import reactHooks from "eslint-plugin-react-hooks";
import reactRefresh from "eslint-plugin-react-refresh";
import storybook from "eslint-plugin-storybook";
import globals from "globals";
import path from "path";
import { fileURLToPath } from "url";

const __filename = fileURLToPath(import.meta.url); // get the resolved path to the file
const __dirname = path.dirname(__filename); // get the name of the directory

export default [
  // global ignores
  {
    ignores: [
      "**/dist/**",
      "**/storybook-static/**",
      "scripts/**",
      "**/playwright-report/**",
      "**/test-results/**",
      "**/api/adapters/*/generated/**",
    ],
  },
  eslint.configs.recommended,
  {
    files: ["**/*.ts", "**/*.tsx"],
    languageOptions: {
      ecmaVersion: "latest",
      globals: {
        ...globals.browser,
      },
      parser: typescriptEslintParser,
      parserOptions: {
        ecmaVersion: "latest",
        sourceType: "module",
        tsconfigRootDir: __dirname,
      },
    },
    linterOptions: {
      // Pre-existing `eslint-disable ... react-hooks/refs` and
      // `react-hooks/immutability` comments are left in place while those
      // rules remain off (see below). They become unused-directives in that
      // state, so silence the check until those rules are turned back on via
      // their follow-up adoption issues.
      reportUnusedDisableDirectives: "off",
    },
    plugins: {
      "import-x": importX,
      "jsx-a11y": jsxA11y,
      react,
      "react-hooks": fixupPluginRules(reactHooks),
      "react-refresh": reactRefresh,
      storybook,
      "@typescript-eslint": typescriptEslint,
      prettier,
    },
    rules: {
      ...reactHooks.configs.recommended.rules,
      // React Compiler rules added to the `recommended` preset in
      // eslint-plugin-react-hooks 7.1. The rules listed below remain
      // disabled and are being adopted incrementally via follow-up issues.
      "react-hooks/refs": "off",
      "react-hooks/immutability": "off",
      "no-unused-vars": "off",
      "@typescript-eslint/no-unused-vars": [
        "error",
        {
          argsIgnorePattern: "^_",
          varsIgnorePattern: "^_",
          caughtErrorsIgnorePattern: "^_",
        },
      ],
      "react-refresh/only-export-components": ["warn", { allowConstantExport: true }],
      "react/jsx-no-leaked-render": ["error", { validStrategies: ["ternary"] }],
      quotes: ["error", "double"],
      "no-console": ["error", { allow: ["warn", "error"] }],
      "import-x/no-unresolved": "off",
      "sort-imports": [
        "error",
        {
          ignoreCase: true,
          ignoreDeclarationSort: true,
        },
      ],
      "import-x/order": [
        "error",
        {
          groups: ["external", "builtin", "internal", "parent", "sibling", "index"],
          pathGroups: [
            {
              pattern: "motion/react",
              group: "external",
              position: "before",
            },
            {
              pattern: "react",
              group: "external",
              position: "before",
            },
            {
              pattern: "react-router-dom",
              group: "external",
              position: "before",
            },
            {
              pattern: "react-dom/client",
              group: "external",
              position: "before",
            },
            {
              pattern: "recharts",
              group: "external",
              position: "before",
            },
            {
              pattern: "tailwindcss/resolveConfig",
              group: "external",
              position: "before",
            },
            {
              pattern: "clsx",
              group: "external",
              position: "before",
            },
            {
              pattern: "@testing-library/react",
              group: "external",
              position: "before",
            },
            {
              pattern: "vitest",
              group: "external",
              position: "before",
            },
          ],
          pathGroupsExcludedImportTypes: ["internal"],
          alphabetize: {
            order: "asc",
            caseInsensitive: true,
          },
        },
      ],
      "prettier/prettier": "error",
    },
  },
  {
    files: ["src/shared/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          patterns: [
            {
              // The `**/` globs match the `@/` alias and relative paths (../../protoOS/…).
              group: ["**/protoOS", "**/protoOS/**", "**/protoFleet", "**/protoFleet/**"],
              message:
                "shared must not import from protoOS or protoFleet. Pass app data through props, or move the code into the app.",
            },
          ],
        },
      ],
    },
  },
  {
    files: ["src/protoFleet/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          patterns: [
            {
              group: ["@/protoOS", "@/protoOS/**"],
              message: "protoFleet must not import from protoOS. Move shared code into src/shared.",
            },
          ],
        },
      ],
    },
  },
  {
    // The ProtoFleet `api` and `store` layers are below the features. The options
    // of this object replace the options of the ProtoFleet object above, so this
    // object repeats the protoOS pattern.
    files: ["src/protoFleet/api/**/*.{ts,tsx}", "src/protoFleet/store/**/*.{ts,tsx}"],
    // This test renders a feature component to examine how the hook and the
    // component work together.
    ignores: ["src/protoFleet/api/useReleaseChannels.test.tsx"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          patterns: [
            {
              group: ["@/protoOS", "@/protoOS/**"],
              message: "protoFleet must not import from protoOS. Move shared code into src/shared.",
            },
            {
              // Matches a `features` path segment that comes directly after `..` or
              // `protoFleet`. Thus it matches the `@/` alias and each relative
              // spelling (../features, ../../protoFleet/features, ./../features).
              // It does not match `@/shared/features`.
              regex: "(^|/)(\\.\\.|protoFleet)(/\\.)*/features(/|$)",
              message:
                "The protoFleet api and store layers must not import from features. Move the code down to api, utils, or constants.",
            },
          ],
        },
      ],
    },
  },
  {
    files: ["src/protoOS/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          patterns: [
            {
              group: ["@/protoFleet", "@/protoFleet/**"],
              message: "protoOS must not import from protoFleet. Move shared code into src/shared.",
            },
            {
              // A generated MDK client is private to its adapter. Import through the
              // adapter's public barrel (e.g. @/protoOS/api/adapters/mdkV1) instead.
              // The owning adapter reaches its own client via relative paths
              // (./generated/…), which these globs do not match.
              group: ["@/protoOS/api/adapters/*/generated", "@/protoOS/api/adapters/*/generated/**"],
              message:
                "Generated MDK clients are private to their adapter. Import through the adapter barrel (e.g. @/protoOS/api/adapters/mdkV1), not its generated/ folder.",
            },
          ],
        },
      ],
    },
  },
  {
    // ProtoFleet and ProtoOS also run on HTTP, where browsers do not supply
    // crypto.randomUUID(). crypto.getRandomValues() is available there.
    files: ["src/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-syntax": [
        "error",
        {
          selector: "MemberExpression[property.name='randomUUID']",
          message: "crypto.randomUUID() is not available on HTTP installations. Use newUUID from @/shared/utils/uuid.",
        },
      ],
    },
  },
  {
    files: ["e2eTests/**/*.ts"],
    languageOptions: {
      ecmaVersion: "latest",
      globals: {
        ...globals.node,
      },
      parser: typescriptEslintParser,
      parserOptions: {
        ecmaVersion: "latest",
        sourceType: "module",
      },
    },
    plugins: {
      "@typescript-eslint": typescriptEslint,
      playwright,
      prettier,
    },
    rules: {
      ...typescriptEslint.configs.recommended.rules,
      ...playwright.configs["flat/recommended"].rules,
      quotes: ["error", "double"],
      semi: ["error", "always"],
      "@typescript-eslint/no-unused-vars": ["warn", { argsIgnorePattern: "^_" }],
      "prettier/prettier": "error",
    },
  },
  {
    files: ["e2eTests/**/*.spec.ts"],
    rules: {
      "playwright/expect-expect": "off",
    },
  },
  eslintConfigPrettier,
];
