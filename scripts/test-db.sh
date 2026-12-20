#!/usr/bin/env bash
set -euo pipefail

caller_dir=$(pwd -P)
cd "$(dirname "$0")/../server"
export TEST_DB_WORKING_DIR
TEST_DB_WORKING_DIR=$(pwd -P)
worktree_id=$(git hash-object --stdin <<<"$TEST_DB_WORKING_DIR")
project="fleet-test-db-${worktree_id:0:16}"
compose=(docker compose -p "$project" -f docker-compose.test-db.yaml)

prune() {
  local name dir
  {
    docker ps -a --filter label=com.docker.compose.project \
      --format '{{.Label "com.docker.compose.project"}}\t{{.Label "com.docker.compose.project.working_dir"}}'
    # A volume keeps its label after its container is removed.
    docker volume ls --filter label=fleet-test-db.working-dir \
      --format '{{.Label "com.docker.compose.project"}}\t{{.Label "fleet-test-db.working-dir"}}'
  } | sort -u | while IFS=$'\t' read -r name dir; do
    [[ "$name" == fleet-test-db-* && -n "$dir" && ! -e "$dir" ]] || continue
    echo "Removing $name, because $dir no longer exists." >&2
    # The removed worktree's file is gone. This worktree's file defines the
    # same service and volume, so down finds them without orphans.
    docker compose -p "$name" -f docker-compose.test-db.yaml down --volumes --rmi local --remove-orphans </dev/null
  done
}

case "${1:-}" in
  down) exec "${compose[@]}" down --volumes --rmi local ;;
  prune) prune; exit 0 ;;
  test) shift ;;
  *) echo "Usage: $0 test GO_TEST_ARGS... | down | prune" >&2; exit 2 ;;
esac

up=("${compose[@]}" up --build --wait --wait-timeout 90 test-db)
# Parallel first runs race to create the container. A run that loses the race
# finds the container on its second attempt and waits for it.
"${up[@]}" >&2 || {
  echo "Retrying once, in case a parallel run is creating $project/test-db." >&2
  "${up[@]}" >&2
}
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
