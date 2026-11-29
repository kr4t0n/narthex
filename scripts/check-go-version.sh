#!/usr/bin/env bash
# Fails when a golang image in the Dockerfile names another Go version than
# go.mod's go line, so the image is built with the Go that CI tests with.
set -euo pipefail
cd "$(dirname "$0")/.."

mod="$(go list -m -f '{{.GoVersion}}')"
images="$(sed -n 's|^FROM .*golang:\([0-9][0-9.]*\)[-@: ].*|\1|p' Dockerfile)"
if [ -z "$images" ]; then
  echo "found no golang image in Dockerfile" >&2
  exit 1
fi
for v in $images; do
  if [ "$v" != "$mod" ]; then
    echo "Dockerfile builds with golang:$v, but go.mod says go $mod; change both together" >&2
    exit 1
  fi
done
echo "Dockerfile and go.mod both name Go $mod"
