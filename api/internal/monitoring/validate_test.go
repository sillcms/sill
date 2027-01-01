package monitoring_test

import (
	"errors"
	"strings"
	"testing"

	"gocms/api/internal/logging"
	"gocms/api/internal/monitoring"
	"gocms/api/internal/testdb"
)

func TestConnectValidatesTheConnectionInput(t *testing.T) {
	pool := testdb.Open(t)
	store, err := monitoring.NewStore(pool, "test session encryption key", false)
	if err != nil {
		t.Fatal(err)
	}
	valid := monitoring.Input{
		Label: "Operations", Address: "https://otel.example.test", HeaderName: "x-api-key",
		Key: logging.Secret("key"), Logs: true, Metrics: false,
	}
	for _, test := range []struct {
		name   string
		change func(*monitoring.Input)
		field  string
	}{
		{"empty label", func(in *monitoring.Input) { in.Label = " " }, "label"},
		{"long label", func(in *monitoring.Input) { in.Label = strings.Repeat("l", 121) }, "label"},
		{"relative address", func(in *monitoring.Input) { in.Address = "/otlp" }, "address"},
		{"plain http", func(in *monitoring.Input) { in.Address = "http://otel.example.test" }, "address"},
		{"user in address", func(in *monitoring.Input) { in.Address = "https://user@otel.example.test" }, "address"},
		{"query in address", func(in *monitoring.Input) { in.Address = "https://otel.example.test/?x=1" }, "address"},
		{"empty query in address", func(in *monitoring.Input) { in.Address = "https://otel.example.test/?" }, "address"},
		{"fragment in address", func(in *monitoring.Input) { in.Address = "https://otel.example.test/#x" }, "address"},
		{"empty fragment in address", func(in *monitoring.Input) { in.Address = "https://otel.example.test/#" }, "address"},
		{"long address", func(in *monitoring.Input) { in.Address = "https://" + strings.Repeat("a", 490) + ".test" }, "address"},
		{"loopback address", func(in *monitoring.Input) { in.Address = "https://127.0.0.1" }, "address"},
		{"private address", func(in *monitoring.Input) { in.Address = "https://10.1.2.3" }, "address"},
		{"metadata address", func(in *monitoring.Input) { in.Address = "https://169.254.169.254" }, "address"},
		{"localhost name", func(in *monitoring.Input) { in.Address = "https://localhost" }, "address"},
		{"numeric loopback name", func(in *monitoring.Input) { in.Address = "https://2130706433" }, "address"},
		{"empty header", func(in *monitoring.Input) { in.HeaderName = "" }, "header_name"},
		{"space in header", func(in *monitoring.Input) { in.HeaderName = "x api key" }, "header_name"},
		{"host header", func(in *monitoring.Input) { in.HeaderName = "Host" }, "header_name"},
		{"content type header", func(in *monitoring.Input) { in.HeaderName = "content-type" }, "header_name"},
		{"user agent header", func(in *monitoring.Input) { in.HeaderName = "USER-AGENT" }, "header_name"},
		{"long header", func(in *monitoring.Input) { in.HeaderName = strings.Repeat("h", 121) }, "header_name"},
		{"empty key", func(in *monitoring.Input) { in.Key = "" }, "key"},
		{"long key", func(in *monitoring.Input) { in.Key = logging.Secret(strings.Repeat("k", 4097)) }, "key"},
		{"control in key", func(in *monitoring.Input) { in.Key = logging.Secret("one\ntwo") }, "key"},
		{"no signal", func(in *monitoring.Input) { in.Logs, in.Metrics = false, false }, "logs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := valid
			test.change(&in)
			_, err := store.Connect(t.Context(), in, testdb.User(t, pool, "administrator"))
			validation, ok := errors.AsType[monitoring.ValidationError](err)
			if !ok || validation.Field != test.field {
				t.Fatalf("connect error = %v, want a %s validation error", err, test.field)
			}
		})
	}
}

func TestAddressLengthCountsCharacters(t *testing.T) {
	address := "https://" + strings.Repeat("é", 245) + ".test"
	if len(address) <= 500 {
		t.Fatalf("test address is %d bytes, want over 500", len(address))
	}
	if got, err := monitoring.NormalizeAddress(address, false); err != nil || got != address {
		t.Fatalf("NormalizeAddress = %q, %v, want the 258-character address accepted", got, err)
	}
}

func TestPrivateAndPlainHTTPAddressesNeedTheSetting(t *testing.T) {
	pool := testdb.Open(t)
	private, err := monitoring.NewStore(pool, "test session encryption key", true)
	if err != nil {
		t.Fatal(err)
	}
	in := monitoring.Input{
		Label: "Operations", Address: "http://127.0.0.1:4318/", HeaderName: "x-api-key",
		Key: logging.Secret("key"), Logs: true, Metrics: false,
	}
	connection, err := private.Connect(t.Context(), in, testdb.User(t, pool, "administrator"))
	if err != nil {
		t.Fatalf("private connect: %v", err)
	}
	if connection.Address != "http://127.0.0.1:4318" {
		t.Fatalf("address = %q, want the trailing slash removed", connection.Address)
	}
	if _, err := private.Delete(t.Context(), connection.ID, connection.Version); err != nil {
		t.Fatal(err)
	}

	for _, address := range []string{"http://169.254.169.254", "http://[fd00:ec2::254]", "http://[::ffff:169.254.169.254]",
		"http://169.254.170.2", "http://169.254.170.23", "http://[fd00:ec2::23]", "http://[fd20:ce::254]", "http://[fe80::a9fe:a9fe]", "http://100.100.100.200",
		"http://168.63.129.16", "http://[64:ff9b::a9fe:a9fe]", "http://[2002:a9fe:a9fe::1]",
		"http://[64:ff9b:1::a9fe:a9fe]", "http://[64:ff9b:1:a9fe:a9:fe00::]", "http://[::a9fe:a9fe]",
		"http://[64:ff9b:1:a9:fe:a9fe::]", "http://[64:ff9b:1:0:a9:fea9:fe00:0]", "http://[::ffff:0:a9fe:a9fe]"} {
		in.Address = address
		_, err := private.Connect(t.Context(), in, testdb.User(t, pool, "administrator"))
		validation, ok := errors.AsType[monitoring.ValidationError](err)
		if !ok || validation.Field != "address" {
			t.Fatalf("private connect with metadata address %s = %v, want an address validation error", address, err)
		}
	}
}
