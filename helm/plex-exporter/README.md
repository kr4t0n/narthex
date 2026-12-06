# plex-exporter Helm chart

Runs [plex-exporter](../../cmd/plex-exporter/README.md) on its own, beside a Plex Media Server that runs anywhere it can reach over HTTPS. It installs:

- a Deployment with one replica (every replica would call Plex on its own);
- a Service on port 10065;
- a Secret holding the token, unless you name one of your own;
- optionally, a Prometheus Operator ServiceMonitor.

Install it once per server. A chart that runs Plex can instead run the exporter as a sidecar in Plex's own pod, where it calls `http://127.0.0.1:32400` and the token never leaves the pod; this chart is for every other case.

## Install

From narthex's Helm repository, with the token in a Secret you manage:

```sh
kubectl create secret generic plex-exporter-token --from-env-file=plex-exporter.env
helm repo add narthex https://kr4t0n.github.io/narthex/helm
helm install plex-exporter narthex/plex-exporter \
  --set plex.existingSecret=plex-exporter-token \
  --set plex.url=https://plex.example.com
```

From a checkout of this repo, install `helm/plex-exporter` instead of `narthex/plex-exporter`.

`--from-env-file=plex-exporter.env` takes the token from that file, under the key `PLEX_TOKEN` that `plex.existingSecretKey` names by default. Setting `plex.token` instead makes the chart create the Secret, and then the token is also stored in the release's values.

To reach Plex's own HTTPS on its Service or an IP address, set `plex.url` to that address and `plex.tlsServerName` to a name on Plex's certificate, `<anything>.<hash>.plex.direct`. The exporter's README says where to find `<hash>`.

The chart pulls `docker.io/kr4t0n/plex-exporter:<appVersion>` by default, the exporter release this chart version was published for. To run another build, set `image.repository` and `image.tag`.

To be scraped through the Prometheus Operator, set `serviceMonitor.enabled=true`, plus the labels your Prometheus selects ServiceMonitors by in `serviceMonitor.labels`. Prometheus's `job` label is then the Service's name, which tells one server's release from another's.

## Values

| Key | Default | Purpose |
|---|---|---|
| `plex.url` | `""` | The server, as `https://<host>[:<port>]`; required |
| `plex.tlsServerName` | `""` | The name Plex's certificate is checked against, when `url`'s host isn't on it |
| `plex.refreshInterval` | `60s` | A refresh serves scrapes for nine tenths of this, as a positive Go duration; match it to the scrape interval, at most 60 s for `plex_sent_bytes_total` |
| `plex.token` | `""` | The token, kept in a Secret the chart creates |
| `plex.existingSecret` | `""` | A Secret of your own holding the token; set this or `token` |
| `plex.existingSecretKey` | `PLEX_TOKEN` | The key holding the token in `existingSecret` |
| `image.registry` / `image.repository` / `image.tag` | `docker.io` / `kr4t0n/plex-exporter` / `""` | The image; an empty tag takes the chart's `appVersion` |
| `image.pullPolicy` | `""` | Empty lets Kubernetes choose |
| `imagePullSecrets` | `[]` | Secrets for a private registry |
| `service.type` / `service.port` / `service.annotations` | `ClusterIP` / `10065` / `{}` | The Service |
| `serviceMonitor.enabled` | `false` | Create a ServiceMonitor |
| `serviceMonitor.interval` / `serviceMonitor.scrapeTimeout` | `60s` / `10s` | Its scrape interval and timeout |
| `serviceMonitor.labels` | `{}` | Extra labels on it, such as `release: kube-prometheus-stack` |
| `resources` | 5m CPU and 16Mi requested, 64Mi limit | The container's resources |
| `podSecurityContext` / `securityContext` | non-root uid 65532, read-only root, no capabilities | Pod and container security |
| `livenessProbe` / `readinessProbe` | enabled, on `/healthz` | The probes, which never call Plex |
| `podAnnotations`, `nodeSelector`, `tolerations`, `affinity` | empty | Pod placement and annotations |
| `nameOverride` / `fullnameOverride` | `""` | Resource names |

The chart refuses to render with neither `token` nor `existingSecret` set, or with both set. It also refuses a `url` that isn't `https://<host>[:<port>]`, a `tlsServerName` that isn't a host name, and a `refreshInterval` that isn't a positive Go duration with a unit, such as `60s`. The exporter would refuse each of them at startup, except that it also takes `http://` on a loopback host, which only a sidecar in Plex's pod can use.
