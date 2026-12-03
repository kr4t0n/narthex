# pcloud-exporter Helm chart

Runs [pcloud-exporter](../../cmd/pcloud-exporter/README.md). It installs:

- a Deployment with one replica (every replica would call pCloud on its own);
- a Service on port 10064;
- a Secret holding the token, unless you name one of your own;
- optionally, a Prometheus Operator ServiceMonitor.

## Install

From narthex's Helm repository, with the token in a Secret you manage:

```sh
kubectl create secret generic pcloud-exporter-token --from-env-file=pcloud-exporter.env
helm repo add narthex https://kr4t0n.github.io/narthex/helm
helm install pcloud-exporter narthex/pcloud-exporter \
  --set pcloud.existingSecret=pcloud-exporter-token \
  --set pcloud.apiUrl=https://eapi.pcloud.com    # for an account in the EU data center
```

From a checkout of this repo, install `helm/pcloud-exporter` instead of `narthex/pcloud-exporter`.

`--from-env-file=pcloud-exporter.env` takes the token from that file, under the key `PCLOUD_ACCESS_TOKEN` that `pcloud.existingSecretKey` names by default. Setting `pcloud.accessToken` instead makes the chart create the Secret, and then the token is also stored in the release's values.

The chart pulls `docker.io/kr4t0n/pcloud-exporter:<appVersion>` by default, the exporter release this chart version was published for. To run another build, set `image.repository` and `image.tag`.

To be scraped through the Prometheus Operator, set `serviceMonitor.enabled=true`, plus the labels your Prometheus selects ServiceMonitors by in `serviceMonitor.labels`.

## Values

| Key | Default | Purpose |
|---|---|---|
| `pcloud.apiUrl` | `https://api.pcloud.com` | API host of the account's data center, `https://api.pcloud.com` or `https://eapi.pcloud.com` |
| `pcloud.refreshInterval` | `60s` | An answer serves scrapes for nine tenths of this, as a positive Go duration; match it to the scrape interval |
| `pcloud.accessToken` | `""` | The token, kept in a Secret the chart creates |
| `pcloud.existingSecret` | `""` | A Secret of your own holding the token; set this or `accessToken` |
| `pcloud.existingSecretKey` | `PCLOUD_ACCESS_TOKEN` | The key holding the token in `existingSecret` |
| `image.registry` / `image.repository` / `image.tag` | `docker.io` / `kr4t0n/pcloud-exporter` / `""` | The image; an empty tag takes the chart's `appVersion` |
| `image.pullPolicy` | `""` | Empty lets Kubernetes choose |
| `imagePullSecrets` | `[]` | Secrets for a private registry |
| `service.type` / `service.port` / `service.annotations` | `ClusterIP` / `10064` / `{}` | The Service |
| `serviceMonitor.enabled` | `false` | Create a ServiceMonitor |
| `serviceMonitor.interval` / `serviceMonitor.scrapeTimeout` | `60s` / `10s` | Its scrape interval and timeout |
| `serviceMonitor.labels` | `{}` | Extra labels on it, such as `release: kube-prometheus-stack` |
| `resources` | 5m CPU and 16Mi requested, 64Mi limit | The container's resources |
| `podSecurityContext` / `securityContext` | non-root uid 65532, read-only root, no capabilities | Pod and container security |
| `livenessProbe` / `readinessProbe` | enabled, on `/healthz` | The probes, which never call pCloud |
| `podAnnotations`, `nodeSelector`, `tolerations`, `affinity` | empty | Pod placement and annotations |
| `nameOverride` / `fullnameOverride` | `""` | Resource names |

The chart refuses to render with neither `accessToken` nor `existingSecret` set, or with both set. It also refuses an `apiUrl` that isn't `https://<host>`, and a `refreshInterval` that isn't a positive Go duration with a unit, such as `60s`. The exporter would refuse both at startup.
