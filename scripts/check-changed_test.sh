#!/usr/bin/env bash
set -euo pipefail

lefthook validate

lefthook_config="$(lefthook dump --format json)"

# Git exports repository-local environment variables to hooks. Clear them before
# creating fixture repositories so their commands cannot target the caller's repo.
while IFS= read -r git_env; do
  unset "$git_env"
done < <(git rev-parse --local-env-vars)

test_tmp="$(mktemp -d)"
trap 'rm -rf "$test_tmp"' EXIT
rename_safe_diffs="$(
  jq -r '."changed-checks".files' <<<"$lefthook_config" |
    awk '/changed_paths( |$)/ { count++ } END { print count + 0 }'
)"
if [ "$rename_safe_diffs" -ne 3 ]; then
  echo "Changed-path routing must collect both sides of renames" >&2
  exit 1
fi

if ! jq -r '."changed-checks".files' <<<"$lefthook_config" |
  grep -q '\$1 == "D" { deleted = 1 }'; then
  echo "Changed-path routing must detect deleted files" >&2
  exit 1
fi

deletion_fixture="$test_tmp/deletion-routing"
mkdir -p "$deletion_fixture/repo"
git -C "$deletion_fixture/repo" init -q
touch "$deletion_fixture/repo/justfile" "$deletion_fixture/repo/deleted.txt"
git -C "$deletion_fixture/repo" add justfile deleted.txt
git -C "$deletion_fixture/repo" \
  -c user.name='Developer Workflow Test' \
  -c user.email='developer-workflow-test@example.com' \
  commit -qm 'fixture base'
git -C "$deletion_fixture/repo" rm -q deleted.txt
git -C "$deletion_fixture/repo" \
  -c user.name='Developer Workflow Test' \
  -c user.email='developer-workflow-test@example.com' \
  commit -qm 'delete fixture file'

{
  cat <<'YAML'
glob_matcher: doublestar
changed-checks:
  files: |
YAML
  jq -r '."changed-checks".files' <<<"$lefthook_config" | sed 's/^/    /'
  cat <<'YAML'
  commands:
    deletion-sentinel:
      glob: "justfile"
      run: touch deletion-routed
YAML
} > "$deletion_fixture/lefthook.yml"

(
  cd "$deletion_fixture/repo"
  CHECK_CHANGED_BASE=HEAD~1 \
    LEFTHOOK_CONFIG="$deletion_fixture/lefthook.yml" \
    lefthook run changed-checks
)
if [ ! -f "$deletion_fixture/repo/deletion-routed" ]; then
  echo "Deletion-only changes did not run changed-path checks" >&2
  exit 1
fi

for job in plugin-proto-lint plugin-antminer-lint; do
  for shared_path in server/go.mod server/go.sum 'server/sdk/**'; do
    if ! jq -e --arg job "$job" --arg path "$shared_path" \
      '."changed-checks".commands[$job].glob | index($path)' \
      <<<"$lefthook_config" >/dev/null; then
      echo "$job does not run for shared dependency: $shared_path" >&2
      exit 1
    fi
  done
done

ci_global_paths=()
while IFS= read -r global_path; do
  ci_global_paths+=("$global_path")
done < <(awk '
  /^global: &global$/ { capture = 1; next }
  capture && /^[^[:space:]]/ { exit }
  capture && /^  - / { sub(/^  - /, ""); gsub(/^"|"$/, ""); print }
' .github/path-filters.yml)

if [ "${#ci_global_paths[@]}" -eq 0 ]; then
  echo "CI global path filter is empty or could not be parsed" >&2
  exit 1
fi

for job in protobuf-lint client-check server-lint plugin-proto-lint plugin-antminer-lint; do
  for global_path in "${ci_global_paths[@]}"; do
    if ! jq -e --arg job "$job" --arg path "$global_path" \
      '."changed-checks".commands[$job].glob | index($path)' \
      <<<"$lefthook_config" >/dev/null; then
      echo "$job does not run for CI-global path: $global_path" >&2
      exit 1
    fi
  done
done

# The global list does not include all workflows. Thus each filter must list
# the workflow that the gate calls for it, and each composite action that the
# workflow uses. If not, a change to that file does not start the job.
ci_filter_paths() {
  awk -v filter="$1" '
    $0 == filter ":" { capture = 1; next }
    capture && /^[^[:space:]]/ { exit }
    capture && /^  - / { sub(/^  - /, ""); gsub(/^"|"$/, ""); print }
  ' .github/path-filters.yml
}

gated_workflows="$(awk '
  /^  [a-z0-9-]+:$/ { filter = ""; next }
  match($0, /needs\.changes\.outputs\.[a-z_]+ == /) { filter = substr($0, RSTART + 22, RLENGTH - 26) }
  filter != "" && /^    uses: [.$]\/\.github\/workflows\// { sub(/^    uses: [.$]\//, ""); print filter, $0 }
' .github/workflows/pr-gate.yml)"
if [ -z "$gated_workflows" ]; then
  echo "PR Gate jobs with a path filter could not be parsed" >&2
  exit 1
fi

checked_actions=0
while read -r filter workflow; do
  filter_paths="$(ci_filter_paths "$filter")"
  if ! grep -qxF "$workflow" <<<"$filter_paths"; then
    echo "CI filter '$filter' does not list its workflow: $workflow" >&2
    exit 1
  fi
  while IFS= read -r action; do
    if ! grep -qxF "$action/**" <<<"$filter_paths" \
      && ! printf '%s\n' "${ci_global_paths[@]}" | grep -qxF "$action/**"; then
      echo "CI filter '$filter' does not list an action that $workflow uses: $action" >&2
      exit 1
    fi
    checked_actions=$((checked_actions + 1))
  done < <(grep -oE 'uses: (\./|\$/)\.github/actions/[a-z0-9-]+' "$workflow" | sed -E 's#^uses: (\./|\$/)##' | sort -u)
done <<<"$gated_workflows"
# An empty result means the parser no longer matches the `uses:` syntax.
if [ "$checked_actions" -eq 0 ]; then
  echo "No composite actions found in gated workflows; the uses: parser may be stale" >&2
  exit 1
fi

# The check above reads the workflows and the composite actions. Thus this test
# must run for each change to them. If not, a new `uses:` line passes the gate
# and the filter stays incorrect until a subsequent change to the filter file.
developer_workflow_paths="$(ci_filter_paths developer_workflows)"
for guard_input in '.github/workflows/**' '.github/actions/**'; do
  if ! grep -qxF "$guard_input" <<<"$developer_workflow_paths"; then
    echo "CI filter 'developer_workflows' does not list an input of this test: $guard_input" >&2
    exit 1
  fi
done

# Run the _client-init recipe in a fixture tree. Fake node and npm commands
# supply the host identity and record each install.
client_init_fixture="$test_tmp/client-init"
mkdir -p "$client_init_fixture/bin" "$client_init_fixture/tree/client"
cat > "$client_init_fixture/bin/node" <<'SH'
#!/usr/bin/env bash
case "$*" in
  --version) printf '%s\n' "$FAKE_NODE_VERSION" ;;
  '-p process.platform') printf '%s\n' "$FAKE_HOST_PLATFORM" ;;
  '-p process.arch') printf '%s\n' "$FAKE_HOST_ARCH" ;;
  -p\ *) printf '%s\n' "$FAKE_HOST_LIBC" ;;
  *) exit 1 ;;
esac
SH
cat > "$client_init_fixture/bin/npm" <<'SH'
#!/usr/bin/env bash
case "${1:-}" in
  --version) printf '%s\n' "$FAKE_NPM_VERSION" ;;
  config)
    [ "${2:-} ${3:-}" = 'list --json' ] || exit 1
    shift 3
    printf '%s\n' "$*" > "$CLIENT_INIT_FIXTURE/config-arguments"
    printf '{"arguments":"%s","config":"%s"}\n' "$*" "$FAKE_NPM_CONFIG"
    ;;
  clean-install)
    shift
    printf '%s\n' "$*" >> "$CLIENT_INIT_FIXTURE/installs"
    mkdir -p node_modules
    printf 'installed tree\n' > node_modules/.package-lock.json
    ;;
  *) exit 1 ;;
esac
SH
chmod +x "$client_init_fixture/bin/node" "$client_init_fixture/bin/npm"

# Hermit's just wrapper resets PATH. Export the fixture commands from the
# justfile so they take precedence after the wrapper starts the recipe.
cp "$PWD/justfile" "$client_init_fixture/justfile"
cat >> "$client_init_fixture/justfile" <<'JUST'

export PATH := env("CLIENT_INIT_FIXTURE") + "/bin:" + env("PATH")
JUST

(
  unset COREPACK_NPM_REGISTRY
  export CLIENT_INIT_FIXTURE="$client_init_fixture"
  export FAKE_NODE_VERSION=v1.0.0 FAKE_NPM_VERSION=1.0.0 FAKE_NPM_CONFIG=default
  export FAKE_HOST_PLATFORM=linux FAKE_HOST_ARCH=x64 FAKE_HOST_LIBC=glibc
  client_init_tree="$client_init_fixture/tree"
  client_init_stamp="$client_init_tree/.cache/client-deps/install-inputs.hash"
  client_init_tree_lock="$client_init_tree/client/node_modules/.package-lock.json"
  printf '{}\n' > "$client_init_tree/client/package.json"
  printf '{}\n' > "$client_init_tree/client/package-lock.json"
  : > "$client_init_tree/client/.npmrc"
  : > "$client_init_fixture/installs"

  # Run the recipe. Fail unless the number of recorded installs is "$1".
  expect_client_installs() {
    just --justfile "$client_init_fixture/justfile" --working-directory "$client_init_tree" \
      _client-init >/dev/null
    if [ "$(wc -l < "$client_init_fixture/installs" | tr -d '[:space:]')" -ne "$1" ]; then
      echo "Client dependency cache: $2" >&2
      exit 1
    fi
    if [ "$(tail -n 1 "$client_init_fixture/installs")" != "$(cat "$client_init_fixture/config-arguments")" ]; then
      echo "Client dependency config snapshot and install must use the same arguments" >&2
      exit 1
    fi
    if [ "$(sed -n '2p' "$client_init_stamp")" != "$(git hash-object "$client_init_tree_lock")" ]; then
      echo "Client dependency stamp does not record the installed tree" >&2
      exit 1
    fi
  }

  installs=1
  expect_client_installs "$installs" "the first run did not install"
  if [ "$(cat "$client_init_fixture/installs")" != '--include=dev --include=optional --dry-run=false' ]; then
    echo "Client install must include dev and optional dependencies" >&2
    exit 1
  fi
  expect_client_installs "$installs" "a run with no change installed again"

  for install_input in \
    client/package.json client/package-lock.json client/.npmrc \
    FAKE_NODE_VERSION FAKE_NPM_VERSION \
    FAKE_HOST_PLATFORM FAKE_HOST_ARCH FAKE_HOST_LIBC \
    FAKE_NPM_CONFIG COREPACK_NPM_REGISTRY; do
    previous_hash="$(sed -n '1p' "$client_init_stamp")"
    case "$install_input" in
      client/*) printf 'changed\n' >> "$client_init_tree/$install_input" ;;
      *) export "$install_input=changed" ;;
    esac
    installs=$((installs + 1))
    expect_client_installs "$installs" "a change of $install_input did not install"
    if [ "$(sed -n '1p' "$client_init_stamp")" = "$previous_hash" ]; then
      echo "Client dependency fingerprint omits: $install_input" >&2
      exit 1
    fi
  done
  if [ "$(tail -n 1 "$client_init_fixture/installs")" != '--include=dev --include=optional --dry-run=false --registry changed' ]; then
    echo "Client install must use the configured registry" >&2
    exit 1
  fi

  printf 'changed\n' >> "$client_init_tree_lock"
  installs=$((installs + 1))
  expect_client_installs "$installs" "a changed installed tree did not install"
  rm -rf "$client_init_tree/client/node_modules"
  installs=$((installs + 1))
  expect_client_installs "$installs" "a missing installed tree did not install"
)

/bin/bash -u -c 'registry_args=(); printf "%s" ${registry_args[@]+"${registry_args[@]}"}'

go_work_sync_recipe="$(just --dry-run --no-deps _go-work-sync 2>&1)"
plugin_build_recipe="$(just --dry-run --no-deps _build-go-plugins-cross linux arm64 server/plugins 2>&1)"
workspace_dependency_files=(go.work)
if [ -f go.work.sum ]; then
  workspace_dependency_files+=(go.work.sum)
fi
while IFS= read -r module_dir; do
  module_dir="${module_dir#./}"
  workspace_dependency_files+=("$module_dir/go.mod")
  if [ -f "$module_dir/go.sum" ]; then
    workspace_dependency_files+=("$module_dir/go.sum")
  fi
done < <(go work edit -json | jq -r '.Use[].DiskPath')

for dependency_file in "${workspace_dependency_files[@]}"; do
  if [[ "$go_work_sync_recipe" != *"$dependency_file"* ]]; then
    echo "Go workspace sync cache omits dependency: $dependency_file" >&2
    exit 1
  fi
  if [[ "$plugin_build_recipe" != *"$dependency_file"* ]]; then
    echo "Plugin build cache omits shared dependency: $dependency_file" >&2
    exit 1
  fi
done

if ! jq -e '.low_risk.deny_paths | index(".agents/**")' \
  .github/review-policy.json >/dev/null; then
  echo "Review policy must deny canonical agent skill changes from low-risk classification" >&2
  exit 1
fi

if ! diff -u \
  <(jq -r '."changed-checks".commands["developer-workflow-tests"].glob[]' <<<"$lefthook_config" | sort) \
  <(awk '
    /^developer_workflows:/ { capture = 1; next }
    capture && /^[^[:space:]]/ { exit }
    capture && /^  - / { sub(/^  - /, ""); gsub(/^"|"$/, ""); print }
  ' .github/path-filters.yml | sort); then
  echo "Local and CI developer workflow path routing must stay in sync" >&2
  exit 1
fi

if ! grep -q '^  developer-workflow-tests:' .github/workflows/pr-gate.yml \
  || ! grep -A16 '^  developer-workflow-tests:' .github/workflows/pr-gate.yml | grep -q 'just test-developer-workflows'; then
  echo "PR Gate must route canonical agent skill changes to developer workflow tests" >&2
  exit 1
fi

canonical_skill_names() {
  find "$1" -mindepth 1 -maxdepth 1 -type d -exec basename {} \; | sort
}

claude_skill_names() {
  local unexpected_entry
  unexpected_entry="$(
    find "$1" -mindepth 1 -maxdepth 1 \
      ! -type l ! -name '.DS_Store' -print -quit
  )"
  if [ -n "$unexpected_entry" ]; then
    echo "Claude skill entry is not a symlink: $unexpected_entry" >&2
    return 1
  fi
  find "$1" -mindepth 1 -maxdepth 1 -type l -exec basename {} \; | sort
}

parity_fixture="$test_tmp/skill-parity"
mkdir -p "$parity_fixture/.agents/skills/example" "$parity_fixture/.claude/skills"
ln -s ../../.agents/skills/example "$parity_fixture/.claude/skills/example"
touch "$parity_fixture/.claude/skills/.DS_Store"
diff -u \
  <(canonical_skill_names "$parity_fixture/.agents/skills") \
  <(claude_skill_names "$parity_fixture/.claude/skills")

mkdir "$parity_fixture/.claude/skills/copied-skill"
if claude_skill_names "$parity_fixture/.claude/skills" >/dev/null 2>&1; then
  echo "Claude skill parity accepts a non-symlink skill entry" >&2
  exit 1
fi
rmdir "$parity_fixture/.claude/skills/copied-skill"

diff -u \
  <(canonical_skill_names .agents/skills) \
  <(claude_skill_names .claude/skills)

for agent_skill in .agents/skills/*; do
  name="${agent_skill##*/}"
  claude_skill=".claude/skills/$name"
  if [ -L "$agent_skill" ] || [ ! -d "$agent_skill" ]; then
    echo "Canonical agent skill is not a directory: $agent_skill" >&2
    exit 1
  fi
  if ! grep -q "^name: $name$" "$agent_skill/SKILL.md"; then
    echo "Skill name does not match its directory: $agent_skill" >&2
    exit 1
  fi
  if [ ! -L "$claude_skill" ]; then
    echo "Claude skill is not a symlink: $claude_skill" >&2
    exit 1
  fi
  expected_target="../../.agents/skills/$name"
  if [ "$(readlink "$claude_skill")" != "$expected_target" ]; then
    echo "Claude skill does not link to its canonical definition: $claude_skill" >&2
    exit 1
  fi
  if [ ! -f "$claude_skill/SKILL.md" ]; then
    echo "Claude skill symlink does not resolve: $claude_skill" >&2
    exit 1
  fi
done

# The fleetnode UI-test recipes use the Compose project of `just dev`. If the
# overlay changes the render of a shared database or network, Compose recreates
# them and restarts the dev stack. The render does not need a Docker daemon.
dev_compose=(docker compose -f server/docker-compose.yaml)
ui_test_compose=("${dev_compose[@]}" -f server/docker-compose.fleetnode-ui-test.yaml)
if [ "$("${dev_compose[@]}" config --hash timescaledb)" != "$("${ui_test_compose[@]}" config --hash timescaledb)" ]; then
  echo "The fleetnode UI-test overlay must not change the timescaledb service of the dev stack" >&2
  exit 1
fi
if ! diff -u \
  <("${dev_compose[@]}" config --format json | jq '.networks."fleet-network"') \
  <("${ui_test_compose[@]}" config --format json | jq '.networks."fleet-network"'); then
  echo "The fleetnode UI-test overlay must not change fleet-network of the dev stack" >&2
  exit 1
fi
if [ "$("${ui_test_compose[@]}" config --format json \
  | jq -r '.services."fleet-api".ports | map("\(.host_ip):\(.published):\(.target)") | join(" ")')" \
  != '127.0.0.1:4000:4000' ]; then
  echo "The fleetnode UI-test overlay must publish fleet-api on 127.0.0.1:4000" >&2
  exit 1
fi

# The test database must coexist with the dev stack and with other worktrees.
# It uses the default bridge network, so it does not take a subnet per worktree.
TEST_DB_WORKING_DIR=/check docker compose -p fleet-test-check -f server/docker-compose.test-db.yaml config --format json |
  jq -e '
    (.services | keys == ["test-db"]) and
    (.services."test-db".environment.POSTGRES_PASSWORD == "fleet-test-check") and
    (.services."test-db".ports | length == 1) and
    (.services."test-db".ports[0] | .host_ip == "127.0.0.1" and .target == 5432 and .published == null) and
    (.services."test-db".network_mode == "bridge") and
    (.services."test-db".networks == null) and
    (.networks == null) and
    (.services."test-db".healthcheck.test | index("127.0.0.1") != null) and
    (.volumes."timescaledb-data".name == "fleet-test-check_timescaledb-data") and
    (.volumes."timescaledb-data".labels."fleet-test-db.working-dir" == "/check")
  ' >/dev/null || { echo "Test database resources must be isolated per worktree" >&2; exit 1; }

# scripts/test-db.sh runs with stub docker and go commands.
test_db_fixture="$test_tmp/test-db"
mkdir -p "$test_db_fixture/bin" "$test_db_fixture/caller" "$test_db_fixture/kept" "$test_db_fixture/with,comma"
cat >"$test_db_fixture/bin/docker" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$DOCKER_LOG"
case "$1 $*" in
  ps\ *)
    printf 'fleet-test-db-kept\t%s/kept\n' "$STUB_ROOT"
    printf 'fleet-test-db-comma\t%s/with,comma\n' "$STUB_ROOT"
    printf 'fleet-test-db-gone\t%s/gone\n' "$STUB_ROOT"
    printf 'other\t%s/gone\n' "$STUB_ROOT"
    ;;
  volume\ *)
    printf 'fleet-test-db-gone\t%s/gone\n' "$STUB_ROOT"
    printf 'fleet-test-db-volume-only\t%s/gone-too\n' "$STUB_ROOT"
    ;;
  *" port "*) printf '%s\n' "${STUB_PORT:-127.0.0.1:55432}" ;;
  *" up "*) [ -z "${STUB_UP_FAILS_ONCE:-}" ] || ! rm "$STUB_UP_FAILS_ONCE" 2>/dev/null ;;
esac
STUB
cat >"$test_db_fixture/bin/go" <<'STUB'
#!/usr/bin/env bash
printf '%s|%s\n' "$*" "$PWD" >>"$GO_LOG"
[ "$1" != test ] || env >"$GO_ENV"
STUB
chmod +x "$test_db_fixture/bin/docker" "$test_db_fixture/bin/go"
test_db_caller="$(cd "$test_db_fixture/caller" && pwd -P)"
test_db_repo="$(pwd -P)"
run_test_db() {
  (
    cd "$test_db_caller"
    PATH="$test_db_fixture/bin:$PATH" \
      DOCKER_LOG="$test_db_fixture/docker.log" GO_LOG="$test_db_fixture/go.log" \
      GO_ENV="$test_db_fixture/go.env" STUB_ROOT="$test_db_fixture" \
      DB_DSN=inherited PGSERVICE=inherited PGSERVICEFILE=inherited PGHOSTADDR=inherited \
      bash "$test_db_repo/scripts/test-db.sh" "$@"
  )
}
reset_test_db_logs() {
  rm -f "$test_db_fixture"/go.env
  : >"$test_db_fixture/docker.log"
  : >"$test_db_fixture/go.log"
}

reset_test_db_logs
run_test_db test ./internal/example -run '^TestX$' 2>/dev/null
run_test_db test ./internal/example -run '^TestX$' 2>/dev/null
if grep -qvE '^compose -p fleet-test-db-[0-9a-f]{16} -f docker-compose\.test-db\.yaml ' "$test_db_fixture/docker.log"; then
  echo "test-db.sh must pass a project named fleet-test-db-<16 hex digits> to each compose call" >&2
  exit 1
fi
if [ "$(awk '{ print $3 }' "$test_db_fixture/docker.log" | sort -u | wc -l)" -ne 1 ]; then
  echo "test-db.sh must use the same project for the same worktree" >&2
  exit 1
fi
test_db_project="$(awk 'NR == 1 { print $3 }' "$test_db_fixture/docker.log")"
if grep -qE '^(DB_DSN|PGSERVICE|PGSERVICEFILE|PGHOSTADDR)=' "$test_db_fixture/go.env" ||
  ! grep -qx 'DB_ADDRESS=127.0.0.1:55432' "$test_db_fixture/go.env" ||
  ! grep -qx "DB_PASSWORD=$test_db_project" "$test_db_fixture/go.env"; then
  echo "test-db.sh must clear inherited database settings and set the worktree login" >&2
  exit 1
fi
if ! grep -qxF "test ./internal/example -run ^TestX\$|$test_db_caller" "$test_db_fixture/go.log"; then
  echo "test-db.sh must run go test in the caller's directory" >&2
  exit 1
fi

reset_test_db_logs
test_db_status=0
STUB_PORT=0.0.0.0:5432 run_test_db test ./internal/example 2>/dev/null || test_db_status=$?
if [ "$test_db_status" -ne 1 ] || grep -q '^test ' "$test_db_fixture/go.log"; then
  echo "test-db.sh must stop before go test when the database port is not on loopback" >&2
  exit 1
fi

reset_test_db_logs
touch "$test_db_fixture/up-fails-once"
test_db_status=0
STUB_UP_FAILS_ONCE="$test_db_fixture/up-fails-once" run_test_db test ./internal/example 2>/dev/null || test_db_status=$?
if [ "$test_db_status" -ne 0 ] || [ "$(grep -c ' up ' "$test_db_fixture/docker.log")" -ne 2 ] || ! grep -q '^test ./internal/example|' "$test_db_fixture/go.log"; then
  echo "test-db.sh must retry up once when a parallel first run creates the container" >&2
  exit 1
fi

reset_test_db_logs
run_test_db down 2>/dev/null
if ! grep -qE ' down --volumes --rmi local$' "$test_db_fixture/docker.log"; then
  echo "test-db.sh down must remove the volume and the local image" >&2
  exit 1
fi

test_db_status=0
test_db_usage="$(run_test_db 2>&1)" || test_db_status=$?
if [ "$test_db_status" -ne 2 ] || [[ "$test_db_usage" != *'Usage: '* ]]; then
  echo "test-db.sh without an argument must exit 2 with a usage line" >&2
  exit 1
fi

reset_test_db_logs
run_test_db prune 2>/dev/null
if ! grep -qx 'compose -p fleet-test-db-gone -f docker-compose.test-db.yaml down --volumes --rmi local --remove-orphans' "$test_db_fixture/docker.log" ||
  ! grep -qx 'compose -p fleet-test-db-volume-only -f docker-compose.test-db.yaml down --volumes --rmi local --remove-orphans' "$test_db_fixture/docker.log" ||
  [ "$(grep -c ' down ' "$test_db_fixture/docker.log")" -ne 2 ]; then
  echo "test-db.sh prune must remove only fleet-test-db projects whose worktree is gone" >&2
  exit 1
fi

# The visual refresh erases its backend. It must not touch another stack, and it
# must run while another stack uses the default ports and subnet.
VISUAL_API_PORT=4001 docker compose -p fleet-visual-check \
  -f server/docker-compose.yaml -f server/docker-compose.visual-refresh.yaml config --format json |
  jq -e '
    ([.services[] | .ports // [] | .[]] | length == 1) and
    (.services."fleet-api".ports[0] | .host_ip == "127.0.0.1" and .published == "4001" and .target == 4000) and
    (.networks."fleet-network" | .name == "fleet-visual-check" and .external == true) and
    ([.volumes[].name] == ["fleet-visual-check_timescaledb-data"])
  ' >/dev/null || { echo "Visual refresh resources must be isolated per worktree" >&2; exit 1; }

# The refresh script runs in a fixture checkout with stub commands. The stubs
# report that port 4000 and the first subnet are in use.
visual_fixture="$test_tmp/visual-refresh"
visual_client="$visual_fixture/repo/client"
visual_script=update-protofleet-visual-snapshots-linux.sh
mkdir -p "$visual_fixture/bin" "$visual_fixture/repo/server" "$visual_client/scripts" "$visual_client/node_modules/.bin"
cp "client/scripts/$visual_script" "$visual_client/scripts/"
printf '{"devDependencies":{"@playwright/test":"1.2.3"}}\n' >"$visual_client/package.json"
for package in playwright playwright-core; do
  mkdir -p "$visual_client/node_modules/$package"
  printf '{"version":"1.2.3"}\n' >"$visual_client/node_modules/$package/package.json"
done
cat >"$visual_client/node_modules/.bin/vite" <<'STUB'
#!/usr/bin/env bash
printf '%s %s\n' "$$" "$FLEET_PROXY_URL" >"$STUB_ROOT/preview"
exec sleep 60
STUB
cat >"$visual_fixture/bin/docker" <<'STUB'
#!/usr/bin/env bash
printf '%s|%s\n' "$*" "${VISUAL_API_PORT:-}" >>"$STUB_ROOT/docker.log"
case "$*" in
  "network inspect "* | "network create --subnet 192.168.60.0/24 "*) exit 1 ;;
esac
STUB
cat >"$visual_fixture/bin/lsof" <<'STUB'
#!/usr/bin/env bash
[ "$1" = -iTCP:4000 ]
STUB
for name in curl just npm; do
  printf '#!/usr/bin/env bash\nprintf "%%s\\n" "%s $*" >>"$STUB_ROOT/commands.log"\n' "$name" >"$visual_fixture/bin/$name"
done
chmod +x "$visual_fixture/bin/"* "$visual_client/node_modules/.bin/vite"

PATH="$visual_fixture/bin:$PATH" STUB_ROOT="$visual_fixture" JUST_BIN="$visual_fixture/bin/just" \
  bash "$visual_client/scripts/$visual_script" --confirm-overwrite --project=desktop >/dev/null

visual_project="$(sed -nE 's/^compose -p ([^ ]+) .*/\1/p' "$visual_fixture/docker.log" | sort -u)"
if ! [[ "$visual_project" =~ ^fleet-visual-[0-9a-f]{16}$ ]] ||
  grep '^compose ' "$visual_fixture/docker.log" |
    grep -qvE '^compose -p [^ ]+ -f docker-compose\.yaml -f docker-compose\.visual-refresh\.yaml .*\|4001$' ||
  grep -qE '^just (stop|rebuild)' "$visual_fixture/commands.log"; then
  echo "$visual_script must use one fleet-visual-<16 hex digits> project for its whole backend" >&2
  exit 1
fi
if ! grep -qx "network create --subnet 192.168.61.0/24 $visual_project|4001" "$visual_fixture/docker.log" ||
  ! grep -qE ' down --volumes --rmi local\|4001$' "$visual_fixture/docker.log" ||
  ! grep -qx "network rm $visual_project|4001" "$visual_fixture/docker.log"; then
  echo "$visual_script must use a free subnet, and must remove its volume, images and network" >&2
  exit 1
fi
read -r visual_preview_pid visual_proxy_url <"$visual_fixture/preview"
if [ "$visual_proxy_url" != http://127.0.0.1:4001 ] || kill -0 "$visual_preview_pid" 2>/dev/null; then
  echo "$visual_script must send the preview to its own backend, and must stop the preview" >&2
  exit 1
fi

echo "developer workflow configuration and agent skill parity passed"
