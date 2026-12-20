#!/usr/bin/env bash
#
# ct1-discrepancy.sh — drive a dev CT1 hashboard allocation into any
# reconciliation state so the operator review UI can be exercised by hand.
#
# CT1 inventory ingestion is poll-based: there is no map-submit RPC to POST to,
# and ingestion is intentionally read-only for allocations. The discrepancy
# view (hosted_hashboard_allocation_discrepancy) classifies each allocated
# board (hosted_account_asset kind=7) against current evidence tables. This
# script mutates that evidence directly — exactly like the replaceBoard
# integration helper — to reproduce each condition against the local dev DB.
#
# Target an existing allocated board by id, or omit it to use the first
# allocation found in the org. Every verb is idempotent and reversible with
# `reset`; nothing here touches the allocation itself.
#
# --via-sim drives the change through fake-ct1's debug route instead of the DB,
# so it flows through real ingestion and SURVIVES polling (the DB path is
# transient — the next poll overwrites it). Requires CT1_DEBUG_SCENARIOS=true on
# the simulator. Supports missing/replace/unknown/reset and move (with --to
# TANK/MODULE/POSITION); stale and review are DB-only.
#
# Usage:
#   scripts/ct1-discrepancy.sh list            [--org N]
#   scripts/ct1-discrepancy.sh <verb> [board]  [--org N]
#                                              [--via-sim [--sim-url URL] [--to T/M/P]]
#
# Verbs (each sets exactly one condition on the target board):
#   reset     board present in its slot            -> no discrepancy (clears state)
#   missing   board gone, slot empty               -> missing
#   replace   board gone, fresh board in its slot  -> replacement_suggested
#   review    board gone, ineligible board in slot -> needs_review
#   unknown   board seen but not located           -> location_unknown
#   stale     board gone, inventory incomplete     -> inventory_unavailable
#   swap A B  exchange two boards' map slots        -> moved, no discrepancy (sim-backed)
#   list      show allocations and current conditions
#
# Examples:
#   scripts/ct1-discrepancy.sh list
#   scripts/ct1-discrepancy.sh replace 2
#   scripts/ct1-discrepancy.sh missing --org 1
#   scripts/ct1-discrepancy.sh reset 2
#   scripts/ct1-discrepancy.sh swap 2 3
#
set -euo pipefail

CONTAINER="${CT1_DB_CONTAINER:-protofleet-infra-timescaledb-1}"
DB_USER="${CT1_DB_USER:-fleet}"
DB_NAME="${CT1_DB_NAME:-fleet}"
SIM_URL="${CT1_SIM_URL:-http://localhost:8090}"
ORG=""
VIA_SIM=0
TO=""

psql() { docker exec -i "$CONTAINER" psql -U "$DB_USER" -d "$DB_NAME" -v ON_ERROR_STOP=1 "$@"; }
scalar() { psql -At -c "$1"; }
die() { echo "error: $*" >&2; exit 1; }

# Print the leading comment block (everything between the shebang and the first
# code line) as help text.
usage() { awk 'NR>1 && /^#/{sub(/^# ?/,""); print; next} NR>1{exit}' "$0"; exit "${1:-0}"; }

# ---- argument parsing --------------------------------------------------------
VERB="${1:-}"
[ -z "$VERB" ] && usage 1
shift || true
BOARD=""
BOARD2=""
while [ $# -gt 0 ]; do
  case "$1" in
    --org) ORG="${2:-}"; shift 2 ;;
    --org=*) ORG="${1#*=}"; shift ;;
    --via-sim) VIA_SIM=1; shift ;;
    --sim-url) SIM_URL="${2:-}"; shift 2 ;;
    --sim-url=*) SIM_URL="${1#*=}"; shift ;;
    --to) TO="${2:-}"; shift 2 ;;
    --to=*) TO="${1#*=}"; shift ;;
    -h|--help) usage 0 ;;
    -*) die "unknown flag: $1" ;;
    *) if [ -z "$BOARD" ]; then BOARD="$1"; elif [ -z "$BOARD2" ]; then BOARD2="$1"; else die "unexpected argument: $1"; fi; shift ;;
  esac
done

docker inspect "$CONTAINER" >/dev/null 2>&1 || die "db container '$CONTAINER' not running (set CT1_DB_CONTAINER)"

# Default the org to the (single) org that has allocations.
if [ -z "$ORG" ]; then
  ORG="$(scalar "SELECT organization_id FROM hosted_account_asset WHERE kind=7 AND client_id IS NOT NULL GROUP BY organization_id ORDER BY organization_id LIMIT 2" | head -1)"
  [ -z "$ORG" ] && die "no kind=7 allocations exist; allocate a board in the UI first"
  multi="$(scalar "SELECT count(DISTINCT organization_id) FROM hosted_account_asset WHERE kind=7 AND client_id IS NOT NULL")"
  [ "$multi" -gt 1 ] && die "multiple orgs have allocations; pass --org N"
fi

# ---- list --------------------------------------------------------------------
if [ "$VERB" = "list" ]; then
  echo "org $ORG allocations (kind=7):"
  psql -c "SELECT a.asset_id AS board, a.client_id, a.revision,
                  i.module_id, i.position, i.device_id AS controller
           FROM hosted_account_asset a
           LEFT JOIN LATERAL (
             SELECT module_id, position, device_id FROM hashboard_installation
             WHERE hashboard_id=a.asset_id ORDER BY installed_at DESC, id DESC LIMIT 1
           ) i ON true
           WHERE a.organization_id=$ORG AND a.kind=7 AND a.client_id IS NOT NULL
           ORDER BY a.asset_id;"
  echo "current discrepancy rows:"
  psql -c "SELECT board_id AS board, condition, candidate_board_id AS candidate,
                  last_module_id AS module, last_position AS pos
           FROM hosted_hashboard_allocation_discrepancy
           WHERE organization_id=$ORG ORDER BY board_id;"
  exit 0
fi

# ---- swap: exchange two boards' slots in the map -----------------------------
# A two-board topology move, so it always goes through the simulator (the map
# is the sim's; the DB evidence is downstream of it). Both allocations follow
# their own board, so the result is "moved" for each -- no discrepancy.
if [ "$VERB" = "swap" ]; then
  command -v curl >/dev/null || die "curl required for swap"
  [ -z "$BOARD" ] || [ -z "$BOARD2" ] && die "swap needs two hashboard ids: swap BOARD_A BOARD_B"
  [ "$BOARD" = "$BOARD2" ] && die "swap needs two distinct boards"
  simCoords() { # echo "tank module position" for a board's latest installation
    scalar "SELECT ct.position||' '||cm.position||' '||hi.position
            FROM hashboard_installation hi
            JOIN container_module cm ON cm.id=hi.module_id
            JOIN container_tank ct ON ct.id=cm.tank_id
            WHERE hi.hashboard_id=$1 ORDER BY hi.installed_at DESC, hi.id DESC LIMIT 1"
  }
  read -r AT AM AP <<<"$(simCoords "$BOARD")"
  read -r BT BM BP <<<"$(simCoords "$BOARD2")"
  [ -z "${AP:-}" ] && die "cannot resolve sim coordinates for board $BOARD"
  [ -z "${BP:-}" ] && die "cannot resolve sim coordinates for board $BOARD2"
  body="{\"op\":\"swap\",\"toTank\":$BT,\"toModule\":$BM,\"toPosition\":$BP}"
  echo "swap: board $BOARD ($AT/$AM/$AP) <-> board $BOARD2 ($BT/$BM/$BP)"
  resp="$(curl -fsS -XPOST "$SIM_URL/api/v2/debug/boards/$AT/$AM/$AP" -d "$body")" \
    || die "sim request failed (is CT1_DEBUG_SCENARIOS=true on fake-ct1, reachable at $SIM_URL?)"
  echo "sim response: $resp"
  echo "note: change applies on the next ingestion poll; re-run 'list' shortly to confirm."
  exit 0
fi

# ---- resolve the target board ------------------------------------------------
if [ -z "$BOARD" ]; then
  BOARD="$(scalar "SELECT asset_id FROM hosted_account_asset WHERE organization_id=$ORG AND kind=7 AND client_id IS NOT NULL ORDER BY asset_id LIMIT 1")"
  [ -z "$BOARD" ] && die "org $ORG has no allocations"
fi
owned="$(scalar "SELECT 1 FROM hosted_account_asset WHERE organization_id=$ORG AND kind=7 AND asset_id=$BOARD AND client_id IS NOT NULL")"
[ "$owned" != "1" ] && die "board $BOARD is not an allocated kind=7 board in org $ORG"

# Last confirmed placement for the board (module/position/controller).
read -r MODULE POSITION CTRL <<<"$(scalar "SELECT module_id||' '||position||' '||device_id FROM hashboard_installation WHERE hashboard_id=$BOARD ORDER BY installed_at DESC, id DESC LIMIT 1")"
[ -z "${MODULE:-}" ] && die "board $BOARD has no installation history; cannot locate its slot"

echo "target: org=$ORG board=$BOARD module=$MODULE position=$POSITION controller=$CTRL -> $VERB"

# ---- sim-backed path ---------------------------------------------------------
# Drive the change through fake-ct1's debug route instead of the DB, so it flows
# through real ingestion and survives polling. Maps the board's DB placement to
# the simulator's 1-based tank/module/slot coordinates (ingestion copies the
# sim's container-map positions verbatim). stale/review have no topology
# equivalent and remain DB-only.
if [ "$VIA_SIM" = "1" ]; then
  command -v curl >/dev/null || die "curl required for --via-sim"
  case "$VERB" in
    missing) OP=remove ;;
    replace) OP=replace ;;
    unknown) OP=unlocate ;;
    reset)   OP=restore ;;
    move)    OP=relocate ;;
    stale|review) die "'$VERB' has no simulator equivalent; run it without --via-sim (DB-only)" ;;
    *) die "unknown verb for --via-sim: $VERB" ;;
  esac
  read -r SIM_TANK SIM_MODULE SIM_POS <<<"$(scalar "SELECT ct.position||' '||cm.position||' '||hi.position
      FROM hashboard_installation hi
      JOIN container_module cm ON cm.id=hi.module_id
      JOIN container_tank ct ON ct.id=cm.tank_id
      WHERE hi.hashboard_id=$BOARD ORDER BY hi.installed_at DESC, hi.id DESC LIMIT 1")"
  [ -z "${SIM_TANK:-}" ] && die "cannot resolve sim coordinates for board $BOARD"
  body="{\"op\":\"$OP\""
  if [ "$OP" = "relocate" ]; then
    [ -z "$TO" ] && die "move/relocate via sim needs --to TANK/MODULE/POSITION"
    IFS=/ read -r TT TM TP <<<"$TO"
    [ -z "${TP:-}" ] && die "--to must be TANK/MODULE/POSITION (e.g. --to 2/3/3)"
    body="$body,\"toTank\":$TT,\"toModule\":$TM,\"toPosition\":$TP"
  fi
  body="$body}"
  echo "sim: POST $SIM_URL/api/v2/debug/boards/$SIM_TANK/$SIM_MODULE/$SIM_POS $body"
  resp="$(curl -fsS -XPOST "$SIM_URL/api/v2/debug/boards/$SIM_TANK/$SIM_MODULE/$SIM_POS" -d "$body")" \
    || die "sim request failed (is CT1_DEBUG_SCENARIOS=true on fake-ct1, reachable at $SIM_URL?)"
  echo "sim response: $resp"
  echo "note: change applies on the next ingestion poll; re-run 'list' shortly to see the condition."
  exit 0
fi

# Reusable SQL fragments.
freshInventory="UPDATE container_inventory SET hashboard_inventory_complete=true, observed_at=now() WHERE device_id=$CTRL;
                UPDATE container_module SET identity_confirmed=true, retired_at=NULL WHERE id=$MODULE;
                UPDATE container_tank SET present=true WHERE device_id=$CTRL;"
boardGone="UPDATE hashboard_observation SET released_at=now() WHERE hashboard_id=$BOARD AND released_at IS NULL;
           UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$BOARD AND removed_at IS NULL;"
# Physically evict any OTHER board left in this slot by a prior run, so a single
# active installation per slot (hashboard_current_slot) holds and verbs are
# order-independent.
clearSlot="UPDATE hashboard_observation SET released_at=now()
             WHERE released_at IS NULL AND hashboard_id IN (
               SELECT hashboard_id FROM hashboard_installation
               WHERE module_id=$MODULE AND position=$POSITION AND hashboard_id<>$BOARD AND removed_at IS NULL);
           UPDATE hashboard_installation SET removed_at=now()
             WHERE module_id=$MODULE AND position=$POSITION AND hashboard_id<>$BOARD AND removed_at IS NULL;"

# Insert a fresh unallocated board into the target's slot. $1 = "eligible" | "ineligible".
# An eligible candidate gets a live observation (replacement_suggested); an
# ineligible one has none, so the view downgrades it to needs_review.
insertCandidate() {
  local obs=""
  [ "$1" = "eligible" ] && obs="INSERT INTO hashboard_observation(hashboard_id,device_id,last_seen_at) VALUES(cand,$CTRL,now());"
  psql <<SQL
DO \$\$
DECLARE cand bigint;
BEGIN
  INSERT INTO hashboard(org_id,first_seen_at,last_seen_at)
    SELECT org_id, now(), now() FROM hashboard WHERE id=$BOARD RETURNING id INTO cand;
  $obs
  INSERT INTO hashboard_installation(hashboard_id,module_id,position,device_id,installed_at,last_seen_at)
    VALUES(cand,$MODULE,$POSITION,$CTRL,now(),now());
  INSERT INTO hashboard_slot(module_id,position,hashboard_id,occupancy,unavailable_reason,observed_at)
    VALUES($MODULE,$POSITION,cand,'occupied','',now())
    ON CONFLICT (module_id,position)
    DO UPDATE SET hashboard_id=cand, occupancy='occupied', unavailable_reason='', observed_at=now();
  RAISE NOTICE 'inserted candidate board %', cand;
END \$\$;
SQL
}

# Every mutating verb starts from a slot free of boards injected by prior runs.
psql -c "$clearSlot"

case "$VERB" in
  reset)
    psql <<SQL
$freshInventory
UPDATE hashboard_observation SET released_at=NULL
  WHERE hashboard_id=$BOARD AND last_seen_at=(SELECT max(last_seen_at) FROM hashboard_observation WHERE hashboard_id=$BOARD);
UPDATE hashboard_installation SET removed_at=NULL
  WHERE id=(SELECT id FROM hashboard_installation WHERE hashboard_id=$BOARD ORDER BY installed_at DESC, id DESC LIMIT 1);
-- any board that slipped into this slot (prior replace/review) is physically removed
UPDATE hashboard_installation SET removed_at=now()
  WHERE module_id=$MODULE AND position=$POSITION AND hashboard_id<>$BOARD AND removed_at IS NULL;
INSERT INTO hashboard_slot(module_id,position,hashboard_id,occupancy,unavailable_reason,observed_at)
  VALUES($MODULE,$POSITION,$BOARD,'occupied','',now())
  ON CONFLICT (module_id,position)
  DO UPDATE SET hashboard_id=$BOARD, occupancy='occupied', unavailable_reason='', observed_at=now();
SQL
    ;;
  missing)
    psql <<SQL
$freshInventory
$boardGone
-- leave the slot pointing at the (now absent) board so no other occupant qualifies
UPDATE hashboard_slot SET hashboard_id=$BOARD, observed_at=now() WHERE module_id=$MODULE AND position=$POSITION;
SQL
    ;;
  replace)
    psql <<SQL
$freshInventory
$boardGone
SQL
    insertCandidate eligible
    ;;
  review)
    psql <<SQL
$freshInventory
$boardGone
SQL
    insertCandidate ineligible
    ;;
  unknown)
    # Seen (observation open) but not located (installation removed).
    psql <<SQL
UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$BOARD AND removed_at IS NULL;
UPDATE hashboard_observation SET released_at=NULL
  WHERE hashboard_id=$BOARD AND last_seen_at=(SELECT max(last_seen_at) FROM hashboard_observation WHERE hashboard_id=$BOARD);
SQL
    ;;
  stale)
    psql <<SQL
$boardGone
UPDATE container_inventory SET hashboard_inventory_complete=false WHERE device_id=$CTRL;
SQL
    ;;
  *) die "unknown verb: $VERB (try: list reset missing replace review unknown stale)" ;;
esac

# ---- report resulting condition ----------------------------------------------
cond="$(scalar "SELECT condition FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$ORG AND board_id=$BOARD")"
echo "board $BOARD condition: ${cond:-<none> (no discrepancy)}"
