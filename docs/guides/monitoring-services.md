# Observability tools

Send logs and metrics to the service you already use. Sill sends its logs and metrics by OpenTelemetry (OTLP over HTTP). Some services take them directly from Sill. For the others you run an OpenTelemetry Collector, a small program that receives the data from Sill and passes it on in the service's own format.

| Service | Logs | Metrics |
| --- | --- | --- |
| [Grafana Cloud](#grafana-cloud) | directly | directly |
| [groundcover](#groundcover) | directly | directly |
| [Datadog](#datadog) | directly or through a collector | only through a collector |
| [Splunk Cloud and Splunk Enterprise](#splunk) | through a collector | through a collector |
| [Splunk Observability Cloud](#splunk) | not covered here | through a collector |
| [Better Stack](#better-stack) | directly | directly, unless it refuses cumulative metrics |
| [Any other service](#any-other-service) | directly if it takes OTLP over HTTP with one key header | the same, if it takes cumulative metrics |

These steps come from each service's own documentation, and Sill's side is tested with local receivers. Version 0.167.0 of the collector accepts all four collector files below, and each passed a running Sill server's recorded data to a local stand-in for the service in its own format. **None of the services has been tried with a real account yet.**

## Connect directly

You need an administrator account in Sill, and the server's environment must not already set an `OTEL_EXPORTER_OTLP_*ENDPOINT` variable, because the environment wins.

1. Open **Integrations → Monitoring** and choose **Connect a monitoring service**.
2. Enter the address, header name and key from the service's section below.
3. Choose logs, metrics or both, then **Connect**. Sill tries the service first and saves nothing when it refuses.
4. Choose **Send a test log** and search for `Test log from Sill` in the service.

Enter the base address, without `/v1/logs` or `/v1/metrics`: Sill adds those. To configure the server's environment instead, see [OpenTelemetry export](logging.md#opentelemetry-export).

Sill's service name is `go-cms` unless the server sets `OTEL_SERVICE_NAME`.

## Grafana Cloud

In the Grafana Cloud portal, open your stack's **OpenTelemetry** tile, choose **Configure** and generate a token. The page shows the values as environment variables:

| In Sill | From Grafana Cloud |
| --- | --- |
| Address | `OTEL_EXPORTER_OTLP_ENDPOINT`, such as `https://otlp-gateway-prod-us-east-0.grafana.net/otlp` |
| Header | `Authorization` |
| Key | the value after `Authorization=` in `OTEL_EXPORTER_OTLP_HEADERS`, with the word `Basic` and one space in front. When the page shows `Basic%20`, enter a space in place of `%20` |

First searches, in **Explore**:

- Logs: `{service_name="go-cms"} |= "Test log from Sill"`
- Metrics, server errors per second: `sum(rate(http_server_request_duration_seconds_count{job="go-cms", http_response_status_code=~"5.."}[5m]))`

Grafana Cloud turns the dots in metric names into underscores and adds the unit and `_total`, so `cms.publish.runs` becomes `cms_publish_runs_total`. Source: [Send data to the Grafana Cloud OTLP endpoint](https://grafana.com/docs/grafana-cloud/send-data/otlp/send-data-otlp/).

## groundcover

This is for a Sill that runs outside the clusters where groundcover is installed. Inside such a cluster, groundcover's sensor already collects the container's JSON logs; see [Sending from Kubernetes Pods](https://docs.groundcover.com/collect-data/opentelemetry/sending-from-kubernetes-pods) for the metrics.

In groundcover, open **Settings → Ingestion keys**. Copy the BYOC endpoint and create an ingestion key of the type **Third Party**.

| In Sill | From groundcover |
| --- | --- |
| Address | `https://` and the BYOC endpoint |
| Header | `apikey` |
| Key | the ingestion key |

Search the logs for `Test log from Sill`. Source: [Ingestion endpoints](https://docs.groundcover.com/collect-data/byoc/ingestion-endpoints).

## Datadog

**Don't send metrics to Datadog directly.** Its OTLP address takes only delta metrics, and Sill sends cumulative ones. Datadog answers such an export with success and drops the data, so Sill's page would say that the metrics are accepted while none arrive. Send them [through a collector](#run-a-collector), which converts them.

For logs alone, connect directly and switch **Metrics** off:

| In Sill | From Datadog |
| --- | --- |
| Address | the OTLP logs address for your Datadog site, without `/v1/logs` at the end |
| Header | `dd-api-key` |
| Key | an API key of your organization |

[Datadog's page for OTLP logs](https://docs.datadoghq.com/opentelemetry/setup/otlp_ingest/logs/) shows the address after you choose your site. A `403` answer can also mean that the address belongs to another site.

Search the logs for `service:go-cms "Test log from Sill"`. A request line carries the HTTP status in `status`, the field Datadog reads as the log's level. Source for the metrics rule: [Datadog OTLP metrics intake](https://docs.datadoghq.com/opentelemetry/setup/otlp_ingest/metrics/).

## Splunk

Splunk Cloud and Splunk Enterprise receive data through their HTTP Event Collector (HEC), which doesn't speak OTLP. Create a HEC token in Splunk, then [run a collector](#run-a-collector) with the `splunk_hec` exporter. Metrics need a metrics index of their own, so the example uses one token and index for each.

Search the logs for `index=sill_logs "Test log from Sill"`.

Splunk Observability Cloud receives metrics through the collector's `signalfx` exporter, with the access token and realm of your organization.

## Better Stack

In Better Stack, add a source of the type **OpenTelemetry**. Its page shows an ingesting host and a source token.

| In Sill | From Better Stack |
| --- | --- |
| Address | `https://` and the ingesting host |
| Header | `Authorization` |
| Key | `Bearer`, one space and the source token |

Better Stack's page doesn't say whether it accepts cumulative metrics, the only kind Sill sends. If the metrics look wrong there, switch **Metrics** off and keep the logs. Search the logs for `Test log from Sill`. Source: [Better Stack OpenTelemetry](https://betterstack.com/docs/logs/open-telemetry/).

## Any other service

Connect directly when the service offers an OTLP address over HTTPS, takes its key in one request header, and accepts cumulative metrics. Otherwise run a collector: it also helps when the service needs several headers, or when you want to send the same data to two places.

## Run a collector

The examples need the **contrib** version of the collector, and use the setting names of version 0.167.0. Put one of the files below next to `docker-compose.yml` as `otel-collector.yaml`.

Datadog, for logs and metrics:

```yaml
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318

exporters:
  datadog:
    api:
      site: ${env:DD_SITE}
      key: ${env:DD_API_KEY}

service:
  pipelines:
    logs:
      receivers: [otlp]
      exporters: [datadog]
    metrics:
      receivers: [otlp]
      exporters: [datadog]
```

Splunk Cloud or Splunk Enterprise, for logs and metrics:

```yaml
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318

exporters:
  splunk_hec/logs:
    endpoint: ${env:SPLUNK_HEC_URL}
    token: ${env:SPLUNK_LOGS_TOKEN}
    index: sill_logs
  splunk_hec/metrics:
    endpoint: ${env:SPLUNK_HEC_URL}
    token: ${env:SPLUNK_METRICS_TOKEN}
    index: sill_metrics

service:
  pipelines:
    logs:
      receivers: [otlp]
      exporters: [splunk_hec/logs]
    metrics:
      receivers: [otlp]
      exporters: [splunk_hec/metrics]
```

Splunk Observability Cloud, for metrics only:

```yaml
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318

exporters:
  signalfx:
    access_token: ${env:SPLUNK_ACCESS_TOKEN}
    realm: ${env:SPLUNK_REALM}

service:
  pipelines:
    metrics:
      receivers: [otlp]
      exporters: [signalfx]
```

A service that takes OTLP, for logs and metrics, with its base address and headers:

```yaml
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318

exporters:
  otlp_http:
    endpoint: https://otlp.example.com
    headers:
      x-api-key: ${env:SERVICE_KEY}

service:
  pipelines:
    logs:
      receivers: [otlp]
      exporters: [otlp_http]
    metrics:
      receivers: [otlp]
      exporters: [otlp_http]
```

Add the collector in a `docker-compose.override.yml`, which Docker Compose reads by itself. This one passes the keys for Datadog; name your service's variables instead, and keep their values in `.env`:

```yaml
services:
  otel-collector:
    image: otel/opentelemetry-collector-contrib:0.167.0
    restart: unless-stopped
    command: ["--config=/etc/otelcol/config.yaml"]
    volumes:
      - ./otel-collector.yaml:/etc/otelcol/config.yaml:ro
    environment:
      DD_SITE: ${DD_SITE}
      DD_API_KEY: ${DD_API_KEY}

  api:
    environment:
      OTEL_EXPORTER_OTLP_ENDPOINT: http://otel-collector:4318
```

With a collector for metrics only, replace `OTEL_EXPORTER_OTLP_ENDPOINT` with `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT: http://otel-collector:4318/v1/metrics`, so that Sill sends it no logs. This variable takes the full address.

The collector publishes no port, so only the other containers reach it. Keep it that way: its receiver asks for no key.

Start both with `docker compose --profile app up -d`. **Integrations → Monitoring** then shows `otel-collector:4318` as set by the server's environment, and **Send a test log** works from there. With metrics only there is no test log: wait until the page shows when the metrics were last accepted, then look for `cms.jobs.count` in the service. "Accepted" on that page means that the **collector** took the data. Whether the service took it is in the collector's own log: `docker compose logs otel-collector`.

To connect the collector in the admin instead, leave `OTEL_EXPORTER_OTLP_ENDPOINT` out and set `MONITORING_ALLOW_PRIVATE_ADDRESSES: "true"` on the `api` service; Sill otherwise refuses private addresses and plain `http`. Enter `http://otel-collector:4318` as the address. The form also requires a header name and a key, although the collector asks for neither: enter `X-Collector` and any word.

## Grafana dashboard and alerts

Two files show and watch the metrics once they reach a Prometheus or a service that stores them under Prometheus names, such as Grafana Cloud:

- [grafana-dashboard.json](https://github.com/sillcms/sill/blob/main/docs/guides/monitoring/grafana-dashboard.json): API errors and response times, the page cache, publish runs, deploy hooks, mail, jobs and database connections. In Grafana, open **Dashboards → New → Import**, upload the file, and choose your Prometheus under **Data source** at the top of the dashboard.
- [alerts.yml](https://github.com/sillcms/sill/blob/main/docs/guides/monitoring/alerts.yml): alert rules in Prometheus format. Save the file next to `prometheus.yml` and add it there under `rule_files`. Prometheus only raises the alerts; sending them to you is the job of its Alertmanager.

| Alert | Raised when |
| --- | --- |
| `SillAPIErrors` | More than 5 % of the API requests get a 5xx answer for 5 minutes, and there are more than about 5 in 5 minutes |
| `SillPublishFailed` | A publish run failed in the last 15 minutes |
| `SillDeployHookFailed` | A deploy hook failed after all its retries in the last 15 minutes |
| `SillJobsPileUp` | More than 100 jobs wait for 10 minutes |
| `SillJobDiscarded` | A job was given up after its last try in the last 15 minutes. Jobs that the queue gives up without running them, such as after a crash during the last try, show only in `cms.jobs.count` |
| `SillMailNotDelivered` | More than about 3 mails were refused or failed in 30 minutes |
| `SillDatabasePoolNearlyUsedUp` | A server uses more than 90 % of its database connections for 5 minutes |

The limits are starting points: change them to fit your site. Prometheus estimates an increase from the values it has, so a limit on a small number is not exact, above all when metrics arrive less often than every minute. No metric shows that the front door has lost its connection for clearing pages, so search the logs for that one. In Grafana with Loki: `{service_name="go-cms"} | event="cache.purge_listener_stopped"`.

Both files were tried with a running Sill, Prometheus 3.17.0 and Grafana 13.4.1 on one computer. The import into Grafana Cloud and the log search haven't been tried. To send metrics to your own Prometheus 3, start it with `--web.enable-otlp-receiver` and set `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` to its address followed by `/api/v1/otlp/v1/metrics`. Before you do:

- **Keep the whole Prometheus port private.** Prometheus listens on every network interface without a password, so whoever reaches the port can read all metrics and write false ones. Limit it with `--web.listen-address`, or set a password and TLS with `--web.config.file`.
- **Keep another service's key to itself.** A key in `OTEL_EXPORTER_OTLP_HEADERS` goes to every address you set, Prometheus included. Put the key of a log service in `OTEL_EXPORTER_OTLP_LOGS_HEADERS`.
- **A service connected in the admin stops receiving** logs and metrics as soon as the environment sets one of the endpoint variables.
- **Several servers** that send to one Prometheus are told apart by `service.instance.id`, a random UUID that changes at each start. Set `OTEL_RESOURCE_ATTRIBUTES=service.instance.id=web-1` for a fixed one.

## When nothing arrives

| What you see | What to check |
| --- | --- |
| The service refused the key | The whole header value, including a word such as `Basic`, and whether the key may write logs and metrics |
| The service has nothing at this address | The base address: no `/v1/logs` at the end, and the right region or site |
| Accepted, but no metrics in Datadog | Metrics go to Datadog directly; send them through a collector |
| Accepted by the collector, but nothing in the service | The collector's log |
| Logs arrive, but `cms.jobs.count` looks too high | Take the maximum across servers, not the sum |

The [logging guide](logging.md) lists every metric, the logged events and each failure the page can show.
