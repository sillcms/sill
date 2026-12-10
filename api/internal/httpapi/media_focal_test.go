package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/media"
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

	for _, body := range []string{`{"focal_point":{"x":1.5,"y":0.5}}`, `{"focal_point":{"x":0.5,"y":-0.1}}`} {
		if code, raw := request(t, app, http.MethodPatch, path, author, body); code != http.StatusUnprocessableEntity {
			t.Fatalf("PATCH %s = %d %s, want 422", body, code, raw)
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
	author := roleToken(t, pool, "author")
	item := uploadedItem(t)(upload(t, app, author, "soup.png", opaquePNG(t)))
	unused := uploadedItem(t)(upload(t, app, author, "unused.png", opaquePNG(t)))
	insert := func(slug, status, body, seo string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id,type,slug,lang,translation_group,status,title,body,seo)
			VALUES ($1,'post',$2,(SELECT code FROM languages WHERE is_default),$3,$4,$2,$5::jsonb,$6::jsonb)`,
			id, slug, uuid.New(), status, body, seo); err != nil {
			t.Fatalf("insert entry %s: %v", slug, err)
		}
		return id
	}
	bodyEntry := insert("uses-in-body", "published", `[{"_type":"image","src":"`+item.URL+`","alt":""}]`, "{}")
	shareEntry := insert("uses-as-share", "draft", "[]", `{"og_image":"https://example.test`+item.URL+`"}`)
	coverEntry := insert("uses-as-cover", "draft", "[]", "{}")
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET cover_media_id=$1 WHERE id=$2`, item.ID, coverEntry); err != nil {
		t.Fatal(err)
	}

	usage := func(id uuid.UUID) map[uuid.UUID]media.Use {
		t.Helper()
		code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media/"+id.String()+"/usage", author, "")
		if code != http.StatusOK {
			t.Fatalf("usage = %d %s", code, raw)
		}
		var out struct {
			Data []media.Use `json:"data"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		uses := map[uuid.UUID]media.Use{}
		for _, u := range out.Data {
			uses[u.EntryID] = u
		}
		return uses
	}
	uses := usage(item.ID)
	want := map[uuid.UUID]string{bodyEntry: "body", shareEntry: "share image", coverEntry: "cover"}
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
	if got := usage(unused.ID); len(got) != 0 {
		t.Fatalf("unused file usage = %+v, want none", got)
	}
	if code, _ := request(t, app, http.MethodGet, "/api/v1/admin/media/"+uuid.NewString()+"/usage", author, ""); code != http.StatusNotFound {
		t.Fatalf("usage of a missing file = %d, want 404", code)
	}
}
