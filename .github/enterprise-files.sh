#!/bin/bash
# Lists every file that the Enterprise Edition License applies to by its name, as
# LICENSE-ENTERPRISE says: what is in a folder called "ee", and what is itself called
# "ee...", "*_ee.*", "*-ee.*" or "*.ee.*", in any case.
#
# Fails if there is one outside the places below. A file of the Community Edition with
# such a name would come under the wrong license, and nobody would notice.
set -euo pipefail
cd "$(dirname "$0")/.."

NAMED_EE='(^|/)(ee|[^/]*[._-]ee([._-]|/|$))'

# Where enterprise code belongs. Add a place only for code that is not in the Community Edition.
PLACES='^(
api/graphql/ee/|
api/rest/src/ee/|
api/rest/_generated/openapi_ee\.yaml$|
engine/internal/ee/|
engine/internal/build/edition_ee\.go$|
engine/cmd/engine/edition_ee(_test)?\.go$|
engine/cmd/worker/edition_ee\.go$|
engine/cmd/generators/graphql_ee\.go$|
engine/gqlgen-ee\.yml$|
sdk/_generated/src/apis/ee_api\.rs$|
sdk/_generated/src/models/ee_[a-z_]+\.rs$|
web/src/ee/
)'

# A Docker build has the files without git.
files=$({ git -c core.quotePath=false ls-files 2>/dev/null || find . -type f | cut -c 3-; } | grep -iE "$NAMED_EE")
if misplaced=$(grep -vE "${PLACES//$'\n'/}" <<< "$files"); then
  while read -r file; do
    echo "::error file=$file,title=Named like enterprise code::Its name puts this file under the Enterprise Edition License. If it belongs to the Community Edition, rename it. If it is enterprise code, add its place to .github/enterprise-files.sh." >&2
  done <<< "$misplaced"
  exit 1
fi
echo "$files"
