# narthex

Prometheus exporters for services that have no exporter of their own. Each exporter is its own binary, container image and Helm chart, built from one Go module.

## Exporters

| Exporter | Measures | Default port | Docs |
|---|---|---|---|
| `pcloud-exporter` | A pCloud account's storage quota and used space | 10064 | [exporter](cmd/pcloud-exporter/README.md), [chart](helm/pcloud-exporter/README.md) |
| `plex-exporter` | A Plex Media Server's version, playback sessions, library sizes and the bytes it sends | 10065 | [exporter](cmd/plex-exporter/README.md), [chart](helm/plex-exporter/README.md), [as a sidecar in the plex chart](https://github.com/kr4t0n/helm-charts/blob/main/charts/plex/README.md#metrics) |

Every exporter has a default port of its own, so several can run side by side on one host. Each exporter's README lists its metrics and environment variables, and `<name>.env.example` holds them with placeholder values. Copy it to `<name>.env`, which git ignores: one file per exporter, so a Secret or a container made from it holds no other exporter's token.

## Development

### Prerequisites

- Go 1.27.4, the version `go.mod` names.
- [pre-commit](https://pre-commit.com) and [gitleaks](https://github.com/gitleaks/gitleaks), for the commit hooks.
- Helm 3, to check the charts.
- Docker, optional, to build and check the images.

### Setup

```sh
git clone https://github.com/kr4t0n/narthex.git
cd narthex
pre-commit install
```

The hooks run gitleaks on the staged changes and gofmt on staged Go files.

### Checks

CI (`.github/workflows/ci.yml`, and `image.yml` for the image) runs these on every pull request and every push to `main`:

```sh
gofmt -l .                  # prints nothing
go mod tidy -diff           # prints nothing
go vet ./...
go tool staticcheck ./...
go test -race ./...
go tool govulncheck ./...
scripts/check-charts.sh
scripts/check-go-version.sh
gitleaks git --redact --no-banner
for name in pcloud-exporter plex-exporter; do   # every folder under cmd/
  docker build --build-arg EXPORTER=$name -t $name:ci .
  scripts/smoke/$name.sh --image $name:ci
done
```

The tests and the smoke check run against a fake API on loopback. They need no credential and no network. Without Docker, run the smoke check against a local build instead:

```sh
go build -o bin/ ./cmd/...
scripts/smoke/pcloud-exporter.sh bin/pcloud-exporter
scripts/smoke/plex-exporter.sh bin/plex-exporter
```

### Layout

```text
cmd/<name>/               an exporter's main package and its README
internal/<source>/        its API client and Prometheus collector, with tests and testdata/
internal/exporter/        shared by every exporter: the registry, the /metrics and /healthz server, the scrape cache and the URL checks
helm/<name>/              its Helm chart, with ci/ values that CI renders it with
scripts/smoke/<name>.sh   runs it against a fake API and checks /metrics
scripts/check-charts.sh   lints and renders every chart, and checks the image it pulls
scripts/check-go-version.sh  checks the Dockerfile's Go version against go.mod's
scripts/release-tag.sh    reads a release tag, <name>/v<version>
scripts/image-exists.sh   says whether an image tag can be pulled from Docker Hub
scripts/publish-charts.sh adds each chart that is ready to the Helm repository
Dockerfile                builds any exporter: --build-arg EXPORTER=<name>
```

AGENTS.md describes how the pieces fit, the conventions, and the steps for adding an exporter.

## Deployment

Each exporter runs as a container, or in Kubernetes from its Helm chart. plex-exporter can also run as a sidecar in Plex's own pod, as its README describes; the [plex chart](https://github.com/kr4t0n/helm-charts/blob/main/charts/plex/README.md#metrics) adds one with `metrics.enabled: true`. Released images are on Docker Hub as `kr4t0n/<name>`, tagged with the version. Released charts are in the Helm repository `https://kr4t0n.github.io/narthex/helm`:

```sh
helm repo add narthex https://kr4t0n.github.io/narthex/helm
helm repo update
helm search repo narthex
helm install pcloud-exporter narthex/pcloud-exporter --set pcloud.existingSecret=pcloud-exporter-token
```

A chart pulls `docker.io/kr4t0n/<name>:<appVersion>` by default. Each chart's README covers its values.

## Releases

Each exporter is released on its own, by a tag `<name>/v<version>`, such as `pcloud-exporter/v0.1.0`, on a commit that is on `main`:

1. `.github/workflows/image.yml` checks the tag, then builds the image and runs the smoke check on it, as on a pull request. It pushes the image as `kr4t0n/<name>:<major>.<minor>`, `:latest` and, last, `:<version>`. A pre-release such as `0.2.0-rc.1` gets only `:<version>`. Right before pushing, it refuses a version already on Docker Hub, so a published image tag never changes.
2. Then it runs `.github/workflows/helm-publish.yml`. That publishes each chart under `helm/` whose `version` isn't in the Helm repository yet, once its image can be pulled from Docker Hub. helm-publish also runs on each push to `main` that changes a chart, so a change to a chart alone ships when its `version` is bumped. A published chart version is never repackaged.

Pushes to `main` publish no image. Pull requests and pushes to `main` run `image.yml` with its login and push steps skipped. Pull requests never run `helm-publish.yml`.

### One-time setup

1. On Docker Hub, create an access token with Read & Write access, then add it and the account name as repository secrets:

   ```sh
   gh secret set DOCKERHUB_USERNAME --repo kr4t0n/narthex   # the Docker Hub account, kr4t0n
   gh secret set DOCKERHUB_TOKEN --repo kr4t0n/narthex      # the access token
   ```

   The first push of an exporter creates its repository on Docker Hub with the account's default visibility. Keep it public: the charts pull it without credentials, and helm-publish publishes a chart only once its image can be pulled that way.
2. The first release that publishes a chart creates the `gh-pages` branch. Then serve it with GitHub Pages (Settings, Pages, Deploy from a branch, `gh-pages`, `/ (root)`), or:

   ```sh
   gh api -X POST repos/kr4t0n/narthex/pages -f 'source[branch]=gh-pages' -f 'source[path]=/'
   ```

### Releasing an exporter

1. Open a pull request that sets `appVersion` in `helm/<name>/Chart.yaml` to the new version and bumps the chart's `version`. After it merges, helm-publish leaves that chart version out until its image exists.
2. Tag the commit on `main` and push the tag:

   ```sh
   git tag pcloud-exporter/v0.1.0 <commit>
   git push origin pcloud-exporter/v0.1.0
   ```

3. When `image.yml`'s run for the tag finishes, the image is on Docker Hub and the chart is in the Helm repository.

Tagging before the chart's bump also works: the image goes out with the tag, and the chart follows when the bump merges.

If a release run fails, open it in the Actions tab and choose "Re-run failed jobs":

- **The image job failed before `:<version>` was pushed** (in the build, the smoke check, the login, or the push of another tag). The re-run builds and smoke-checks again, checks Docker Hub, pushes every tag, then publishes the chart.
- **`:<version>` reached Docker Hub but the job still failed**, for example on an error after the upload. The re-run refuses, since the version is published. Run helm-publish from the Actions tab to publish the chart.
- **Only `charts` failed.** The re-run publishes the chart. Running helm-publish from the Actions tab does the same.
