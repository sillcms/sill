package emailsettings

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"gocms/api/internal/email"
	"gocms/api/internal/mailtexts"
	"gocms/api/internal/metrics"
	"gocms/api/internal/testdb"
)

func TestSendMetrics(t *testing.T) {
	pool := testdb.Open(t)
	for _, tc := range []struct {
		name string
		err  error
		off  bool
	}{
		{"sent", nil, false},
		{"refused", &email.Refusal{Code: 550}, false},
		{"withheld", email.ErrAddressMarked, false},
		{"failed", errors.New("broken connection"), false},
		{"off", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			instruments, err := metrics.New(provider)
			if err != nil {
				t.Fatal(err)
			}
			var mailer Mailer = &recordingMailer{err: tc.err}
			if tc.off {
				mailer = nil
			}
			message := email.Message{To: "ana@example.com", Subject: "Hi"}
			if tc.name == "withheld" {
				mailer = &recordingMailer{}
				message.Key = mailtexts.TokenExpiring.Key
				if _, err := pool.Exec(t.Context(), `INSERT INTO marked_addresses (id, address, kind, reason) VALUES ($1, $2, 'returned', 'test')`, uuid.New(), message.To); err != nil {
					t.Fatal(err)
				}
			}
			s := NewStore(pool, testConfig, mailer).WithMetrics(instruments)
			err = s.Send(t.Context(), message)
			if !tc.off && !errors.Is(err, tc.err) {
				t.Fatalf("Send = %v, want %v", err, tc.err)
			}
			var data metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &data); err != nil {
				t.Fatal(err)
			}
			var count int64
			for _, scope := range data.ScopeMetrics {
				for _, m := range scope.Metrics {
					if m.Name != "cms.mail.messages" {
						continue
					}
					for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
						if point.Value == 0 {
							continue // every result starts at zero
						}
						want := attribute.NewSet(attribute.String("result", tc.name))
						if !point.Attributes.Equals(&want) {
							t.Errorf("labels = %v, want %v", point.Attributes, want)
						}
						count += point.Value
					}
				}
			}
			want := int64(1)
			if tc.off {
				want = 0
			}
			if count != want {
				t.Errorf("count = %d, want %d", count, want)
			}
		})
	}
}
