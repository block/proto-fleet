#!/usr/bin/env bash
set -euo pipefail

# Keep the stub next to a copy of submit.sh. Never use the installed CLI.
unset TESTMO_TOKEN
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cp "$(dirname "$0")/submit.sh" "$tmp/"
mkdir -p "$tmp/node_modules/.bin" "$tmp/report/test-results"
cat > "$tmp/node_modules/.bin/testmo" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$@" > submitted
exit "${STUB_EXIT:-0}"
STUB
chmod +x "$tmp/node_modules/.bin/testmo"
cd "$tmp/report"

fleet=(bash ../submit.sh "ProtoFleet E2E Tests Desktop" protofleet-e2e-tests-desktop --allow-missing)
protoos=(bash ../submit.sh "Proto OS E2E Tests - mobile" protoos-e2e-tests-mobile)

"${fleet[@]}" 2>/dev/null
if "${protoos[@]}" 2>/dev/null || [[ -e submitted ]]; then
  echo "Only Fleet can skip a missing report. Neither job should submit it." >&2
  exit 1
fi

report=test-results/results.xml
printf '%s\n' '<testsuites/>' > "$report"
"${fleet[@]}"
diff -u - "$report" <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<testsuites/>
XML
diff -u - <(sed -E 's/ - [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}$/ - TIMESTAMP/' submitted) <<'ARGS'
automation:run:submit
--instance
https://proto.testmo.net
--project-id
2
--name
ProtoFleet E2E Tests Desktop - TIMESTAMP
--source
protofleet-e2e-tests-desktop
--results
test-results/results.xml
ARGS

cp "$report" expected.xml
status=0
STUB_EXIT=17 "${protoos[@]}" || status=$?
if [[ $status != 17 ]] || ! grep -qxF protoos-e2e-tests-mobile submitted; then
  echo "ProtoOS must submit its own source and return the CLI exit code." >&2
  exit 1
fi
diff -u expected.xml "$report"
