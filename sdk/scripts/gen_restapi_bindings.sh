#!/bin/bash
set -e

PROJECT_ROOT="sdk"

if [ "$MODE" = "ee" ]; then
  OPENAPI_FILE="api/rest/_generated/openapi_ee.yaml"
else
  OPENAPI_FILE="api/rest/_generated/openapi.yaml"
fi

echo "Generating Rust SDK bindings using $OPENAPI_FILE ($MODE mode)..."

rm -rf ${PROJECT_ROOT}/_generated/src ${PROJECT_ROOT}/_generated/Cargo.toml

# Another version of the generator writes other code, so it is always this one.
GENERATOR="openapitools/openapi-generator-cli@sha256:bcc1ccc493f520345b4dc2476015dc03960b035d22139d2f8154a295c7ff0ed0"

docker run --rm --user "$(id -u):$(id -g)" -v "$(pwd)":/local "$GENERATOR" generate \
  -i /local/${OPENAPI_FILE} \
  -g rust \
  -o /local/${PROJECT_ROOT}/_generated \
  --package-name platrium-restapi \
  --additional-properties=supportAsync=true,preferPassthroughParameters=true,reqwestDefaultFeatures=reqwest/rustls \
  --global-property apiDocs=false,modelDocs=false,apiTests=false,modelTests=false

rm -rf ${PROJECT_ROOT}/_generated/.openapi-generator \
       ${PROJECT_ROOT}/_generated/git_push.sh \
       ${PROJECT_ROOT}/_generated/README.md \
       ${PROJECT_ROOT}/_generated/.openapi-generator-ignore \
       ${PROJECT_ROOT}/_generated/.travis.yml

# The generator knows no headers that go with every request, so they are added.
perl -pi -e 's/(configuration\.client\.request\(reqwest::Method::\w+, &uri_str\))/$1.headers(configuration.headers.clone())/' ${PROJECT_ROOT}/_generated/src/apis/*_api.rs
perl -pi -e 's/^(\s*)pub client: reqwest::Client,$/$&\n$1pub headers: reqwest::header::HeaderMap,/; s/^(\s*)client: reqwest::Client::new\(\),$/$&\n$1headers: Default::default(),/' ${PROJECT_ROOT}/_generated/src/apis/configuration.rs
