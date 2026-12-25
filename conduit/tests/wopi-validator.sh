#!/usr/bin/env bash
# Runs Microsoft's WOPI validator against Conduit and a throwaway engine: `npx nx wopi-validator conduit`.
#
# The first run downloads the validator from GitHub into conduit/target and builds it, which needs .NET 8.
# It changes the file it tests, so it only takes one whose name ends in .wopitest.
set -euo pipefail

COMMIT=b37a6c27af243be5e7c78a3bee3ee605fcc90cb6 # 2.0.7
# How many tests cover what Conduit says it supports. The validator skips the others by itself, going
# by what CheckFileInfo answers. It succeeds even if it skips all, so the number has to be checked.
EXPECTED=38

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
VALIDATOR="$ROOT/conduit/target/wopi-validator"
CONDUIT="http://127.0.0.1:3199"
OUT="$(mktemp)"
trap 'kill "${PID:-}" 2>/dev/null || true; rm -f "$OUT"' EXIT

if [[ ! -d "$VALIDATOR/.git" || "$(git -C "$VALIDATOR" rev-parse HEAD 2>/dev/null)" != "$COMMIT" ]]; then
  git init -q "$VALIDATOR"
  git -C "$VALIDATOR" fetch -q --depth 1 https://github.com/microsoft/wopi-validator-core "$COMMIT"
  git -C "$VALIDATOR" checkout -q --detach FETCH_HEAD
fi
dotnet build "$VALIDATOR/src/WopiValidator" -c Release --nologo -clp:ErrorsOnly -p:TargetFrameworks=net8.0 -p:GeneratePackageOnBuild=false

ENGINE_URL="${PLATRIUM_E2E_URL%/api}" PORT="${CONDUIT##*:}" "$ROOT/conduit/target/release/platrium-conduit" >/dev/null &
PID=$!
curl -fsS --retry 20 --retry-delay 1 --retry-connrefused "$CONDUIT/health" >/dev/null

# ask PATH BODY FIELD: the value of a field in the engine's answer
ask() {
  curl -fsS "$PLATRIUM_E2E_URL$1" -H "Authorization: Bearer $PLATRIUM_E2E_TOKEN" -H 'Content-Type: application/json' -d "$2" \
    | sed -E "s/.*\"$3\":\"([^\"]+)\".*/\1/"
}
# validate ARGUMENTS...: runs the validator on a new file
validate() {
  local ticket file token
  ticket="$(ask /files/uploadsession/init "{\"entries\":[{\"ref\":\"0\",\"kind\":\"file\",\"parent_id\":\"$PLATRIUM_E2E_ROOT\",\"name\":\"test.wopitest\",\"file_size\":0}]}" ticket)"
  file="$(ask /files/uploadsession/commit "{\"files\":[{\"ticket\":\"$ticket\",\"chunks\":[]}]}" file_id)"
  token="$(ask /files/token "{\"file_id\":\"$file\",\"may_write\":true}" token)"
  # WopiCoauth is the core tests and those for editing together, which are skipped. It leaves out what only
  # Microsoft's own cloud asks of a host. (WopiCore alone crashes the validator, which misses a prerequisite.)
  dotnet Microsoft.Office.WopiValidator.dll --config TestCases.xml --testcategory WopiCoauth --ignore-skipped \
    --wopisrc "$CONDUIT/wopi/files/$file" --token "$token" --token_ttl 0 "$@" | tee -a "$OUT"
}

# Saving the same content again makes no new version, which WOPI allows. This test saves what the one
# before it left in the file, and expects a new version. So what counts is how it does with a new file.
ALONE=files.PutFileReturnsDifferentVersion

cd "$VALIDATOR/src/WopiValidator/bin/Release/net8.0"
validate || true # the results are checked below
validate --testname "$ALONE"

if grep 'Fail: ' "$OUT" | grep -qv "$ALONE"; then
  echo "some tests failed" >&2
  exit 1
fi
PASSED="$(grep -o 'Pass: .*' "$OUT" | sort -u | wc -l | tr -d ' ')"
echo "$PASSED of $EXPECTED tests passed"
if [[ "$PASSED" -ne "$EXPECTED" ]]; then
  echo "does CheckFileInfo still say what Conduit supports?" >&2
  exit 1
fi
