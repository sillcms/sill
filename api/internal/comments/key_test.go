package comments_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/comments"
	"gocms/api/internal/testdb"
)

func TestFormKeyServersStartingTogetherAgree(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `DELETE FROM comment_form_key`); err != nil {
		t.Fatal(err)
	}
	signers := make([]*comments.TokenSigner, 8)
	var wg sync.WaitGroup
	for i := range signers {
		other := testdb.OpenWithParam(t, pool, "application_name", "form-key-test")
		wg.Go(func() {
			signer, err := comments.LoadTokenSigner(t.Context(), other, "one session key")
			if err != nil {
				t.Error(err)
				return
			}
			signers[i] = signer
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	token := signers[0].Sign(uuid.New(), nil)
	for i, signer := range signers {
		if _, err := signer.Parse(token); err != nil {
			t.Fatalf("server %d refused the token of server 0: %v", i, err)
		}
	}
}

func TestFormKeyTokenSurvivesARestart(t *testing.T) {
	pool := testdb.Open(t)
	before, err := comments.LoadTokenSigner(t.Context(), pool, "one session key")
	if err != nil {
		t.Fatal(err)
	}
	entry := uuid.New()
	token := before.Sign(entry, nil)
	after, err := comments.LoadTokenSigner(t.Context(), pool, "one session key")
	if err != nil {
		t.Fatal(err)
	}
	got, err := after.Parse(token)
	if err != nil || got.EntryID != entry {
		t.Fatalf("Parse after restart = %v, %v; want entry %s", got.EntryID, err, entry)
	}
}

func TestFormKeyIsReplacedAfterTheSessionKeyChanges(t *testing.T) {
	pool := testdb.Open(t)
	before, err := comments.LoadTokenSigner(t.Context(), pool, "old session key")
	if err != nil {
		t.Fatal(err)
	}
	token := before.Sign(uuid.New(), nil)
	after, err := comments.LoadTokenSigner(t.Context(), pool, "new session key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := after.Parse(token); !errors.Is(err, comments.ErrBadToken) {
		t.Fatalf("Parse of a token from the old key = %v, want ErrBadToken", err)
	}
	again, err := comments.LoadTokenSigner(t.Context(), pool, "new session key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Parse(after.Sign(uuid.New(), nil)); err != nil {
		t.Fatalf("the new key was not kept: %v", err)
	}
}
