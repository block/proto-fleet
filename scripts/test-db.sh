#!/usr/bin/env bash
set -euo pipefail

caller_dir=$(pwd -P)
cd "$(dirname "$0")/../server"
worktree_id=$(pwd -P | git hash-object --stdin)
project="fleet-test-db-${worktree_id:0:16}"
compose=(docker compose -p "$project" -f docker-compose.test-db.yaml)

prune() {
  local projects name config
  projects=$(docker compose ls -a --format json | jq -r '.[] | select(.Name | startswith("fleet-test-db-")) | [.Name, (.ConfigFiles | split(",")[0])] | @tsv')
  while IFS=$'\t' read -r name config; do
    [[ -n "$name" && -n "$config" && ! -e "$config" ]] || continue
    echo "Removing $name, because $config no longer exists." >&2
    # The removed worktree's file is gone. This worktree's file defines the
    # same service and volume, so down finds them without orphans.
    docker compose -p "$name" -f docker-compose.test-db.yaml down --volumes --rmi local --remove-orphans
  done <<<"$projects"
}

case "${1:-}" in
  down) exec "${compose[@]}" down --volumes --rmi local ;;
  prune) prune; exit 0 ;;
  test) shift ;;
  *) echo "Usage: $0 test GO_TEST_ARGS... | down | prune" >&2; exit 2 ;;
esac

"${compose[@]}" up --build --wait --wait-timeout 90 test-db >&2
address=$("${compose[@]}" port test-db 5432)
if [[ ! "$address" =~ ^127\.0\.0\.1:[0-9]+$ ]]; then
  echo "Expected a loopback port for $project/test-db, got '$address'." >&2
  exit 1
fi

# The test harness changes database names to create its fixtures. An inherited
# DB_DSN overrides those names. A libpq service can also change the endpoint.
unset DB_DSN PGSERVICE PGSERVICEFILE PGHOSTADDR
export DB_ADDRESS="$address" DB_USERNAME=fleet DB_PASSWORD="$project" DB_NAME=fleet DB_SSL_MODE=disable
echo "Using $project/test-db at $DB_ADDRESS" >&2
go run ./devtools/testdbping
cd "$caller_dir"
exec go test "$@"
