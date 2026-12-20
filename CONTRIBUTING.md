# Contributing to Proto Fleet

Thank you for your interest in contributing to Proto Fleet! This guide covers the development workflows and conventions used in this project.

## Technical Writing

Use ASD-STE100 (Simplified Technical English) for all technical communication.
This requirement applies to documentation, RFCs, plans, runbooks, PR titles and
descriptions, commit messages, issues, review comments, and technical status reports.

Apply the ASD-STE100 vocabulary and writing rules:

- Use short, direct sentences. Give each sentence one main idea.
- Use the active voice. Use the imperative form for instructions.
- Keep procedural sentences to 20 words or fewer. Keep descriptive sentences
  to 25 words or fewer.
- Use the same term for the same meaning. Define unfamiliar abbreviations.
- Keep commands, code, identifiers, file paths, URLs, and quoted source text exact.
  Use necessary technical names and technical verbs consistently.

Check new and revised text against ASD-STE100 before you submit it.

## Reporting Issues

We use GitHub issue templates to keep reports consistent and actionable. When you open a new issue you will see an issue chooser with these options:

- **Bug Report** — something is broken or behaving unexpectedly
- **Feature Request** — suggest a new feature or improvement
- **Miner Compatibility Issue** — report a problem with a specific miner model or firmware version

If you have a question or want to start a discussion, head to [GitHub Discussions](https://github.com/block/proto-fleet/discussions) instead. For security vulnerabilities, follow the process described in [SECURITY.md](SECURITY.md).

## Development Setup

Start with the [README](README.md) for the basic development flow, then use the details here for contributor-specific setup requirements.

### Hermit Setup

If you use Hermit, activate the managed toolchain and install project dependencies:

```bash
source ./bin/activate-hermit
just setup
```

After your toolchain is ready, install Git hooks:

```bash
just install-hooks
```

### Non-Hermit Setup

If you are not using Hermit, install the required toolchain yourself before running project tasks. The repository recipes and hooks expect these binaries to be available in `PATH` as needed:

- `just` for top-level and per-project task runners
- `go` for server and Go plugin workflows
- `node` and `npm` for client setup, linting, testing, and Storybook
- `buf` for protobuf linting and generation
- `lefthook` for Git hook installation
- `golangci-lint` for Go linting and pre-push checks
- `goimports` for Go formatting and code generation follow-up
- `sqlc` for generating server query bindings
- `migrate` for creating and running database migrations

Python-specific tooling depends on the files you change:

- `packages/proto-python-gen`: `cd packages/proto-python-gen && just setup-dev`
- `server/sdk/v1/python`: `cd server/sdk/v1/python && just setup`
- `plugin/example-python` and other Python paths: install `ruff` in `PATH`, or set `PROTO_FLEET_RUFF=/path/to/ruff`

## Git Hooks

Install Git hooks with:

```bash
just install-hooks
```

If `lefthook` is not installed, `just install-hooks` will fail. Hermit users can run `source ./bin/activate-hermit` first to make `lefthook` available. Non-Hermit users need to install `lefthook` manually, then rerun `just install-hooks`.

### Python Hook Prerequisites

The pre-commit hooks run Ruff for staged Python files. Make sure the relevant Ruff environment is available before committing Python changes:

- `packages/proto-python-gen`: `cd packages/proto-python-gen && just setup-dev`
- `server/sdk/v1/python`: `cd server/sdk/v1/python && just setup`
- `plugin/example-python`: install `ruff` in `PATH`, or set `PROTO_FLEET_RUFF=/path/to/ruff`
- Other Python paths: install `ruff` in `PATH`, or set `PROTO_FLEET_RUFF=/path/to/ruff`

### Pre-Push Checks

The pre-push hook runs checks selected from committed, staged, unstaged, and
untracked files. It always checks diff whitespace, then routes affected paths to:

- Protobuf linting
- Client linting and TypeScript typechecking
- Server linting
- Proto plugin linting
- Antminer plugin linting
- Developer-workflow configuration and shared-agent-skill parity tests

Run targeted tests while editing. When pushing, let the enabled pre-push
hook run `just check-changed` as the final broad changed-path validation;
do not run the same command manually immediately before pushing. For
local-only completion, run `just check-changed` manually once edits are
complete. The hook does not replace relevant targeted tests. Repeat passing
checks only after relevant inputs change or a new concern appears, and keep
hooks enabled on every push. If a hook fails, fix the failure and retry with
hooks enabled.

## Git Workflow

### Planning and Documentation

Keep implementation plans, TDDs, PRDs, and task scratchpads out of Git.
Use issue/PR discussions, external documents, or ignored local
`docs/plans/` files for planning. Commit maintained documentation that describes
the current system, such as architecture, API behavior, runbooks, and reusable
development guidance. When work ships, update those documents with the lasting
decisions and behavior.

RFCs remain committed under `docs/rfcs/` using the existing
[RFC process and template](docs/rfcs/README.md).

### Branch Naming

Create feature branches with descriptive names:

```bash
git checkout -b <username>/short-description
```

### Commit Messages

Follow [conventional commit](https://www.conventionalcommits.org/) format:

```bash
git commit -m "feat: add telemetry streaming to fleet UI

- Implement server-to-client streaming connection
- Add telemetry slice to fleet store
- Update MinerList to display live metrics"
```

Prefixes:

- `feat:` — New feature
- `fix:` — Bug fix
- `refactor:` — Code refactoring
- `docs:` — Documentation changes
- `test:` — Test additions or updates
- `chore:` — Build/tooling changes

### Pull Requests

Follow the [PR description standard](docs/development/pr-descriptions.md),
including the reviewable diff, architecture, diagrams, and validation evidence.
Scale the detail to the change while retaining the required structure.
Claude Code users can generate a conforming description with `/pr-describe`;
Codex users can run the same shared skill with `$pr-describe`.

## Cross-Component Workflows

### Adding a New API Endpoint

1. Define the API in the appropriate `.proto` file in `proto/`
2. Run `just gen-protos` from the repo root to regenerate TypeScript and Go code
   (see [Code Generation](#code-generation) for command selection)
3. Implement the server handler in `server/internal/handlers/`
4. Register the handler in `server/cmd/fleetd/main.go`
5. Create a client hook in `client/src/{app}/api/`
6. Update the Zustand store slice to consume the data
7. Commit proto definitions and all generated code together

### Making Database Schema Changes

1. Create a migration with `cd server && just db-migration-new shared_<name>`.
2. Write both up and down migrations in `server/migrations/current/`.
   Follow the [migration policy](docs/development/migrations.md) for
   existing-database upgrades. Name unique
   constraints and indexes using the
   [naming convention](docs/development/migrations.md#constraint-and-index-names).
3. Update queries in `server/sqlc/queries/` if needed
4. Run `just gen-db-queries` from the repo root to regenerate sqlc bindings
   (see [Code Generation](#code-generation) for command selection)
5. **Never modify, delete or renumber migrations merged to main or released.**
   Corrections use a new migration pair.

### Adding Features to the Client

1. Determine the target app: ProtoOS, ProtoFleet, or shared
2. Check `client/src/shared/components/` for existing reusable components
3. Place the feature in the appropriate `client/src/{app}/features/` directory
4. Create Storybook stories for new components
5. Write tests with Vitest and Testing Library

### Adding Business Logic to the Server

1. Add domain logic to the appropriate package in `internal/domain/`
2. Create a gRPC handler in `internal/handlers/`
3. Add tests for domain logic and handlers
4. Update stores in `internal/domain/stores/sqlstores/` if database access is needed

## Code Generation

Follow the [generation skill](.agents/skills/code-generation/SKILL.md) to
select the command for protobuf, SQL schema/query, Go generator input, or
generator configuration changes. Use full `just gen` for changes spanning
generators or their configuration. Validate affected consumers and commit
generated output together with its sources.

Never manually edit generated files in:

- `client/src/protoOS/api/adapters/*/generated/`
- `client/src/protoFleet/api/generated/`
- `server/generated/`

## Component Boundaries

Maintain strict separation between applications:

- Code in `client/src/shared/` must not import from ProtoOS or ProtoFleet
- ProtoOS and ProtoFleet must not import from each other
- Server code is completely independent of client code

This ensures applications remain decoupled and shared code stays truly reusable.

## Go Workspace

The repository uses a Go workspace (`go.work`) for integrated development:

- The workspace includes the server, the Go plugins, `sdk/mdk`, and `tests/plugin-contract`. The simulators under `server/fake-*` are separate modules outside the workspace
- Changes across modules are immediately available without version bumps
- Both `go.work` and `go.work.sum` are committed to Git for reproducible builds
- Run `go work sync` after updating dependencies

## Testing

### Client

```bash
cd client
npm test                          # Run all tests
npx vitest run <pattern>          # Run tests matching a pattern
npx vitest watch <pattern>        # Watch mode for a specific file
npm run storybook                 # Visual component testing
```

### Server

```bash
cd server
just test                         # Run all tests
just lint                         # Lint code
just test-db ./internal/domain/command -run '^TestStreamCommandBatchUpdatesChecksOrganization$'
```

Use `just test-db` for Go tests that need TimescaleDB. It requires Docker
Compose 2.24.4 or later. Each worktree gets its own container, volume, and
loopback port. The first run builds the image and starts PostgreSQL. Later
runs reuse the database. Pass ordinary `go test` arguments, including
`-race`, `-count=1`, or `-json`. Use `just test-db-down` from `server/`
to remove that worktree's test database when you finish. If you removed a
worktree before you ran `just test-db-down`, use `just test-db-prune` to
remove the databases of all removed worktrees.

For tests that do not use a database, run `go test <package> -run <pattern>`.

### E2E Tests

```bash
cd server
go test -tags=e2e ./e2e           # Run e2e tests (requires docker-compose)
```

See `server/e2e/README.md` for the full e2e testing guide.
