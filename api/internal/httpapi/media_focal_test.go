package httpapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/media"
	"gocms/api/internal/testdb"
)

// uploadedItem takes an upload's status and body and returns the created item.
func uploadedItem(t *testing.T) func(int, []byte) media.Item {
	return func(code int, raw []byte) media.Item {
		t.Helper()
		if code != http.StatusCreated {
			t.Fatalf("upload = %d %s", code, raw)
		}
		var created struct {
			Data media.Item `json:"data"`
		}
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatal(err)
		}
		return created.Data
	}
}

func TestMediaFocalPoint(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	item := uploadedItem(t)(upload(t, app, author, "sea.png", opaquePNG(t)))
	path := "/api/v1/admin/media/" + item.ID.String()
	if item.FocalX != nil || item.FocalY != nil {
		t.Fatalf("new upload focal = %v %v, want unset", item.FocalX, item.FocalY)
	}

	code, raw := request(t, app, http.MethodPatch, path, author, `{"focal_point":{"x":0.3,"y":0.7}}`)
	if code != http.StatusOK {
		t.Fatalf("set focal = %d %s", code, raw)
	}
	code, raw = request(t, app, http.MethodGet, path, author, "")
	if code != http.StatusOK {
		t.Fatalf("get = %d %s", code, raw)
	}
	var got struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.FocalX == nil || *got.Data.FocalX != 0.3 || got.Data.FocalY == nil || *got.Data.FocalY != 0.7 {
		t.Fatalf("stored focal = %v %v, want 0.3 0.7 exactly", got.Data.FocalX, got.Data.FocalY)
	}
	if got.Data.Alt != "a picture" {
		t.Fatalf("alt = %q, a focal change must keep the alt text", got.Data.Alt)
	}

	for _, body := range []string{
		`{"focal_point":{"x":1.5,"y":0.5}}`,
		`{"focal_point":{"x":0.5,"y":-0.1}}`,
		`{"focal_point":{"x":0.5}}`,
		`{"focal_point":{"y":0.5}}`,
		`{"focal_point":{}}`,
	} {
		if code, raw := request(t, app, http.MethodPatch, path, author, body); code != http.StatusUnprocessableEntity {
			t.Fatalf("PATCH %s = %d %s, want 422", body, code, raw)
		}
	}

	if got := focalOf(t, pool, item.ID); got != [2]float64{0.3, 0.7} {
		t.Fatalf("focal after rejected patches = %v, want 0.3 0.7 unchanged", got)
	}

	// The check must reject a half-set pair, which a CHECK on NULL would pass.
	for _, set := range []string{"focal_x=NULL", "focal_y=NULL"} {
		if _, err := pool.Exec(t.Context(), `UPDATE media SET `+set+` WHERE id=$1`, item.ID); err == nil {
			t.Fatalf("UPDATE media SET %s succeeded, want a check violation", set)
		}
	}

	if code, raw := request(t, app, http.MethodPatch, path, author, `{"focal_point":null}`); code != http.StatusOK {
		t.Fatalf("reset focal = %d %s", code, raw)
	}
	var x, y *float64
	if err := pool.QueryRow(t.Context(), `SELECT focal_x,focal_y FROM media WHERE id=$1`, item.ID).Scan(&x, &y); err != nil {
		t.Fatal(err)
	}
	if x != nil || y != nil {
		t.Fatalf("focal after reset = %v %v, want NULL", x, y)
	}

	other := roleToken(t, pool, "author")
	if code, _ := request(t, app, http.MethodPatch, path, other, `{"focal_point":{"x":0.1,"y":0.1}}`); code != http.StatusForbidden {
		t.Fatalf("another author's focal change = %d, want 403", code)
	}
}

// focalOf reads a file's stored focal point; NULL reads as -1.
func focalOf(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) [2]float64 {
	t.Helper()
	var x, y *float64
	if err := pool.QueryRow(t.Context(), `SELECT focal_x,focal_y FROM media WHERE id=$1`, id).Scan(&x, &y); err != nil {
		t.Fatal(err)
	}
	out := [2]float64{-1, -1}
	if x != nil {
		out[0] = *x
	}
	if y != nil {
		out[1] = *y
	}
	return out
}

func TestMediaListTypeAndMissingAltFilters(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	withAlt := uploadedItem(t)(upload(t, app, author, "with-alt.png", opaquePNG(t)))
	noAlt := uploadedItem(t)(uploadWithText(t, app, author, "no-alt.png", opaquePNG(t), "", ""))

	list := func(query string) []uuid.UUID {
		t.Helper()
		code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media?"+query, author, "")
		if code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, code, raw)
		}
		var page struct {
			Data  []media.Item `json:"data"`
			Total int64        `json:"total"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		ids := []uuid.UUID{}
		for _, m := range page.Data {
			ids = append(ids, m.ID)
		}
		if int(page.Total) != len(ids) {
			t.Fatalf("list %s total = %d, rows %d", query, page.Total, len(ids))
		}
		return ids
	}
	if got := list("missing_alt=true"); len(got) != 1 || got[0] != noAlt.ID {
		t.Fatalf("missing_alt = %v, want only %s", got, noAlt.ID)
	}
	if got := list("type=image"); len(got) != 2 {
		t.Fatalf("type=image = %v, want both images (%s, %s)", got, withAlt.ID, noAlt.ID)
	}
	if got := list("type=document"); len(got) != 0 {
		t.Fatalf("type=document = %v, want none", got)
	}
	for _, query := range []string{"type=video", "missing_alt=maybe"} {
		if code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media?"+query, author, ""); code != http.StatusUnprocessableEntity {
			t.Fatalf("list %s = %d %s, want 422", query, code, raw)
		}
	}
}

func TestMediaUsage(t *testing.T) {
	app, pool, _ := mediaApp(t)
	authorID := testdb.User(t, pool, "author")
	author := ownerToken(t, pool, authorID)
	otherID := testdb.User(t, pool, "author")
	editor := roleToken(t, pool, "editor")
	item := uploadedItem(t)(upload(t, app, author, "soup.png", opaquePNG(t)))
	unused := uploadedItem(t)(upload(t, app, author, "unused.png", opaquePNG(t)))
	insert := func(slug, status, body, seo string, owner uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id,type,slug,lang,translation_group,status,title,body,seo,author_id)
			VALUES ($1,'post',$2,(SELECT code FROM languages WHERE is_default),$3,$4,$2,$5::jsonb,$6::jsonb,$7)`,
			id, slug, uuid.New(), status, body, seo, owner); err != nil {
			t.Fatalf("insert entry %s: %v", slug, err)
		}
		return id
	}
	imageBody := `[{"_type":"image","src":"` + item.URL + `","alt":""}]`
	bodyEntry := insert("uses-in-body", "published", imageBody, "{}", authorID)
	shareEntry := insert("uses-as-share", "draft", "[]", `{"og_image":"https://example.test`+item.URL+`"}`, authorID)
	coverEntry := insert("uses-as-cover", "draft", "[]", "{}", authorID)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET cover_media_id=$1 WHERE id=$2`, item.ID, coverEntry); err != nil {
		t.Fatal(err)
	}
	// A published entry whose saved, unpublished edit adds the image.
	draftEntry := insert("uses-in-draft", "published", "[]", "{}", authorID)
	if _, err := pool.Exec(t.Context(), `INSERT INTO entry_drafts (entry_id,type,slug,lang,title,body)
		SELECT id,type,slug,lang,'Draft title',$2::jsonb FROM entries WHERE id=$1`, draftEntry, imageBody); err != nil {
		t.Fatal(err)
	}
	othersEntry := insert("someone-elses", "draft", imageBody, "{}", otherID)

	usage := func(token string, id uuid.UUID) (map[uuid.UUID]media.Use, int) {
		t.Helper()
		code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media/"+id.String()+"/usage", token, "")
		if code != http.StatusOK {
			t.Fatalf("usage = %d %s", code, raw)
		}
		var out media.Usage
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		uses := map[uuid.UUID]media.Use{}
		for _, u := range out.Uses {
			uses[u.EntryID] = u
		}
		return uses, out.Hidden
	}
	uses, hidden := usage(author, item.ID)
	want := map[uuid.UUID]string{bodyEntry: "body", shareEntry: "share image", coverEntry: "cover", draftEntry: "body"}
	if len(uses) != len(want) {
		t.Fatalf("usage = %+v, want %d entries", uses, len(want))
	}
	for id, slot := range want {
		if uses[id].Slot != slot {
			t.Errorf("entry %s slot = %q, want %q", id, uses[id].Slot, slot)
		}
	}
	if uses[bodyEntry].Status != "published" {
		t.Errorf("body entry status = %q, want published", uses[bodyEntry].Status)
	}
	if uses[draftEntry].Title != "Draft title" {
		t.Errorf("draft entry title = %q, want the saved draft's title", uses[draftEntry].Title)
	}
	if _, ok := uses[othersEntry]; ok || hidden != 1 {
		t.Errorf("author sees another author's entry = %v, hidden = %d; want it hidden and counted once", ok, hidden)
	}

	uses, hidden = usage(editor, item.ID)
	if _, ok := uses[othersEntry]; !ok || hidden != 0 || len(uses) != len(want)+1 {
		t.Errorf("editor usage = %+v, hidden %d; want every entry and none hidden", uses, hidden)
	}

	// A token scoped to media only can't read entries, so it sees none, even
	// its own user's.
	mediaOnlyID := testdb.User(t, pool, "author")
	mediaOnly := scopedOAuthToken(t, pool, mediaOnlyID, auth.RoleAuthor, auth.CapMediaUpload)
	insert("media-only-own", "draft", imageBody, "{}", mediaOnlyID)
	if uses, hidden := usage(mediaOnly, item.ID); len(uses) != 0 || hidden != len(want)+2 {
		t.Errorf("media-only token usage = %+v, hidden %d; want none visible and %d hidden", uses, hidden, len(want)+2)
	}

	if got, hidden := usage(author, unused.ID); len(got) != 0 || hidden != 0 {
		t.Fatalf("unused file usage = %+v hidden %d, want none", got, hidden)
	}
	if code, _ := request(t, app, http.MethodGet, "/api/v1/admin/media/"+uuid.NewString()+"/usage", author, ""); code != http.StatusNotFound {
		t.Fatalf("usage of a missing file = %d, want 404", code)
	}
}

// ownerToken creates an API token for an existing user.
func ownerToken(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID) string {
	t.Helper()
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), userID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// scopedOAuthToken issues an OAuth access token for userID that carries only
// the given scope.
func scopedOAuthToken(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, role auth.Role, scope auth.Capability) string {
	t.Helper()
	clientID := "media-client-" + uuid.NewString()
	redirectURI := "https://agent.example/callback"
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, name, redirect_uris) VALUES ($1, 'Media', $2)`, clientID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	digest := sha256.Sum256([]byte(verifier))
	store := auth.NewStore(pool)
	code, err := store.CreateAuthorizationCode(t.Context(), &auth.User{ID: userID, Role: role}, uuid.Nil, clientID, redirectURI, []string{string(scope)}, base64.RawURLEncoding.EncodeToString(digest[:]))
	if err != nil {
		t.Fatal(err)
	}
	grant, err := store.ExchangeAuthorizationCode(t.Context(), code, clientID, redirectURI, verifier)
	if err != nil {
		t.Fatal(err)
	}
	return grant.AccessToken
}
