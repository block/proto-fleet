#!/usr/bin/env bash
set -euo pipefail

ha_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
test_dir="$(mktemp -d)"
project="fleet-admin-proxy-$(basename "$test_dir" | tr -cd '[:alnum:]' | tr '[:upper:]' '[:lower:]')"
compose=(docker compose -p "$project" -f "$test_dir/compose.yaml")
external=("${compose[@]}" -f "$ha_dir/fleet-compose.external.yaml")

cleanup() {
    "${external[@]}" down --remove-orphans >/dev/null || true
    rm -rf "$test_dir"
}
trap cleanup EXIT

export HA_DATA_DIR="$test_dir"
nginx_image="$(awk '$1 == "FROM" { print $2; exit }' "$ha_dir/../client/Dockerfile")"
openssl req -x509 -newkey rsa:2048 -sha256 -nodes -days 1 \
    -subj '/CN=127.0.0.1' -addext 'subjectAltName=IP:127.0.0.1' \
    -keyout "$test_dir/key.pem" -out "$test_dir/cert.pem" 2>"$test_dir/openssl.log"

cat > "$test_dir/upstream.conf" <<'UPSTREAM'
server {
    listen 127.0.0.1:4000;
    return 204;
}
UPSTREAM

cat > "$test_dir/compose.yaml" <<COMPOSE
services:
  fleet-api:
    image: "$nginx_image"
  fleet-client:
    image: "$nginx_image"
    ports:
      - "127.0.0.1::443"
    volumes:
      - "$ha_dir/../client/nginx.https.conf:/etc/nginx/conf.d/default.conf:ro"
      - "$test_dir/upstream.conf:/etc/nginx/conf.d/upstream.conf:ro"
      - "$test_dir/cert.pem:/etc/nginx/ssl/cert.pem:ro"
      - "$test_dir/key.pem:/etc/nginx/ssl/key.pem:ro"
COMPOSE

check_proxy() {
    local want="$1" address origin status
    shift
    "$@" up -d --no-deps fleet-client
    address="$("$@" port fleet-client 443)"
    origin="https://$address/api-proxy/onboarding.v1.OnboardingService"
    local tls=(--cacert "$test_dir/cert.pem" --noproxy '*' --max-time 5 --silent --show-error --output /dev/null --write-out '%{http_code}')
    status="$(curl "${tls[@]}" --retry 5 --retry-connrefused -X POST "$origin/GetFleetInitStatus")"
    [[ "$status" == 204 ]] || { echo "Expected the status request to reach the upstream. Got HTTP $status."; return 1; }
    status="$(curl "${tls[@]}" -X POST "$origin/CreateAdminLogin")"
    [[ "$status" == "$want" ]] || { echo "Expected HTTP $want for admin creation. Got HTTP $status."; return 1; }
}

check_proxy 204 "${compose[@]}"
check_proxy 403 "${external[@]}"
echo "Admin bootstrap proxy checks passed"
