# alerting-relay

Receives Alertmanager webhooks, aggregates alerts by group, and keeps a single Slack message per group up to date: firing posts the root message, follow-ups reply in its thread, and resolution edits the root message and drops a final thread reply.

## Build / test / run

```sh
go build ./cmd/alerting-relay
go test ./...
go run ./cmd/alerting-relay
```

## Development setup

`make setup` installs the pinned toolchain (`mise.toml`: go, helm, pre-commit) and registers the pre-commit git hooks (`.pre-commit-config.yaml`).

## Configuration

Set via environment variables:

| Variable         | Description                                                  |
|------------------|----------------------------------------------------------------|
| `DATABASE_URL`   | Postgres DSN, or `sqlite://path/to/file.db` (`sqlite://:memory:` for in-memory) |
| `SLACK_BOT_TOKEN`| Slack bot token. Requires the `chat:write` scope; add `channels:read`/`groups:read` and/or `usergroups:read` if `ROUTING_CONFIG`/`SLACK_TEAMS` use names/handles instead of IDs (see below) |
| `ROUTING_CONFIG` | Path to the YAML routing file (see [Routing](#routing)). Channel values may be a name or ID — names are resolved to IDs at startup (requires `channels:read`/`groups:read`); an unresolvable channel fails startup. In the Helm chart set `routing:` instead and the chart mounts the file. |
| `SLACK_CHANNELS` | **Deprecated**, ignored when `ROUTING_CONFIG` is set. JSON mapping cluster label -> `{"alerting": "...", "notifications": "...", "grafana_url": "..."}`; converted to a routing tree at startup (`"default"` catches alerts with no `cluster` label; severity `critical`/`high`/`warning` -> `alerting`, anything else -> `notifications`). |
| `SLACK_TEAMS`    | JSON mapping `team` label -> Slack user-group handle or ID, e.g. `{"platform": "platform-team"}`. Resolved to the group's ID at startup (requires `usergroups:read`) to render a real, notifying `<!subteam^ID>` mention; an unresolvable team logs a warning and falls back to plain `@team` text. |
| `ALERTMANAGER_URL` | Optional Alertmanager base URL. When set, inhibited alerts in a group's scope (cluster/namespace/workload, or alertname without a workload) are fetched from `/api/v2/alerts` and posted as one thread comment each |
| `ALERTMANAGER_USERNAME` / `ALERTMANAGER_PASSWORD` | Optional basic-auth credentials for `ALERTMANAGER_URL` |
| `WEBHOOK_TOKEN`  | Bearer token required on incoming `/webhook` requests           |
| `LOG_FORMAT`     | `text` (default) or `json`                                      |
| `LOG_LEVEL`      | `debug`, `info` (default), `warn`, or `error`                    |

### Routing

Alerts are routed by a tree modelled on Alertmanager's. A route applies when all its `matchers` match the alert's labels (`=`, `!=`, `=~`, `!~`; regexes are anchored; a missing label is `""`). The first matching child wins and is evaluated recursively; `channel` and `grafana_url` are inherited from the parent when unset. An alert that ends up with no channel is not routed (error).

```yaml
route:
  channel: "#catch-all"                  # root matches everything
  routes:
    - matchers: [cluster="prod"]
      grafana_url: https://grafana.prod.example
      channel: "#prod-notifications"
      routes:
        - matchers: [namespace=~"payments|billing", severity=~"critical|high|warning"]
          channel: "#pay-alerts"
        - matchers: [namespace=~"payments|billing"]
          channel: "#pay-notifications"
        - matchers: [severity=~"critical|high|warning"]
          channel: "#prod-alerts"
    - matchers: [source="argocd"]
      channel: "#deploys"
```

Alertmanager alerts are matched on their common labels.

Argo CD events (`/argocd`) have their own tree under `argocd_route`, same syntax, matched on the labels `cluster`, `namespace`, `app`, `repo` and `event` of the first event for a `cluster@revision` (later events stay in that message). Without `argocd_route` they use the alert tree (no `severity` label).

```yaml
argocd_route:
  channel: "#deploys"
  routes:
    - matchers: [cluster="prod", namespace=~"payments|billing"]
      channel: "#deploys-pay"
```

"Any cluster" is just a route without a `cluster` matcher (`cluster=~".+"` means "has a cluster"). Siblings are tried in order, so put specific routes first.

Listens on `:8080`, exposing `/webhook` (Alertmanager `webhook_configs` target), `/argocd` (Argo CD notifications target) and `/healthz`.

## Argo CD notifications

`POST /argocd` (same `Authorization: Bearer $WEBHOOK_TOKEN`) keeps one Slack message per `cluster@revision` (just `revision` when `cluster` is empty; the revision links to its GitHub commit when `repo` is a GitHub URL): the root lists every app on that revision with its latest status (worst status sets the colour), each event also replies in its thread, and the message closes once every app is `healthy` (a later event on the same revision starts a new thread). Channel is picked from `argocd_route` in the [routing tree](#routing) (or the alert tree if unset) using labels `cluster`, `namespace`, `app`, `repo` and `event`. Events are accumulated for 5 seconds per revision, so a burst costs one root update and one combined thread reply instead of one per event (events queued in the last few seconds are lost on restart). When an app starts or finishes syncing a newer revision, it is dropped from its older open messages on the same cluster, and a message left with no apps is edited to "Superseded" and closed. Send `healthy` both after a successful sync (including syncs that changed nothing) and on every transition into Healthy, otherwise recoveries and no-op syncs never close their message. Body fields: `app`, `event` (`syncing`, `synced`, `progressing`, `sync-failed`, `degraded`, `healthy`), `revision`, `cluster`, `namespace`, `repo`, `message`, `url`. Example `argocd-notifications-cm`:

```yaml
service.webhook.relay: |
  url: http://alerting-relay/argocd
  headers: [{name: Authorization, value: Bearer $relay-token}, {name: Content-Type, value: application/json}]
template.relay-base: |
  webhook:
    relay:
      method: POST
      body: |
        {"app":"{{.app.metadata.name}}","repo":"{{.app.spec.source.repoURL}}","cluster":"{{.app.spec.destination.name}}",
         "namespace":"{{.app.spec.destination.namespace}}","revision":"{{.app.status.sync.revision}}",
         "event":"EVENT","message":"{{.app.status.operationState.message}}",
         "url":"{{.context.argocdUrl}}/applications/{{.app.metadata.name}}"}
```

Define one template per event (`EVENT` = `syncing` etc.) and subscribe via triggers `on-sync-running`, `on-sync-succeeded`, `on-sync-failed`, `on-health-degraded`, `on-deployed`/health-healthy.

## Layout

- `cmd/alerting-relay` — entrypoint: config loading and the relay logic wiring Slack + Postgres together
- `internal/webhook` — Alertmanager webhook payload types
- `internal/slack` — Slack Block Kit rendering and posting
- `internal/store` — Postgres persistence of alert-group -> Slack message state
- `charts/alerting-relay` — Helm chart for deploying the relay to Kubernetes

## Deploying with Helm

The chart is published as an OCI artifact to GHCR on every push to `main`/`v*` tags (`.github/workflows/helm-publish.yml`):

```sh
helm install alerting-relay oci://ghcr.io/next-gen-infrastructure/charts/alerting-relay --version 0.1.0 \
  --set ingress.host=alerting-relay.example.com
```

`image.repository` defaults to `ghcr.io/next-gen-infrastructure/alerting-relay` (the image published by `docker-publish.yml`); override `image.tag` to pin a specific version instead of `latest`.

By default the chart references a pre-existing Secret and ConfigMap (names configurable via `secret.name`/`configMap.name`, default `alerting-relay`) providing the app's env vars (`DATABASE_URL`, `SLACK_BOT_TOKEN`, `WEBHOOK_TOKEN`, `SLACK_TEAMS`) — bring your own however you manage config. Or set `secret.create`/`configMap.create` to `true` with `secret.content`/`configMap.content` to have the chart create them for you. See `charts/alerting-relay/values.yaml` for the full set of configurable values (replica count, image, service port, ingress class/annotations, resources).

## License

Apache-2.0, see [LICENSE](LICENSE).
