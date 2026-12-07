# AGENTS.md

narthex is a collection of Prometheus exporters in one Go module. README.md covers setup, the checks and the layout. This file covers how the code fits together and the rules for changing it.

## Architecture

- One Go module, `github.com/kr4t0n/narthex`. Each exporter has a binary under `cmd/<name>/`, an image built by the shared `Dockerfile` (`--build-arg EXPORTER=<name>`), and a Helm chart under `helm/<name>/`.
- `internal/<source>/` holds an exporter's API client and its `prometheus.Collector`. `cmd/<name>/main.go` reads the environment, builds the client and the collector, and hands them to `internal/exporter`.
- `internal/exporter` is everything the exporters share:
  - `NewRegistry` registers the Go and process collectors plus the exporter's own.
  - `Handler` serves `GET /metrics` and `GET /healthz`.
  - `Serve` shuts down gracefully when its context ends, which `main` ties to SIGINT and SIGTERM.
  - `Cache` keeps an upstream call's result, failures included, for nine tenths of the refresh interval, counted from the call's start. It holds a mutex across the call, so concurrent scrapes share one call.
  - `UpstreamURL` and `NoRedirects` apply the URL rules under "Decisions".

  Share more only once a second exporter repeats it.
- Each collector's `Collect` gets its result through a `Cache`:
  - pcloud-exporter's from `Client.UserInfo` (POST `/userinfo`);
  - plex-exporter's from `Client.Snapshot`, one refresh that calls GET `/`, `/status/sessions`, `/library/sections/all` and one size-0 page per section, and fails whole when any of those calls fails. Last it calls GET `/statistics/bandwidth`, whose failure goes in `Snapshot.BandwidthErr` instead. The collector adds that answer's rows into `plex_sent_bytes_total` inside the refresh (`sentTally` in `internal/plex/sent.go`), so scrapes that share a cached refresh never add them twice.

## Decisions

- Configuration comes only from environment variables, with no flags and no config file, so `<name>.env`, `docker run --env-file` and the chart's `env` all set the same names. Each name starts with the source, as in `PCLOUD_...`.
- Invalid configuration exits at startup with status 2. Its error never quotes a URL's user, password or query, which can hold a secret. An upstream failure never exits. It shows as `<source>_up 0`, with the other metrics left out rather than stale, and one log line per failed call (per failed refresh in plex-exporter). plex-exporter's bandwidth statistics are the one exception: they need Plex Pass and Plex's spec doesn't define them, so their failure leaves out only `plex_sent_bytes_total`, with `plex_up` 1 and one log line per refresh.
- Upstream is called on scrape, and a result answers every scrape for nine tenths of the interval from its call's start. Scrapes one interval apart therefore each make a call, even when their timing wobbles. Several Prometheus servers or a fast scrape config can't multiply calls to a rate-limited API, and a bad credential isn't retried on every scrape. Measuring from the call's end instead would make scrapes one interval apart call only every other time.
- No label identifies the account (no email, no user id), and none in plex-exporter names a viewer, a media title, a device, an address or the server. One process serves one account or one server, and Prometheus's `job` and `instance` labels name it.
- Upstream URLs must be HTTPS, except on a loopback host. Loopback serves the fake APIs in tests and smoke scripts, and an upstream in the exporter's own pod: plex-exporter can run as a sidecar beside Plex and call `http://127.0.0.1:32400`, so its token never leaves the pod. Redirects are not followed.
- `/healthz` never calls upstream, so probes cost nothing and an upstream outage doesn't restart pods.
- Each exporter has its own default port, listed in README.md's exporter table. pcloud-exporter's is 10064 and plex-exporter's 10065, neither of which had an entry in Prometheus's [default port allocations](https://github.com/prometheus/prometheus/wiki/Default-port-allocations) when they were chosen. That page's Plex entry, 9594, belongs to another project's exporter.

## Releases

README.md's "Releases" section has the steps; these are the reasons.

- Each exporter is released on its own, by a tag `<name>/v<version>` on a commit that is on `main`. `.github/workflows/image.yml` reads it with `scripts/release-tag.sh`, then builds that exporter's image and smoke-checks it as a pull request does. It pushes `kr4t0n/<name>` as `:<major>.<minor>`, `:latest` and, last, `:<version>`, with `docker push` of the image the smoke check ran. A pre-release only gets `:<version>`. Pushes to `main` publish no image, so every tag on Docker Hub is a release, and one exporter's tag touches no other exporter's repository.
- A version already on Docker Hub is refused, so a published image tag, which a published chart pins, never changes. The `image` job checks right before it logs in, not the `exporters` job, because re-running failed jobs reruns `image` and the jobs after it but keeps `exporters`' earlier result, and a rebuilt image differs from the published one (metadata-action stamps its `created` label). `:<version>` goes last, so a push that fails partway leaves the version unpublished, and a re-run finishes the release instead of refusing it.
- `.github/workflows/helm-publish.yml` runs `scripts/publish-charts.sh` on `main`'s tip, after each push to `main` that changes a chart and at the end of each release. It adds a chart version when two things hold: gh-pages doesn't have it yet, and `docker.io/kr4t0n/<chart>:<appVersion>` can be pulled from Docker Hub without logging in, as the cluster pulls it. So the Helm repository never offers a chart whose image is missing, and the order of tag and bump doesn't matter. Bumping a chart's `version` is what publishes a change to it. `check-charts.sh` checks that each chart pulls exactly that image.
- Only the Docker Hub login step reads the two secrets, through `secrets.*`. Pull requests and pushes to `main` skip it and the push, and pull requests never run helm-publish. Only helm-publish's job gets `contents: write`, which image.yml's `charts` job grants to its call, to push gh-pages.
- Images are built for linux/amd64 only, because every node of the cluster is amd64. The build stage cross-compiles, so linux/arm64 would cost no emulation. Adding it means pushing from buildx instead of `docker push`, and the smoke check then runs only the amd64 image.

## Conventions

- Metric names start with `<source>_` and end in their base unit (`_bytes`, `_seconds`). Help text is one sentence. `testutil.CollectAndLint` checks the names.
- Tests run against `httptest` servers that answer with hand-written fixtures from `internal/<source>/testdata/`, shaped like the examples in the upstream docs. No test or fixture holds a real credential, and none reaches the network.
- Tests pin:
  - each metric's exposition, with `testutil.CollectAndCompare`;
  - for each kind of failure, `<source>_up 0` with no other metrics from upstream (for plex-exporter's bandwidth statistics, every metric but `plex_sent_bytes_total`);
  - for a counter added up from overlapping answers, that no row is counted twice, across refreshes and across scrapes that share one;
  - that scrapes one interval apart each make a call, with a fake fetcher that moves the clock forward by the call's duration;
  - where the credential goes in the request;
  - that the credential appears in no log line and nowhere in `/metrics`.
- Each exporter has a `scripts/smoke/<name>.sh`. It runs a command, or `--image <image>`, against a fake API on loopback and checks `/metrics`. `image.yml`'s `image` job runs it for every exporter under `cmd/`.
- Each chart has values files in `ci/`, which `.helmignore` leaves out of the package. `scripts/check-charts.sh` lints and renders every chart with each of them, and fails unless every render pulls only `docker.io/kr4t0n/<name>:<appVersion>`, so `ci/` values leave the image alone. Bump a chart's `version` on every change to the chart; its `appVersion` names the image tag it pulls.
- GitHub Actions are pinned by commit SHA with the tag in a comment, and the Dockerfile's base images by tag and digest. The golang image's version stays equal to `go.mod`'s go line, which `scripts/check-go-version.sh` checks in CI's `lint` job.

## Adding an exporter

1. `internal/<source>/`: the client, the collector, their tests, and `testdata/`.
2. `cmd/<name>-exporter/`: `main.go`, and a `README.md` covering the metrics, the environment variables, how to get the credential, and how to run it.
3. `helm/<name>-exporter/` with its `ci/` values, and `scripts/smoke/<name>-exporter.sh`. The chart is named after its folder and pulls `docker.io/kr4t0n/<name>-exporter:<appVersion>`.
4. Register it:
   - add a row to README.md's exporter table;
   - add `<name>-exporter.env.example` with its variables, and only its own, since the docs build Secrets and containers from the whole file.

   The workflows need no change: `image.yml` builds every folder under `cmd/`, and helm-publish publishes every chart under `helm/`.
5. Give it a default port that no other exporter here uses.
6. Release it with a tag `<name>-exporter/v<version>` once it is on `main`, as README.md's "Releases" says.

## Gotchas

- pCloud reports errors in the JSON body, with a non-zero `result` and a message in `error`. Its docs don't say what HTTP status an error answer has. The client fails on any of these: a status other than 200, a missing `result`, a non-zero `result`, or a missing `quota` or `usedquota`.
- The field names come from pCloud's docs, whose footer is dated 2014, not from a recorded answer. The fixtures follow the docs.
- Quotas are 64-bit, as pCloud's docs require. Decode them into `int64`.
- Each account lives in the US or the EU data center, and calls must go to that data center's host, `api.pcloud.com` or `eapi.pcloud.com`. pCloud's OAuth redirect names the host in `hostname`. The exporter doesn't detect it; `PCLOUD_API_URL` sets it.
- The access token is trimmed of surrounding whitespace, since a Secret made from a file often keeps the file's final newline.
- The access token goes in the POST body (pCloud's HTTP JSON protocol takes parameters by GET or POST). So it never sits in a URL that Go's `*url.Error`, a proxy or an access log would print.
- pCloud rate-limits by IP, with error 4000, "Too many login tries from this IP address."
- plex-exporter follows Plex's own API spec, [developer.plex.tv/pms](https://developer.plex.tv/pms/), version 1.2.5, read on 2026-12-02. It says "Supported in PMS >= 1.43.6"; older servers may answer differently. The fixtures follow its examples and schemas, not a recorded answer, except the bandwidth statistics', which it doesn't define.
- Plex answers XML unless a request sends `Accept: application/json`. The client always sends it, and any other answer fails the refresh (for the bandwidth statistics, only that call).
- The spec's `/status/sessions` schema doesn't define the `decision` fields the session kind comes from. Only that endpoint's example shows `Part.decision` (`directplay`); the values `directplay`, `transcode` and `none` for a part, and `copy`, `transcode`, `burn` and the rest for a stream, come from the transcode-decision schema (`mediaContainerWithDecision`). `kindOf` is therefore an inference, and anything it doesn't recognise is `unknown`. Of these values, only a part's `directplay` is known to have come from a real server (see "Known gaps"). Community clients read `TranscodeSession.videoDecision` instead, which the spec doesn't define, so the exporter doesn't.
- A library section's size comes from a page of size 0 (`X-Plex-Container-Start: 0`, `X-Plex-Container-Size: 0`). The spec says such an answer gives the total in `totalSize` or the `X-Plex-Container-Total-Size` header, and that an answer may not be paginated at all, in which case `size` counts every item.
- The spec allows `/status/sessions` only for an admin's token. Whatever status a shared user's token gets there fails the refresh, so it shows as `plex_up 0`. `/` answers the owner's `myPlexUsername` and the server's `friendlyName`; neither reaches a label.
- The token goes only in the `X-Plex-Token` header, never in a query parameter, though Plex takes both. So it never sits in a URL that Go's `*url.Error`, a proxy or an access log would print. The only query the exporter sends is `timespan=6` on `/statistics/bandwidth`, which `get` takes as an argument of its own, so its own errors name the path alone.
- `/statistics/bandwidth` isn't in Plex's spec. What it counts, and that it needs Plex Pass, come from Plex's support article 200871837 ("Server Status and Dashboard"); the `timespan` values (6 per second, 4 per hour, 3 per day, 2 per week, 1 per month) and the row's fields from python-plexapi's `PlexServer.bandwidth`; the rest from two reads of a real server's answer on 2026-12-05, about 10 s apart. Each read kept only `at`, `timespan`, `lan` and `bytes`, summed the rows by second and `lan` flag, and printed its row count, its oldest and newest second, and its newest 20 sums, so nobody has seen Plex's separate per-device rows. Seconds are whole, with rows only for seconds that sent bytes, and the rows reach back about two minutes (116 and 132 s from oldest to newest). `lan` is JSON `true` or `false`. The 13 seconds both printouts showed were unchanged; the rest of the 102 s the reads shared wasn't compared. The counter's hold-back assumes Plex adds only to its newest second. While one stream played on a real server, the counter stayed within about 2% of the pod's transmit bytes, both over seven minutes of it and since the pod started (see "Known gaps"), so nothing contradicted that there, though a loss smaller than that margin wouldn't show. Each row also gives an account and a device by id, and the answer lists their names; the client doesn't decode any of them. The fixtures follow that shape with made-up values.
- Plex's own HTTPS certificate names only `*.<hash>.plex.direct` (the spec gives servers' URLs as `https://{IP-description}.{identifier}.plex.direct:{port}`). `PLEX_TLS_SERVER_NAME` checks it when `PLEX_URL` is an IP address or a Service name.
- Plex ignores `127.0.0.1` in its "allowed without auth" networks once the server is signed in to an account (Plex support article 200430283), so a sidecar still needs a token.
- A sidecar in Plex's pod gets a liveness probe and no readiness probe: a container that isn't ready takes the whole pod, Plex included, out of its Service.
- `helm lint` doesn't fail on a template's `fail`; only `helm template` does. That's why `check-charts.sh` runs both.
- `helm repo index --merge` rewrites the entry, `created` time included, of every tarball in the folder it indexes. `publish-charts.sh` therefore indexes new tarballs in a folder of their own and merges the old index into that, which keeps published entries as they were.
- For a repository that doesn't exist, Docker Hub's registry answers 401, not 404, even with an anonymous pull token. `image-exists.sh` reads both as "can't be pulled".

## Known gaps

- No exporter is checked against its live API in CI. Both have made real calls since their first deployments, pcloud-exporter's from 2026-12-02 and plex-exporter's from 2026-12-04, each reading `<source>_up` 1. The live checks of the plex-exporter 0.1.1 rollout on 2026-12-06, between 03:46 and 03:49Z and between 07:27 and 07:29Z, read it on two servers, one of them streaming and the other idle:
  - `plex_sessions` read `kind="directplay"`, with `state` `playing` and `paused`, at most one session each. That comes from the metric alone: the checks recorded neither the raw answer nor the kind Plex's own dashboard showed.
  - `plex_sent_bytes_total` read 0 on each new pod's first scrape, then only rose: on `lan` and `wan` on the streaming server, on `wan` alone on the idle one, with `unknown` at 0 on both. None of the six series dropped over the 211 one-minute samples up to 07:28Z, and neither server logged a failed bandwidth call.
  - Over about seven minutes of the stream, the counter (`lan` plus `wan`) grew by 3,031,803,370 B from 03:41:04Z to 03:48:04Z (6.88 MiB/s), and the pod's `eth0` transmit bytes (cAdvisor's `container_network_transmit_bytes_total`) by 2,997,443,251 B from 03:40:53Z to 03:47:51Z (6.83 MiB/s), so the counter's rate was 100.77% of `eth0`'s. Since the pod started, with `eth0` interpolated to 03:48:04Z, the counter held about 98% of `eth0`'s bytes (3,266 against about 3,330 MB). The first check put that margin down to TCP and TLS framing, scrape traffic and the held-back newest second, a reading rather than a measured split, and saw no sign of Plex adding bytes to older seconds.
  - Still unseen: a session Plex transcodes or direct-streams, so `kindOf`'s other answers haven't met a real server, and Plex's separate per-device bandwidth rows.
- No pull request runs the release path. image.yml's login and push steps run only for a release tag, and helm-publish only for a release, a push to `main` that changes a chart, or by hand. A pull request runs image.yml with those steps skipped.
- `main`'s ruleset names its required checks one by one. A new exporter's `image (<name>-exporter)` check isn't required until it is added there, by hand, after the exporter lands: a required check that has never reported blocks every pull request.
