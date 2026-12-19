package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"gocms/api/internal/botauth"
)

func TestSignedBotsListsRecordedBots(t *testing.T) {
	app, pool := newApp(t)
	store := botauth.NewSeenStore(pool)
	store.Record(botauth.Bot{KeyID: "kid-a", Agent: "agent.example"}, botauth.TreatmentRefused)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	status, raw := request(t, app, http.MethodGet, "/api/v1/admin/signed-bots", adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d %s", status, raw)
	}
	var body struct {
		Data []botauth.SeenBot `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 1 || body.Data[0].KeyID != "kid-a" || body.Data[0].Count != 1 || body.Data[0].LastTreatment != "refused" {
		t.Fatalf("data = %+v", body.Data)
	}
	if status, _ := request(t, app, http.MethodGet, "/api/v1/admin/signed-bots?limit=x", adminToken, ""); status != http.StatusBadRequest {
		t.Fatalf("bad limit status = %d", status)
	}
}

func TestSignedBotsNeedsSettingsCapability(t *testing.T) {
	app, pool := newApp(t)
	_, token := shellUser(t, pool, "editor")
	if status, raw := request(t, app, http.MethodGet, "/api/v1/admin/signed-bots", token, ""); status != http.StatusForbidden {
		t.Fatalf("editor status = %d %s, want 403", status, raw)
	}
}
