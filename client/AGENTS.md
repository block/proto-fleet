# Client guidance

- `src/shared/` cannot import from `src/protoOS/` or `src/protoFleet/`;
  the two apps cannot import from each other. Shared hooks, stores, and API
  clients must be app-neutral. The ProtoOS embedding exception below is the
  only exception to this rule. Do not disable lint rules for other cross-app imports.
- No new `console.log` in production code. The logger in
  `src/shared/utils/version.ts` is intentional; `console.error` is fine.
  Do not suppress `no-console` to introduce logging.
- New routes require coordinated edits to `routePrefetch.ts` (factory and
  tier) and `router.tsx` (`lazy()` wrapper). Follow the top-of-file runbook in
  the relevant app's `routePrefetch.ts`.
- For Playwright coverage, use the
  [E2E skill](../.agents/skills/proto-fleet-playwright-e2e/SKILL.md).
  The root AGENTS.md snapshot replacement approval rule applies to all
  refresh/overwrite commands, including commands suggested by test failures.
- Before completing frontend changes, use the
  [frontend consistency review skill](../.agents/skills/frontend-consistency-review/SKILL.md) to check
  existing design patterns, shared code reuse, and unnecessary UI content.
  Explicit review requests stay read-only.
- Storybook titles use only `Foundation`, `Shared`, `Proto Fleet`, or `Proto OS`
  as their root. Follow [Storybook organization](README.md#storybook-organization)
  for ownership, feature grouping, and Design Drift examples.

Use [README.md](README.md) for client architecture and development commands.

## ProtoOS embedding exception

ProtoFleet can import the ProtoOS embedding interfaces to host its miner and
module views. This includes route exports and route prefetch, the
`MinerHostingProvider`, and the Fleet adapter's public exports and plain-data
source types. This exception applies to the Fleet integration code:
`router.tsx`, `routePrefetch.ts`, `EmbeddedDeviceWrapper`,
`AccountModuleView`, and `accountModuleSource`.

Use an import-specific `eslint-disable-next-line no-restricted-imports` (or
`eslint-disable-line`) with a reason that identifies the ProtoOS embedding.
Keep the ESLint boundary rule enabled elsewhere; do not use file-wide disables.

Fleet owns account selection, authorization, and its API clients. Pass data and
callbacks through the embedding interfaces. Do not use this exception to import
ProtoOS stores, internal hooks, or individual feature components into Fleet.
It does not permit ProtoOS to import Fleet code, or shared code to import either
app. A new embedding interface or integration location needs an explicit review
of this boundary.
