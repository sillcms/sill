package logging

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

// Secret holds a value that must never reach a log line.
type Secret string

func (Secret) LogValue() slog.Value { return slog.StringValue("[redacted]") }

func (Secret) String() string { return "[redacted]" }

// Format covers every verb, including %#v and %x, which bypass String.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "[redacted]") }

// MarshalJSON keeps a Secret out of encoding/json output, including slog's
// JSON handler when a struct holding one is logged as a single attribute.
func (Secret) MarshalJSON() ([]byte, error) { return json.Marshal("[redacted]") }

// MarshalText keeps a Secret out of text encodings such as encoding.TextMarshaler
// consumers. encoding/json does not call it for string-kinded map keys.
func (Secret) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

type requestIDCtxKey struct{}

// FromContext returns the default logger, carrying the request id when ctx
// belongs to a request.
func FromContext(ctx context.Context) *slog.Logger {
	if id, ok := ctx.Value(requestIDCtxKey{}).(string); ok {
		return slog.Default().With("request_id", id)
	}
	return slog.Default()
}

// contextHandler adds trace and span ids to records made under an active span.
type contextHandler struct{ next slog.Handler }

func (h contextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h contextHandler) Handle(ctx context.Context, record slog.Record) error {
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		record = record.Clone()
		record.AddAttrs(slog.String("trace_id", span.TraceID().String()), slog.String("span_id", span.SpanID().String()))
	}
	return h.next.Handle(ctx, record)
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{next: h.next.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{next: h.next.WithGroup(name)}
}
