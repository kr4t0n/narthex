# AGENTS.md

narthex is a collection of Prometheus exporters in one Go module. README.md covers setup, the checks and the layout. This file covers how the code fits together and the rules for changing it.

## Architecture

- One Go module, `github.com/kr4t0n/narthex`. Each exporter has a binary under `cmd/<name>/`, an image built by the shared `Dockerfile` (`--build-arg EXPORTER=<name>`), and a Helm chart under `helm/<name>/`.
- `internal/<source>/` holds an exporter's API client and its `prometheus.Collector`. `cmd/<name>/main.go` reads the environment, builds the client and the collector, and hands them to `internal/exporter`.
- `internal/exporter` is everything the exporters share:
  - `NewRegistry` registers the Go and process collectors plus the exporter's own.
  - `Handler` serves `GET /metrics` and `GET /healthz`.
  - `Serve` shuts down gracefully when its context ends, which `main` ties to SIGINT and SIGTERM.

  Share more only once a second exporter repeats it.
- In pcloud-exporter, `Collector.Collect` calls `Client.UserInfo` (POST `/userinfo`) and keeps the result, failures included, for nine tenths of the refresh interval, counted from the call's start. It holds a mutex across the call, so concurrent scrapes share one call.

## Decisions

- Configuration comes only from environment variables, with no flags and no config file, so `.env`, `docker run --env-file` and the chart's `env` all set the same names. Each name starts with the source, as in `PCLOUD_...`.
- Invalid configuration exits at startup with status 2. Its error never quotes a URL's user, password or query, which can hold a secret. An upstream failure never exits. It shows as `<source>_up 0`, with the usage metrics left out rather than stale, and one log line per failed call.
- Upstream is called on scrape, and a result answers every scrape for nine tenths of the interval from its call's start. Scrapes one interval apart therefore each make a call, even when their timing wobbles. Several Prometheus servers or a fast scrape config can't multiply calls to a rate-limited API, and a bad credential isn't retried on every scrape. Measuring from the call's end instead would make scrapes one interval apart call only every other time.
- No label identifies the account (no email, no user id). One process serves one account, and Prometheus's `job` and `instance` labels name it.
- Upstream URLs must be HTTPS. `http://` is accepted only for a loopback host, for the fake APIs in tests and smoke scripts. Redirects are not followed.
- `/healthz` never calls upstream, so probes cost nothing and an upstream outage doesn't restart pods.
- Each exporter has its own default port, listed in README.md's exporter table. pcloud-exporter's is 10064, which had no entry in Prometheus's [default port allocations](https://github.com/prometheus/prometheus/wiki/Default-port-allocations) when it was chosen.

## Conventions

- Metric names start with `<source>_` and end in their base unit (`_bytes`, `_seconds`). Help text is one sentence. `testutil.CollectAndLint` checks the names.
- Tests run against `httptest` servers that answer with hand-written fixtures from `internal/<source>/testdata/`, shaped like the examples in the upstream docs. No test or fixture holds a real credential, and none reaches the network.
- Tests pin:
  - each metric's exposition, with `testutil.CollectAndCompare`;
  - for each kind of failure, `<source>_up 0` with no usage metrics;
  - that scrapes one interval apart each make a call, with a fake fetcher that moves the clock forward by the call's duration;
  - where the credential goes in the request;
  - that the credential appears in no log line and nowhere in `/metrics`.
- Each exporter has a `scripts/smoke/<name>.sh`. It runs a command, or `--image <image>`, against a fake API on loopback and checks `/metrics`. CI's `image` job runs it for each exporter in its matrix.
- Each chart has values files in `ci/`, which `.helmignore` leaves out of the package. `scripts/check-charts.sh` lints and renders every chart with each of them. Bump a chart's `version` on every change to the chart; its `appVersion` names the image tag it pulls.
- GitHub Actions are pinned by commit SHA with the tag in a comment, and the Dockerfile's base images by tag and digest. The golang image's version stays equal to `go.mod`'s go line, which `scripts/check-go-version.sh` checks in CI's `lint` job.

## Adding an exporter

1. `internal/<source>/`: the client, the collector, their tests, and `testdata/`.
2. `cmd/<name>-exporter/`: `main.go`, and a `README.md` covering the metrics, the environment variables, how to get the credential, and how to run it.
3. `helm/<name>-exporter/` with its `ci/` values, and `scripts/smoke/<name>-exporter.sh`.
4. Register it:
   - add `<name>-exporter` to the `image` job's matrix in `.github/workflows/ci.yml`;
   - add a row to README.md's exporter table;
   - add its variables to `.env.example`.
5. Give it a default port that no other exporter here uses.

## Gotchas

- pCloud reports errors in the JSON body, with a non-zero `result` and a message in `error`. Its docs don't say what HTTP status an error answer has. The client fails on any of these: a status other than 200, a missing `result`, a non-zero `result`, or a missing `quota` or `usedquota`.
- The field names come from pCloud's docs, whose footer is dated 2014, not from a recorded answer. The fixtures follow the docs.
- Quotas are 64-bit, as pCloud's docs require. Decode them into `int64`.
- Each account lives in the US or the EU data center, and calls must go to that data center's host, `api.pcloud.com` or `eapi.pcloud.com`. pCloud's OAuth redirect names the host in `hostname`. The exporter doesn't detect it; `PCLOUD_API_URL` sets it.
- The access token is trimmed of surrounding whitespace, since a Secret made from a file often keeps the file's final newline.
- The access token goes in the POST body (pCloud's HTTP JSON protocol takes parameters by GET or POST). So it never sits in a URL that Go's `*url.Error`, a proxy or an access log would print.
- pCloud rate-limits by IP, with error 4000, "Too many login tries from this IP address."
- `helm lint` doesn't fail on a template's `fail`; only `helm template` does. That's why `check-charts.sh` runs both.

## Known gaps

- No exporter is checked against its live API in CI. pcloud-exporter's first real call happens on its first deployment.
- No publish workflow exists yet. Images (Docker Hub, `kr4t0n/<name>`) and charts aren't published, so the image each chart pulls by default doesn't exist yet.
- `main` has no branch protection yet.
