# narthex

Prometheus exporters for services that have no exporter of their own. Each exporter is its own binary, container image and Helm chart, built from one Go module.

## Exporters

| Exporter | Measures | Default port | Docs |
|---|---|---|---|
| `pcloud-exporter` | A pCloud account's storage quota and used space | 10064 | [exporter](cmd/pcloud-exporter/README.md), [chart](helm/pcloud-exporter/README.md) |

Every exporter has a default port of its own, so several can run side by side on one host. Each exporter's README lists its metrics and environment variables; `.env.example` holds them all with placeholder values.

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

CI (`.github/workflows/ci.yml`) runs these on every pull request and every push to `main`:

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
docker build --build-arg EXPORTER=pcloud-exporter -t pcloud-exporter:ci .
scripts/smoke/pcloud-exporter.sh --image pcloud-exporter:ci
```

The tests and the smoke check run against a fake API on loopback. They need no credential and no network. Without Docker, run the smoke check against a local build instead:

```sh
go build -o bin/ ./cmd/pcloud-exporter
scripts/smoke/pcloud-exporter.sh bin/pcloud-exporter
```

### Layout

```text
cmd/<name>/               an exporter's main package and its README
internal/<source>/        its API client and Prometheus collector, with tests and testdata/
internal/exporter/        shared by every exporter: the registry and the /metrics and /healthz server
helm/<name>/              its Helm chart, with ci/ values that CI renders it with
scripts/smoke/<name>.sh   runs it against a fake API and checks /metrics
scripts/check-charts.sh   lints and renders every chart
scripts/check-go-version.sh  checks the Dockerfile's Go version against go.mod's
Dockerfile                builds any exporter: --build-arg EXPORTER=<name>
```

AGENTS.md describes how the pieces fit, the conventions, and the steps for adding an exporter.

## Deployment

Each exporter runs as a container, or in Kubernetes from its Helm chart. Images are meant for Docker Hub as `kr4t0n/<name>`, which is the image each chart pulls by default. Nothing is published yet, so for now build the image yourself and install the chart from a checkout.
