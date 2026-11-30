#!/usr/bin/env bash
# Adds every chart under helm/ that is ready to a Helm repository folder (in
# CI, the helm/ folder of the gh-pages branch), and indexes it:
#
#   scripts/publish-charts.sh <repository folder> <repository URL>
#
# A chart's version goes in only when both hold:
#   - the folder doesn't have it yet. A published version is never
#     repackaged, so a chart change ships only with a version bump;
#   - the image it pulls by default, docker.io/kr4t0n/<chart>:<appVersion>,
#     can be pulled from Docker Hub (scripts/image-exists.sh). check-charts.sh
#     checks that each chart pulls that image. So no published version
#     installs a pod that can't pull its image.
# A chart left out for its image is named in a notice, and goes in on a later
# run once the image exists.
#
# New versions are indexed in a folder of their own and merged into the
# existing index.yaml. `helm repo index` rewrites the entry of every tarball in
# the folder it indexes, so indexing the whole folder would change the created
# time of versions already published. If no chart goes in, nothing in the
# folder changes. If Docker Hub can't be asked about an image, it exits with
# status 1 before packaging anything.
set -euo pipefail
cd "$(dirname "$0")/.."
shopt -s nullglob

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <repository folder> <repository URL>" >&2
  exit 2
fi
repo="$1"
url="$2"
mkdir -p "$repo"

field() {
  helm show chart "$1" | sed -n "s/^$2:[[:space:]]*//p" | tr -d "\"'"
}

ready=()
for chart in helm/*/; do
  chart="${chart%/}"
  name="$(field "$chart" name)"
  version="$(field "$chart" version)"
  app_version="$(field "$chart" appVersion)"
  if [ -f "$repo/$name-$version.tgz" ]; then
    echo "$name $version is already published; bump version in $chart/Chart.yaml to publish a change"
    continue
  fi
  image="docker.io/kr4t0n/$name:$app_version"
  rc=0
  scripts/image-exists.sh "$image" || rc=$?
  case "$rc" in
    0) ready+=("$chart") ;;
    1) echo "::notice title=Chart waits for its image::$name $version stays unpublished until $image exists" ;;
    *) exit 1 ;;
  esac
done

if [ "${#ready[@]}" -eq 0 ]; then
  echo "no chart to publish"
  exit 0
fi

new="$(mktemp -d)"
trap 'rm -rf "$new"' EXIT
for chart in "${ready[@]}"; do
  helm package "$chart" --destination "$new"
done
if [ -f "$repo/index.yaml" ]; then
  helm repo index "$new" --url "$url" --merge "$repo/index.yaml"
else
  helm repo index "$new" --url "$url"
fi
mv "$new"/*.tgz "$repo/"
mv "$new/index.yaml" "$repo/index.yaml"
echo "published:"
for chart in "${ready[@]}"; do
  echo "  $(field "$chart" name) $(field "$chart" version)"
done
