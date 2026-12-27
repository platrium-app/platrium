# Dashboards and Alerts

For the metrics that the engine, the worker and Conduit report to OpenTelemetry. They are made for metrics that are kept in Prometheus, or in something that answers its queries, such as Mimir.

| File | What it shows |
|---|---|
| `grafana/dashboards/overview.json` | Is something wrong, and where? Start here. |
| `grafana/dashboards/transfers.json` | Uploads, downloads and storage |
| `grafana/dashboards/worker.json` | The worker, its queues and its jobs |
| `grafana/dashboards/databases.json` | The database, the key-value store and Redis |
| `grafana/dashboards/conduit.json` | Conduit and WOPI |
| `prometheus/alerts.yaml` | Alerts, such as files that are stuck and queues that nobody reads |

## Send the metrics

Set this for the engine, the worker and Conduit:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318
```

To try it out, `grafana/otel-lgtm` has a collector, Prometheus and Grafana in one container. Run this in the root of the repository, and open http://localhost:4000:

```bash
docker run --rm -p 4000:3000 -p 4318:4318 \
  -v "$PWD/telemetry/grafana/provisioning/dashboards/platrium.yaml:/otel-lgtm/grafana/conf/provisioning/dashboards/platrium.yaml:ro" \
  -v "$PWD/telemetry/grafana/dashboards:/etc/grafana/dashboards/platrium:ro" \
  grafana/otel-lgtm
```

## Add the dashboards to a Grafana that you have

**By hand:** in Grafana, open **Dashboards > New > Import** and upload the files. The menu at the top of each dashboard chooses the Prometheus to ask.

**By itself:** put `grafana/dashboards` into `/etc/grafana/dashboards/platrium`, and `grafana/provisioning/dashboards/platrium.yaml` into `/etc/grafana/provisioning/dashboards`. Grafana loads them when it starts.

## Add the alerts

Name `alerts.yaml` under `rule_files` in the configuration of Prometheus. They only say that something is wrong. Who gets to know it is up to your Alertmanager.

## Change a dashboard

Change it in Grafana, export it as JSON, and replace the file. Keep the menu for the data source, so that it works for others. `go test -count=1 ./internal/infra/telemetry` in `engine` fails if a dashboard or an alert uses a metric that doesn't exist.
