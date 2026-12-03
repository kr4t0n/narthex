# plex-exporter

Serves a Plex Media Server's version, its playback sessions and the size of its libraries as Prometheus metrics. It reads them from the server's own HTTP API, as Plex documents it at [developer.plex.tv/pms](https://developer.plex.tv/pms/).

## Metrics

| Metric | Type | Labels | Meaning | From |
|---|---|---|---|---|
| `plex_up` | gauge | | 1 if the last refresh succeeded, 0 if any call in it failed | |
| `plex_server_info` | gauge | `version` | Always 1; the server's version is the label | `GET /`: `version` |
| `plex_sessions` | gauge | `kind`, `state` | Playback sessions | `GET /status/sessions`: each session's `Part` and `Stream` decisions, and `Player.state` |
| `plex_sessions_bandwidth_bytes_per_second` | gauge | `location` | Bandwidth the sessions use | each session's `Session.bandwidth` (kbps) and `Session.location` |
| `plex_library_items` | gauge | `section`, `type` | Top-level items in a library section: movies, shows, artists or photos | `GET /library/sections/all`, then each section's `totalSize` |
| `plex_scrape_duration_seconds` | gauge | | How long the last refresh took | |

The usual Go `go_*` and `process_*` metrics come too.

- `kind` is `directplay`, `directstream` (only the container changes), `transcode` (a stream is transcoded, or a subtitle burned in), or `unknown` when the session doesn't say.
- `state` is `playing`, `paused`, `buffering`, or `other`.
- `location` is `lan`, `wan`, or `unknown`.

Every `kind` and `state` pair, and every `location`, is reported, as 0 when no session has it. `section` is the section's title and `type` its type; two sections with the same title and type are added up.

No label names a user, a media title, a device, an address or the server: one exporter serves one server, and Prometheus's `job` and `instance` labels name it.

Plex is called when the exporter is scraped. A refresh makes one call each to `/`, `/status/sessions` and `/library/sections/all`, plus one per library section. Its result, a failure included, then serves every scrape for nine tenths of `PLEX_REFRESH_INTERVAL`, counted from the refresh's start. So a scrape every interval refreshes every time, and several Prometheus servers scraping within one interval share a refresh. Each refresh times out after 5 s.

A refresh fails when Plex is unreachable, or any call answers with a status other than 200 (a bad token, say), or with something other than the expected JSON. Then `/metrics` shows `plex_up 0` and leaves every other `plex_*` metric out rather than repeating old values. The log gets one line saying which call failed and why. The process keeps running.

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `PLEX_TOKEN` | required | The server's token; surrounding whitespace is ignored |
| `PLEX_URL` | `http://127.0.0.1:32400` | The server, as a scheme and host; `https://` unless the host is loopback |
| `PLEX_TLS_SERVER_NAME` | | With an `https://` URL whose host isn't on Plex's certificate, the name to check it against, such as `abc.<hash>.plex.direct` |
| `PLEX_EXPORTER_LISTEN_ADDRESS` | `:10065` | Address `/metrics` and `/healthz` listen on |
| `PLEX_REFRESH_INTERVAL` | `60s` | A refresh serves scrapes for nine tenths of this, as a positive Go duration; match it to the scrape interval |

The default `PLEX_URL` is the server in the exporter's own pod, where the exporter runs as a sidecar. Anywhere else, set `PLEX_URL` to an HTTPS address: Plex behind a proxy or ingress with a certificate for its own name, or Plex's own HTTPS on port 32400. Plex's own certificate names only `*.<hash>.plex.direct`, so with `PLEX_URL` on an IP address or a Service name, set `PLEX_TLS_SERVER_NAME` to any name under it.

`/healthz` answers `ok` without calling Plex. Invalid configuration stops the exporter at startup with exit status 2.

## Getting a token

`/status/sessions` answers only the server owner's token. Plex documents how an app gets one, in [Authenticating with Plex](https://developer.plex.tv/pms/#section/API-Info/Authenticating-with-Plex). These are its steps, for a terminal and a browser:

1. Pick a client identifier, any random string such as the output of `uuidgen`, and use it in every step.
2. Create a PIN:
   ```sh
   curl -X POST 'https://plex.tv/api/v2/pins?strong=true' \
     -H 'Accept: application/json' \
     -H 'X-Plex-Product: narthex plex-exporter' \
     -H 'X-Plex-Client-Identifier: <client identifier>'
   ```
   Note the answer's `id` and `code`.
3. Open `https://app.plex.tv/auth#?clientID=<client identifier>&code=<code>&context%5Bdevice%5D%5Bproduct%5D=narthex%20plex-exporter` in a browser, and sign in as the server's owner.
4. Read the account's token from the claimed PIN, the answer's `authToken`:
   ```sh
   curl 'https://plex.tv/api/v2/pins/<id>' \
     -H 'Accept: application/json' \
     -H 'X-Plex-Client-Identifier: <client identifier>'
   ```
5. List the account's servers with it:
   ```sh
   curl 'https://clients.plex.tv/api/v2/resources?includeHttps=1&includeRelay=1&includeIPv6=1' \
     -H 'Accept: application/json' \
     -H 'X-Plex-Product: narthex plex-exporter' \
     -H 'X-Plex-Client-Identifier: <client identifier>' \
     -H 'X-Plex-Token: <authToken>'
   ```
   Set `PLEX_TOKEN` to your server's `accessToken`. Its `connections` list the server's addresses; an `https://<address>.<hash>.plex.direct:32400` one gives the `<hash>` for `PLEX_TLS_SERVER_NAME`.

The PIN's token shows up as "narthex plex-exporter" in the account's Authorized Devices, where removing it revokes that token. Plex doesn't document whether that also revokes the server's `accessToken`, the one the exporter uses, nor any narrower token: treat the server's token as giving access to the whole Plex account. Keep it in `plex-exporter.env` or a Kubernetes Secret, never in a file git tracks.

## Running

Locally, from the repo root, against a server on this machine:

```sh
cp plex-exporter.env.example plex-exporter.env    # then set PLEX_TOKEN
set -a; . ./plex-exporter.env; set +a
go run ./cmd/plex-exporter
curl -s localhost:10065/metrics | grep '^plex_'
```

With Docker, against a server elsewhere:

```sh
docker build --build-arg EXPORTER=plex-exporter -t plex-exporter .
docker run --rm -p 10065:10065 --env-file plex-exporter.env -e PLEX_URL=https://plex.example.com plex-exporter
```

Released images are on Docker Hub as `kr4t0n/plex-exporter:<version>`.

In Kubernetes, either:

- run it as a sidecar container in Plex's pod, with only `PLEX_TOKEN` set, so it calls Plex on the pod's loopback and the token never leaves the pod. Give it a liveness probe on `/healthz` and no readiness probe: a sidecar that isn't ready takes the whole pod, Plex included, out of its Service. Or
- run it on its own from the [Helm chart](../../helm/plex-exporter/README.md), once per server.

A Prometheus scrape config:

```yaml
scrape_configs:
  - job_name: plex
    scrape_interval: 60s
    static_configs:
      - targets: ['localhost:10065']
```
