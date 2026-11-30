#!/usr/bin/env bash
# Lints and renders every chart under helm/ once per values file in its ci/
# folder. Each chart needs at least one: an exporter always needs some
# credential, so no chart renders on its defaults alone.
#
# Each render must pull only docker.io/kr4t0n/<chart>:<appVersion>, the image
# image.yml pushes and publish-charts.sh waits for, so ci/ values leave the
# image alone. The chart's name must match its folder, which names the
# exporter.
set -euo pipefail
cd "$(dirname "$0")/.."
shopt -s nullglob

charts=(helm/*/)
if [ "${#charts[@]}" -eq 0 ]; then
  echo "no charts under helm/" >&2
  exit 1
fi
for chart in "${charts[@]}"; do
  chart="${chart%/}"
  values=("$chart"/ci/*.yaml)
  if [ "${#values[@]}" -eq 0 ]; then
    echo "$chart has no ci/*.yaml values to render with" >&2
    exit 1
  fi
  meta="$(helm show chart "$chart")"
  name="$(sed -n 's/^name:[[:space:]]*//p' <<<"$meta")"
  app_version="$(sed -n 's/^appVersion:[[:space:]]*//p' <<<"$meta" | tr -d "\"'")"
  if [ "$name" != "${chart#helm/}" ]; then
    echo "$chart/Chart.yaml names the chart $name; name it after its folder" >&2
    exit 1
  fi
  want="docker.io/kr4t0n/$name:$app_version"
  for v in "${values[@]}"; do
    echo "== $chart with $v"
    helm lint --strict "$chart" --values "$v"
    rendered="$(helm template ci "$chart" --values "$v")"
    images="$(sed -n 's/^[[:space:]-]*image:[[:space:]]*//p' <<<"$rendered" | tr -d "\"'" | sort -u)"
    if [ "$images" != "$want" ]; then
      echo "$chart with $v pulls ${images:-no image}, not $want" >&2
      exit 1
    fi
  done
done
