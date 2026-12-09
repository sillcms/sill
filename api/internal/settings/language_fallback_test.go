package settings

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

func TestLanguageFallbackSetting(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	ctx := t.Context()
	hidden := LanguageFallback{Post: FallbackHide, Page: FallbackHide}

	if got, err := store.Get(ctx); err != nil || got.LanguageFallback != hidden {
		t.Fatalf("default fallback with no settings row = %+v, %v; want hide for both", got.LanguageFallback, err)
	}
	if pub, err := store.Public(ctx); err != nil || pub.LanguageFallback != hidden {
		t.Fatalf("public fallback with no settings row = %+v, %v; want hide for both", pub.LanguageFallback, err)
	}

	in, err := DecodeInput(strings.NewReader(`{"language_fallback": {"page": "default"}}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	got, err := store.Put(ctx, uuid.Nil, in)
	want := LanguageFallback{Post: FallbackHide, Page: FallbackDefault}
	if err != nil || got.LanguageFallback != want {
		t.Fatalf("put page default = %+v, %v; want %+v", got.LanguageFallback, err, want)
	}
	if calls := notify.Calls(); len(calls) != 1 || calls[0][0] != "site" {
		t.Fatalf("notified tags = %v, want a site purge", calls)
	}
	pub, err := store.Public(ctx)
	if err != nil || pub.LanguageFallback != want {
		t.Fatalf("public fallback = %+v, %v; want %+v", pub.LanguageFallback, err, want)
	}
	if types := pub.LanguageFallback.DefaultTypes(); !slices.Equal(types, []string{"page"}) {
		t.Fatalf("DefaultTypes = %v, want [page]", types)
	}

	var v ValidationError
	if _, err := store.Put(ctx, uuid.Nil, Input{LanguageFallback: LanguageFallback{Post: "english"}}); !errors.As(err, &v) || v.Field != "language_fallback.post" {
		t.Fatalf("put unknown rule = %v, want a language_fallback.post ValidationError", err)
	}
	if got, err := store.Put(ctx, uuid.Nil, Input{}); err != nil || got.LanguageFallback != hidden {
		t.Fatalf("put without the rules = %+v, %v; want hide for both", got.LanguageFallback, err)
	}
}
