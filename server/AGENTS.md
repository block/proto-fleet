# Server guidance

- From `server/`, use `just test-db <package> -run <pattern>` for a Go test that needs PostgreSQL or TimescaleDB.
  This includes tests that call `testutil.GetTestDB` or `dbtest.GetTestDB` through a helper.
  Use `go test` directly when the test does not need a database.
  See the [server test instructions](../CONTRIBUTING.md#server) for setup and cleanup.
- Prepared statements only: all database access goes through sqlc. After schema
  and query edits, run the appropriate command from the
  [generation skill](../.agents/skills/code-generation/SKILL.md) at the repo root.
  Test fixtures may use direct SQL to create test data, inject invalid state,
  and check persisted results. Use SQL parameters for values. Production code
  must use sqlc.
- Before editing existing migrations, use the
  [migration skill](../.agents/skills/migration-immutability/SKILL.md).
- Name new unique constraints and indexes using the
  [migration naming convention](../docs/development/migrations.md#constraint-and-index-names).
- SDK proto changes follow [proto contract guidance](../proto/AGENTS.md).
- Every `uid:` under `monitoring/grafana/` must be at most 40 characters.
  One overlong UID aborts provisioning of all alerting files. Keep each
  `proto_fleet_rule_uid` label equal to its rule's UID.

Use [README.md](README.md) for architecture and the local `justfile` for
server commands. Go dependency changes follow the root dependency guide.
