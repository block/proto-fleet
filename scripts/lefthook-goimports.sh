#!/usr/bin/env bash
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lefthook-lib.sh"

load_existing_files "$@" || exit 0

require_fully_staged "goimports" "${existing_files[@]}"
goimports -w "${existing_files[@]}"
