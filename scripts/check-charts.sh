#!/usr/bin/env bash
# Lints and renders every chart under helm/ once per values file in its ci/
# folder. Each chart needs at least one: an exporter always needs some
# credential, so no chart renders on its defaults alone.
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
  for v in "${values[@]}"; do
    echo "== $chart with $v"
    helm lint --strict "$chart" --values "$v"
    helm template ci "$chart" --values "$v" > /dev/null
  done
done
