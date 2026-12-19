#!/usr/bin/env bash
set -euo pipefail

# Run from the Playwright report directory. Only merged Fleet reports are optional.
name=$1
source=$2
report=test-results/results.xml
if [[ ! -f "$report" ]]; then
  echo "No $source results found at $report" >&2
  if [[ ${3:-} == --allow-missing ]]; then
    exit 0
  fi
  exit 1
fi

# Playwright can omit the XML declaration that Testmo expects.
if ! head -n 1 "$report" | grep -q '<?xml'; then
  { echo '<?xml version="1.0" encoding="UTF-8"?>'; cat "$report"; } > "$report.tmp"
  mv "$report.tmp" "$report"
fi

exec "$(dirname "$0")/node_modules/.bin/testmo" automation:run:submit \
  --instance https://proto.testmo.net \
  --project-id 2 \
  --name "$name - $(date +'%Y-%m-%d %H:%M')" \
  --source "$source" \
  --results test-results/*.xml
