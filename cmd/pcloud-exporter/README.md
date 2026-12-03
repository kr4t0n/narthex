# pcloud-exporter

Serves a pCloud account's storage quota and used space as Prometheus metrics. It reads them from pCloud's [`userinfo`](https://docs.pcloud.com/methods/general/userinfo.html) method.

## Metrics

| Metric | Type | Meaning | From `userinfo` |
|---|---|---|---|
| `pcloud_up` | gauge | 1 if the last call to pCloud succeeded, 0 if it failed | `result` is 0 |
| `pcloud_quota_bytes` | gauge | The account's storage quota, in bytes | `quota` |
| `pcloud_used_bytes` | gauge | Storage the account uses, in bytes | `usedquota` |
| `pcloud_scrape_duration_seconds` | gauge | How long the last call to pCloud took | |

The usual Go `go_*` and `process_*` metrics come too. No metric has labels: one exporter serves one account, and Prometheus's `job` and `instance` labels name it. Free space is `pcloud_quota_bytes - pcloud_used_bytes`.

pCloud is called when the exporter is scraped. Its answer, a failure included, then serves every scrape for nine tenths of `PCLOUD_REFRESH_INTERVAL`, counted from the call's start. So a scrape every interval calls pCloud every time, and several Prometheus servers scraping within one interval share a call. Each call times out after 5 s.

A call fails when pCloud is unreachable, answers with an error (an invalid token, say), or answers without the fields. Then `/metrics` shows `pcloud_up 0` and leaves the usage metrics out rather than repeating old values. The log gets one line saying why, with pCloud's `result` code when there is one. The process keeps running.

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `PCLOUD_ACCESS_TOKEN` | required | The account's OAuth access token; surrounding whitespace is ignored |
| `PCLOUD_API_URL` | `https://api.pcloud.com` | API host of the account's data center: `https://api.pcloud.com` (US) or `https://eapi.pcloud.com` (EU) |
| `PCLOUD_EXPORTER_LISTEN_ADDRESS` | `:10064` | Address `/metrics` and `/healthz` listen on |
| `PCLOUD_REFRESH_INTERVAL` | `60s` | An answer serves scrapes for nine tenths of this, as a positive Go duration; match it to the scrape interval |

`/healthz` answers `ok` without calling pCloud. Invalid configuration stops the exporter at startup with exit status 2.

## Getting an access token

pCloud issues OAuth access tokens to apps ([authorize](https://docs.pcloud.com/methods/oauth_2.0/authorize.html)):

1. Sign in at [My Apps](https://docs.pcloud.com/my_apps/), create an app, and note its client ID. If the app takes redirect URIs, add `http://localhost`.
2. In a browser, open `https://my.pcloud.com/oauth2/authorize?client_id=<client ID>&response_type=token&redirect_uri=http://localhost`, sign in, and approve the app.
3. pCloud sends the browser to `http://localhost/#access_token=…&token_type=bearer&uid=…&locationid=…&hostname=…`. That page won't load, and doesn't need to: everything is in the address.
4. Set `PCLOUD_ACCESS_TOKEN` to the `access_token` value, and `PCLOUD_API_URL` to `https://` followed by the `hostname` value.

The token gives access to the account. Keep it in `pcloud-exporter.env` or a Kubernetes Secret, never in a file git tracks.

## Running

Locally, from the repo root:

```sh
cp pcloud-exporter.env.example pcloud-exporter.env    # then set PCLOUD_ACCESS_TOKEN and PCLOUD_API_URL
set -a; . ./pcloud-exporter.env; set +a
go run ./cmd/pcloud-exporter
curl -s localhost:10064/metrics | grep '^pcloud_'
```

With Docker:

```sh
docker build --build-arg EXPORTER=pcloud-exporter -t pcloud-exporter .
docker run --rm -p 10064:10064 --env-file pcloud-exporter.env pcloud-exporter
```

Released images are on Docker Hub as `kr4t0n/pcloud-exporter:<version>`.

In Kubernetes, use the [Helm chart](../../helm/pcloud-exporter/README.md).

A Prometheus scrape config:

```yaml
scrape_configs:
  - job_name: pcloud
    scrape_interval: 60s
    static_configs:
      - targets: ['localhost:10064']
```
