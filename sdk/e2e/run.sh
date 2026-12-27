#!/usr/bin/env bash
# Runs the SDK's end-to-end tests against a real, throwaway Platrium engine.
#
# It builds and starts the engine with a temporary SQLite database, key-value
# store and storage directory, signs in as the test account the engine makes on a
# fresh database, creates an app token, runs `cargo test --test e2e -- --ignored`
# against it, and stops the engine again. Nothing outside a temp directory is touched.
#
#   sdk/e2e/run.sh              run the tests
#   sdk/e2e/run.sh COMMAND...   run COMMAND instead, with the engine's address and a token in PLATRIUM_E2E_*
#   KEEP=1 sdk/e2e/run.sh       leave the engine running afterwards and print how to use it
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/platrium-e2e.XXXXXX")"
PORT="${PORT:-3999}"
BASE="http://127.0.0.1:${PORT}"

cleanup() {
  if [[ -n "${ENGINE_PID:-}" && -z "${KEEP:-}" ]]; then kill "$ENGINE_PID" 2>/dev/null || true; fi
  if [[ -z "${KEEP:-}" ]]; then rm -rf "$WORK"; else echo "engine left running (pid ${ENGINE_PID:-?}), files in $WORK"; fi
}
trap cleanup EXIT

if curl -fsS "$BASE/api/health" >/dev/null 2>&1; then
  echo "something is already listening on $BASE: stop it or set PORT to another port" >&2
  exit 1
fi

echo "building the engine..."
( cd "$ROOT/engine" && go build -o "$WORK/engine" ./cmd/engine )

echo "starting it on $BASE ..."
mkdir -p "$WORK/run"
(
  cd "$WORK/run" # the engine keeps its storage in ./data, relative to where it runs
  # exec: the engine itself becomes this process, so killing ENGINE_PID stops it.
  DB_DRIVER=sqlite DB_DSN="file:$WORK/e2e.db" KV_BADGER_PATH="$WORK/kv" \
  DANGEROUS_ENABLE_TESTACCOUNT=true APP_URL="$BASE" PORT="$PORT" PLATRIUM_SECRET_KEY="e2e-$(openssl rand -hex 16)" \
  exec "$WORK/engine" >"$WORK/engine.log" 2>&1
) &
ENGINE_PID=$!

for _ in $(seq 1 60); do
  curl -fsS "$BASE/api/health" >/dev/null 2>&1 && break
  kill -0 "$ENGINE_PID" 2>/dev/null || { echo "the engine died:"; cat "$WORK/engine.log"; exit 1; }
  sleep 0.5
done
curl -fsS "$BASE/api/health" >/dev/null || { echo "the engine never came up:"; cat "$WORK/engine.log"; exit 1; }

# The engine made its test account. Sign in as it
# with a browser-style session, then mint an app token the way a script would.
IDP="$(sqlite3 -cmd ".timeout 10000" "$WORK/e2e.db" "select id from idp_providers where type='LOCAL' limit 1;")"
DRIVE="$(sqlite3 -cmd ".timeout 10000" "$WORK/e2e.db" "select id from drives limit 1;")"
JAR="$WORK/cookies"
curl -fsS -c "$JAR" -H 'content-type: application/json' \
  -d "{\"idp_id\":\"$IDP\",\"email\":\"testing@platrium.org\",\"password\":\"12345678\"}" \
  "$BASE/api/auth/login" >/dev/null
TOKEN="$(curl -fsS -b "$JAR" -H 'content-type: application/json' -d '{"name":"sdk-e2e"}' "$BASE/api/auth/clients" \
  | sed -E 's/.*"token":"([^"]+)".*/\1/')"
[[ "$TOKEN" == plt_* ]] || { echo "could not mint a token"; exit 1; }

export PLATRIUM_E2E_URL="$BASE/api" PLATRIUM_E2E_TOKEN="$TOKEN" PLATRIUM_E2E_ROOT="$DRIVE" PLATRIUM_E2E_IDP="$IDP"
if [[ -n "${KEEP:-}" ]]; then
  echo "export PLATRIUM_E2E_URL=$PLATRIUM_E2E_URL PLATRIUM_E2E_TOKEN=$TOKEN PLATRIUM_E2E_ROOT=$DRIVE"
  exit 0
fi

if [[ $# -gt 0 ]]; then "$@"; exit; fi

echo "running the tests..."
cd "$ROOT/sdk"
cargo test --test e2e -- --ignored --nocapture --test-threads=1
