#!/usr/bin/env bash
# Reads a release tag, <exporter>/v<version>, and prints what image.yml
# releases from it as name=value lines for $GITHUB_OUTPUT:
#
#   $ scripts/release-tag.sh pcloud-exporter/v0.1.0
#   exporter=pcloud-exporter
#   version=0.1.0
#   prerelease=false
#
# It refuses a tag unless <exporter> has a main package under cmd/ and a smoke
# script under scripts/smoke/, and <version> is a semantic version with no
# build metadata, since a Docker tag can't hold the "+".
set -euo pipefail
# ASCII ranges in the patterns below, whatever the locale.
export LC_ALL=C
cd "$(dirname "$0")/.."

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <exporter>/v<version>" >&2
  exit 2
fi
tag="$1"

name='[a-z0-9]+(-[a-z0-9]+)*'
num='(0|[1-9][0-9]*)'
ident='(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)'
if ! [[ "$tag" =~ ^($name)/v($num\.$num\.$num(-$ident(\.$ident)*)?)$ ]]; then
  echo "$tag is not a release tag: expected <exporter>/v<major>.<minor>.<patch>[-<pre-release>], such as pcloud-exporter/v0.1.0" >&2
  exit 1
fi
exporter="${tag%%/*}"
version="${tag#*/v}"

for f in "cmd/$exporter/main.go" "scripts/smoke/$exporter.sh"; do
  if [ ! -f "$f" ]; then
    echo "$tag names $exporter, but $f doesn't exist" >&2
    exit 1
  fi
done

prerelease=false
if [[ "$version" == *-* ]]; then
  prerelease=true
fi
echo "exporter=$exporter"
echo "version=$version"
echo "prerelease=$prerelease"
