# Structured logs and optional OpenTelemetry export (#141)

The API writes plain-text lines through the standard `log` package (21 calls) and two `slog` calls, with no handler configured, no levels and no request logs. Operators run the CMS next to Groundcover, Splunk, Datadog, Grafana Loki and others. All of them collect a container's stdout, and most also accept OpenTelemetry (OTLP). So: structured JSON on stdout always, and OTLP when configured. No vendor SDKs.

## Build

1. **One logger.** New package `api/internal/logging`, with `Setup(cfg) (shutdown func(context.Context) error, err error)`, called first in `cmd/server/main.go`. It builds an `slog` handler and calls `slog.SetDefault`. The standard `log` package then writes through it too, so a missed `log.Printf` is still structured.
   - `LOG_FORMAT`: `json` (default) or `text` (for local development; `.env.example` sets `text`).
   - `LOG_LEVEL`: `debug`, `info` (default), `warn`, `error`.
   - Every record carries `service` (`OTEL_SERVICE_NAME`, default `go-cms`) and `version` (the build version, if one exists; otherwise leave it out).
2. **Replace the `log` calls** in `api/cmd/server/main.go` with `slog`, using a message plus attributes (`slog.Error("page cache listener stopped", "err", err)`). For `log.Fatalf`, use `slog.Error` followed by `os.Exit(1)`. `api/cmd/cms` (a CLI) keeps plain `log`.
3. **Request logs**, one record per request, on both the API app and the front door. Fields: `method`, `path` (without the query string), `route` (the matched route pattern, when Fiber knows it), `status`, `duration_ms`, `bytes`, `request_id` (the same id the problem-details work puts in `X-Request-Id`; reuse it if that has landed), `cache` (front door: `hit`, `miss` or `stale`), `client_ip` and `user_agent`.
   - Level: `info` for status below 400, `warn` for 4xx, `error` for 5xx. Skip `/healthz`.
   - Never log `Authorization`, cookies, query strings, request or response bodies, or tokens.
   - `LOG_REQUESTS=false` turns request logs off.
   - Internal errors that the error handler hides from clients are logged once, with `request_id` and the cause.
4. **OpenTelemetry export, optional.** When `OTEL_EXPORTER_OTLP_ENDPOINT` (or `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`) is set, records go to stdout *and* to an OTLP/HTTP logs exporter, through the `otelslog` bridge:
   - Dependencies allowed, with that reason: `go.opentelemetry.io/contrib/bridges/otelslog`, `go.opentelemetry.io/otel/sdk/log`, `go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp`.
   - Use a batch processor. The exporter reads the standard `OTEL_EXPORTER_OTLP_*` variables itself (headers carry the vendor token), so add no settings of our own for them.
   - The resource sets `service.name` and `service.version`.
   - Fan out to both handlers with `slog.NewMultiHandler` if the Go version has it, else a small fan-out handler.
   - On shutdown, flush the provider within 5 seconds.
   - Without the variable, nothing from OpenTelemetry is started.
   - Request records keep the request's context, so a trace id is attached when one exists. Adding tracing is out of scope.
5. **Docs:**
   - `docs/guides/logging.md` covers the format with an example line, levels, and request fields. It gives setup recipes for:
     - **Groundcover:** its sensor collects container stdout and parses JSON, so no change; or OTLP to its endpoint.
     - **Splunk:** an OpenTelemetry Collector with the `splunk_hec` exporter, or the Docker `splunk` logging driver, or OTLP to Splunk Observability.
     - **Datadog, Grafana Loki, Honeycomb:** OTLP or stdout.
     - **docker compose:** log rotation options.
   - `docs/reference/configuration.md` lists the settings.
6. **Tests:**
   - JSON output has the expected keys.
   - Text format works.
   - A request log line has no query string, no `Authorization` and no cookie.
   - Levels follow status, and `/healthz` is skipped.
   - A standard `log.Printf` comes out as structured JSON after `Setup`.
   - With an OTLP endpoint pointed at an `httptest` server, a record arrives there and still goes to stdout.
   - Without one, no exporter starts.

This adds dependencies and changes the front door, so the owner merges it.

## Done when

The server logs JSON lines with request logs, `LOG_FORMAT=text` gives readable lines locally, setting `OTEL_EXPORTER_OTLP_ENDPOINT` also ships logs over OTLP, and `scripts/check.sh` passes.
