#!/usr/bin/env bash
# Says whether an image on Docker Hub can be pulled without logging in, as a
# cluster with no imagePullSecrets pulls a chart's default image:
#
#   scripts/image-exists.sh docker.io/kr4t0n/pcloud-exporter:0.1.0
#
# Exit status:
#   0  the tag can be pulled;
#   1  it can't: the registry answers 404 (no such tag) or 401 (no such
#      repository, or a private one, which an anonymous pull can't tell apart);
#   2  the registry couldn't be asked, or answered anything else.
#
# It asks the registry that a push writes to (a HEAD of the manifest), not
# Docker Hub's website API. HEAD requests don't count against Docker Hub's
# pull rate limit.
# DOCKER_HUB_REGISTRY and DOCKER_HUB_AUTH replace the registry's and the token
# service's URLs, for a fake registry in tests.
set -euo pipefail
# ASCII ranges in the patterns below, whatever the locale.
export LC_ALL=C

if [ "$#" -ne 1 ]; then
  echo "usage: $0 docker.io/<namespace>/<repository>:<tag>" >&2
  exit 2
fi
part='[a-z0-9]+([._-][a-z0-9]+)*'
if ! [[ "$1" =~ ^docker\.io/($part/$part):([A-Za-z0-9_][A-Za-z0-9_.-]{0,127})$ ]]; then
  echo "$1 is not docker.io/<namespace>/<repository>:<tag>" >&2
  exit 2
fi
repo="${BASH_REMATCH[1]}"
tag="${BASH_REMATCH[4]}"
registry="${DOCKER_HUB_REGISTRY:-https://registry-1.docker.io}"
auth="${DOCKER_HUB_AUTH:-https://auth.docker.io/token}"

# --retry retries a timeout and the answers 408, 429, 500, 502, 503 and 504;
# any other answer is final.
ask() {
  curl --silent --show-error --max-time 20 --retry 3 --retry-connrefused "$@"
}

# An anonymous pull token. The token service hands one out for any
# repository name, existing or not.
if ! token="$(ask --fail "$auth?service=registry.docker.io&scope=repository:$repo:pull" | jq -er .token)"; then
  echo "couldn't get a pull token for $repo from $auth" >&2
  exit 2
fi

accept='application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json'
code="$(ask --head --output /dev/null --write-out '%{http_code}' \
  --header "Accept: $accept" --header "Authorization: Bearer $token" \
  "$registry/v2/$repo/manifests/$tag")" || code=000
case "$code" in
  200)
    echo "docker.io/$repo:$tag exists"
    exit 0
    ;;
  401 | 404)
    echo "docker.io/$repo:$tag can't be pulled without logging in (registry answered $code)"
    exit 1
    ;;
  *)
    echo "couldn't ask $registry about docker.io/$repo:$tag (answer $code)" >&2
    exit 2
    ;;
esac
