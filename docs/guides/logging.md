# Logging

The API writes structured logs to stdout. Every record carries `service` (from
`OTEL_SERVICE_NAME`, default `go-cms`) and, when the binary has one, `version`.
The standard `log` package writes through the same handler, so even third-party
or leftover `log.Printf` output arrives as structured records. Those lines go to
stdout only, never to the [OpenTelemetry export](#opentelemetry-export).

## Format

`LOG_FORMAT` is `json` (the default) or `text`. JSON is for production, where a
collector parses stdout; text is for reading locally (`LOG_FORMAT=text` in
`.env.example`). A JSON line looks like:

```json
{"time":"2026-12-07T10:15:30.123456789+02:00","level":"INFO","msg":"request","service":"go-cms","method":"GET","path":"/about","route":"","status":200,"duration_ms":1.42,"bytes":9031,"request_id":"3f8a2c0e-...","cache":"hit","client_ip":"203.0.113.9","user_agent":"Mozilla/5.0"}
```

`LOG_LEVEL` sets the minimum level: `debug`, `info` (default), `warn` or `error`.

## Request logs

With `LOG_REQUESTS=true` (the default) the API listener and the public front
door each write one record per request, skipping `/healthz` and `/readyz`.
`LOG_REQUESTS=false` writes no request records. `LOG_REQUESTS=problems` writes
only a request whose status is 400 or above or that takes 1 second or longer.
For an event stream, the time the response stays open after the handler returns
is outside that measurement. The boolean spellings Go accepts keep their true
or false meaning, `problems` must be lowercase, and anything else refuses
startup. With `problems`, successful
fast requests can no longer be counted from the logs; the metrics still count
them. Fields:

| Field | Meaning |
|---|---|
| `method` | HTTP method |
| `path` | Request path, never the query string. A preview link shows as `/preview/[redacted]/` in every spelling of its path, as does a path with `..` where something follows a `preview` segment, and a path that is [escaped twice](caching-and-publishing.md#one-address-per-page) as `/[escaped twice]/` |
| `route` | The matched Fiber route pattern (such as `/api/v1/admin/entries/:id`), when Fiber knows it |
| `status` | Response status code |
| `duration_ms` | Handler time in milliseconds |
| `bytes` | Response body size in bytes |
| `request_id` | Correlation id, also returned in the `X-Request-Id` response header |
| `cache` | Front door only: `hit`, `miss`, `stale`, or `bypass` for requests that are never cached (static mode, media and other files, redirects, pages not found, non-GET). A page not found still costs a render: watch the `404` status, not `miss`, for a flood of made-up addresses |
| `client_ip` | Client IP |
| `user_agent` | User-Agent header |

The level follows the status: `info` below 400, `warn` for 4xx, `error` for
5xx. Request logs never contain `Authorization` headers, cookies, query
strings, bodies or tokens. When the error handler hides an internal error from
the client, the cause is logged once with the same `request_id`, so the two
lines join up.

## Events, correlation and secrets

Records that dashboards and alerts should key on carry a stable `event` field. Match on it, not on the message text:

| `event` | Level | When |
| --- | --- | --- |
| `request.failed` | error | A request ended in an internal error; the cause is logged, never sent to the client |
| `deploy.succeeded` / `deploy.failed` | info / error | A publish run finished |
| `deploy.hook_succeeded` / `deploy.hook_failed` | info / error | A deploy hook delivery finished; the hook is named, never its URL |
| `deploy.queue_failed` | error | The initial static build could not be queued |
| `deploy.pending_queue_failed` | error | A retried publish succeeded, but the publish of the changes still waiting could not be queued |
| `media.object_delete_retried` | warn | Deleted media files are still in storage because their delete ran out of attempts; they are being deleted again, and `count` says how many |
| `cache.purge_listener_stopped` | error | The front door stopped hearing purges, so cached pages may go stale |
| `cache.redirect_reload_failed` | warn | The redirect or site settings cache could not reload |
| `redirects.hit_flush_failed` | warn | Redirect hit counts could not be written; they are kept for the next try |
| `db.migration_applied` | info | A database migration ran at startup; `file` names it, `river/` and a number for the job queue's own |
| `db.migration_lock_timeout` | warn | A migration waited too long for a table lock at startup and will be tried again |
| `db.migration_deadlock` | warn | A migration and another session, such as a save on a server that still runs, waited for each other at startup. PostgreSQL ended the migration, which will be tried again |
| `metrics.job_count_failed` | warn | The number of waiting and failed jobs could not be read for one metrics export |
| `monitoring.switch_failed` | warn | This server could not apply a monitoring connection; one warning per version until a switch succeeds, without the error text or connection details |
| `monitoring.unknown_compression` | warn | An endpoint-configured OTLP compression variable holds a value the exporter does not recognize; `variable` names it and `used` says what applies instead, `gzip` or `none`. The value is not repeated |
| `server.stopped` | error | An HTTP server stopped unexpectedly |

Every record made during a request carries its `request_id` when the code logs through `logging.FromContext(ctx)`, the same id the client sees in `X-Request-Id`. When the request runs under an OpenTelemetry span, records also carry `trace_id` and `span_id`, so a log line opens its trace.

The database URL, deploy hook URLs and their signing secret, the bot signing key and the S3 secret access key are typed `logging.Secret` and print as `[redacted]` in any log record.

## OpenTelemetry export

Set `OTEL_EXPORTER_OTLP_ENDPOINT` and every record goes to stdout *and*, except
for lines from the standard `log` package, to the OTLP/HTTP endpoint, batched, and the server's metrics go to the same
endpoint. Use `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` or
`OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` to send only one signal or to split the
two. The environment exporters read the standard `OTEL_EXPORTER_OTLP_*`
variables themselves, so vendor tokens for them go in
`OTEL_EXPORTER_OTLP_HEADERS`. Those headers go to the log address and the
metrics address: when the two are different services, use
`OTEL_EXPORTER_OTLP_LOGS_HEADERS` and `OTEL_EXPORTER_OTLP_METRICS_HEADERS`. The OTel resource carries `service.name`,
`service.version` and `service.instance.id`. The instance id is a random UUID that changes each time the server starts; set
`OTEL_RESOURCE_ATTRIBUTES=service.instance.id=web-1` for a fixed one. For the environment's connection, exports are compressed
with gzip by default. `OTEL_EXPORTER_OTLP_COMPRESSION=none` turns compression
off; `OTEL_EXPORTER_OTLP_LOGS_COMPRESSION` and
`OTEL_EXPORTER_OTLP_METRICS_COMPRESSION` apply to one signal and win over the
general variable. The values are case-insensitive. Following the upstream
exporters, the logs exporter reads whitespace exactly while the metrics
exporter trims it. When an endpoint is set and the variable that applies to a
signal holds a value its exporter does not recognize, startup writes one
warning per variable with event `monitoring.unknown_compression`. It names the
variable and what is used instead: the general variable when only the one for a
signal is wrong, otherwise gzip. It never repeats the value. A connection
stored in the admin always uses gzip. On shutdown the exporters flush within 5
seconds. Without an endpoint or stored connection, nothing is exported.

A monitoring service can also be connected in the admin; see
[Connect a service in the admin](#connect-a-service-in-the-admin). Any
`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` or
`OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` wins over that stored connection.

When the service doesn't accept an export, the server writes the warning `monitoring export problem` with the signal and one of the codes listed under [See whether it arrives](#see-whether-it-arrives). The warning goes to stdout only, so it can't cause another export, and it never includes the service's answer or the address.

While metrics are sent, the server exports these instruments:

| Instrument | Kind | Labels | Meaning |
|---|---|---|---|
| `cms.frontdoor.requests` | counter in `{request}` | `cache_status` (`hit`, `miss`, `stale`, `bypass`), `lane` (`pages`, `queries`, `searches`) | Watch the hit share in each page-cache lane. |
| `cms.frontdoor.render.duration` | histogram in `ms` | none | Watch for slow completed Astro render calls. |
| `http.server.request.duration` | histogram in `s` | `http.request.method`, `http.route` when matched, `http.response.status_code`, `url.scheme`, `error.type` for 5xx | Watch API latency and the share of server errors. |
| `cms.publish.runs` | counter in `{run}` | `result` (`succeeded`, `failed`) | Watch failed publish runs. |
| `cms.publish.hook_deliveries` | counter in `{delivery}` | `result` (`succeeded`, `failed`) | Watch hooks that exhaust their retries; intermediate attempts and disabled or removed hooks do not count. |
| `cms.mail.messages` | counter in `{message}` | `result` (`sent`, `refused`, `withheld`, `failed`) | Watch mail-server refusals, marked addresses that withhold notifications, and other delivery failures. A mail that is tried again counts once for each try. |
| `cms.jobs.duration` | histogram in `s` | `kind`, `result` (`succeeded`, `failed`, `snoozed`) | Watch slow jobs and repeated failures; jobs that were cancelled or crashed count as failed. |
| `cms.jobs.discarded` | counter in `{job}` | none | Watch jobs that were given up because their last try failed. |
| `cms.jobs.count` | gauge in `{job}` | `state` (`waiting`, `running`, `retrying`, `discarded`) | Watch waiting or retrying work grow and investigate discarded jobs. |
| `db.client.connection.count` | observable up-down counter in `{connection}` | `db.client.connection.pool.name`, `db.client.connection.state` (`idle`, `used`) | Watch used connections approach the pool limit. |
| `db.client.connection.limit` | observable up-down counter in `{connection}` | `db.client.connection.pool.name` | Compare the pool's configured capacity with its used connections. |

API duration excludes `/healthz` and `/readyz`. Routes use Fiber's matched pattern,
such as `/api/v1/admin/entries/:id`, never the request path; a request without a
matching route has no `http.route`. A method the server doesn't know is refused
with `501` before it is measured, but a request too broken to have a method counts
as a `GET`, so such requests can raise the share of errors without a route. `error.type` contains only the numeric 5xx status.

Every server reports the same `cms.jobs.count` for its database, so take the
**maximum, not the sum**, across servers. Waiting includes available jobs and
scheduled or pending jobs whose time has come. Retrying means River's retryable
state. All four states report zero when empty. Each collection makes one grouped
query with a five-second timeout; a failed query is logged as
`metrics.job_count_failed` and omits that collection without stopping the other
instruments. Pool observations read in-memory statistics.
Each result of publish runs, deploy hooks and mail, and the discarded jobs, start at
zero with the server, so a first failure shows as an increase once a zero was
exported before it.
These collectors add no database queries to visitor requests.

## Connect a service in the admin

An administrator connects one service under **Integrations → Monitoring**, without the server's environment and without a restart:

1. Choose **Connect a monitoring service**.
2. Enter a name, the service's OTLP address, the name of the header that carries the key, and the key. The key is the whole value of the header, with a word such as `Basic` or `Bearer` in front when the service asks for it.
3. Choose whether to send logs, metrics or both, then **Connect**. Sill tries the service first and saves nothing when it refuses.

**Change** keeps the saved key while the address and the header name stay the same, and asks for it again when one of them changes. Saving a change also turns sending on. **Turn sending off** keeps the connection for later; **Remove** deletes the address and the key.

Right after a change the page can say that this server is still taking it over. Until then it may send to the earlier service, and the page offers no test log.

Sill stores one monitoring-service connection: a label, a base address, one header name and key, and a switch each for logs and metrics, at least one of them on. Sill adds `/v1/logs` and `/v1/metrics` to the base address. Connecting or replacing first tries the connection, as does turning it or a signal on: one test log when logs are on, one empty metrics export when metrics are on, without retrying and for ten seconds at most. A refused try saves nothing and answers with one of the fixed failure codes. Connecting, changing and removing reach every API server without a restart, within a minute even when a server misses the database notice.

The address is an absolute `https` URL without credentials, a query or a fragment, and it must be public. `MONITORING_ALLOW_PRIVATE_ADDRESSES=true` also allows plain `http` and loopback and private addresses for a collector on the same network; link-local and cloud metadata addresses stay refused. The header name is a valid HTTP field name, but not one HTTP or the exporter sets. The key is sealed in the database and the API only ever says `saved` or `unreadable`; no answer, log line, error or audit row carries the key or the service's answer. A stored connection follows no redirect and uses no proxy from the environment. When a server starts without `MONITORING_ALLOW_PRIVATE_ADDRESSES` and the stored address needs it, that server sends nothing and logs the warning `monitoring.address_refused`. A server whose `SESSION_ENCRYPTION_KEY` can't open the saved key also sends nothing and logs `monitoring.key_unreadable`; enter the key again. A restored database keeps the connection off until an administrator turns it on, which tries it again. When an endpoint variable configures monitoring, connecting through the admin answers `409` because the environment wins; a connection stored earlier can only be renamed, have its switches changed, or be removed; replacing its address, header name or key answers `409`. Turning it on tries it, but the server's logs and metrics keep going where the environment says.

## See whether it arrives

Open **Integrations → Monitoring** as an administrator. The page reads the memory of the server that answers it; with more than one API server, each server keeps its own status.

For logs and metrics the page shows whether the signal is sent, the host and port it is sent to, when the service last accepted an export, and the fixed failure when an export has failed since the last success. Before the first answer the state is **Waiting for the first answer**. A later success clears the failure state. The host never includes a user name, password, path or query, and no status or failure text includes a response body, header or token.

**Send a test log** sends one log record at once through the server's log settings and waits for the service's answer, for ten seconds at most. Search for the message `Test log from Sill`, or for event `monitoring.test`. The record has info level and the same service name and version as the server's other logs, and says nothing about the person who sent it. Its result also changes the logs status on the page.

An environment-configured exporter follows a redirect only when it keeps the request a POST on the same host, and never from HTTPS to HTTP, because the key headers would go along. Set the final address in `OTEL_EXPORTER_OTLP_ENDPOINT`. A stored connection follows no redirect: a 3xx answer is `not_found`.

A failure on the page is one of these fixed sentences:

| Code | Sentence |
| --- | --- |
| `key_refused` | The service refused the key. |
| `not_found` | The service has nothing at this address. |
| `rejected` | The service refused the data. |
| `rate_limited` | The service gets more than it allows. |
| `service_error` | The service had an error of its own. |
| `unreachable` | Sill can't reach the service. |
| `certificate` | Sill doesn't trust the service's certificate. |
| `timeout` | The service didn't answer in time. |

For the key and the address the page adds what to check: the variable when the server's environment sets the service, the field of the connection when an administrator connected it.

## Slow database queries

The PostgreSQL service in `docker-compose.yml` logs every statement that takes 500 ms or longer, without its parameter values:

```sh
docker compose logs postgres | grep duration:
```

It also loads `pg_stat_statements`, which counts calls and time per query. Create the extension once, in the `postgres` maintenance database: it reports on every database on the server, and there it stays out of the CMS's backups.

```sh
docker compose exec postgres psql -U cms -d postgres -c 'CREATE EXTENSION IF NOT EXISTS pg_stat_statements'
```

Then list the queries that take the most time in total:

```sh
docker compose exec postgres psql -U cms -d postgres -c "
  SELECT calls, round(mean_exec_time::numeric, 1) AS mean_ms,
         round(total_exec_time::numeric) AS total_ms, left(query, 100) AS query
  FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT 20"
```

A query with a high mean is slow by itself; one with many calls and a low mean is worth caching or batching. `SELECT pg_stat_statements_reset()` starts the counts again. On another PostgreSQL server, set `shared_preload_libraries`, `log_min_duration_statement` and `log_parameter_max_length=0` yourself, or check whether your provider already does.

## Recipes

### Observability tools

[Observability tools](monitoring-services.md) has the steps for Grafana Cloud, groundcover, Datadog, Splunk, Better Stack and an OpenTelemetry Collector, with a ready Grafana dashboard and alerts.

An agent that reads container output, such as groundcover's sensor, the Datadog agent or Docker's `splunk` logging driver, needs no change in Sill: the logs are JSON on stdout. It gets no metrics that way.

### docker compose

Stdout collection only works when Docker keeps the logs. Bound the container
log files in `docker-compose.yaml`:

```yaml
services:
  api:
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
```
