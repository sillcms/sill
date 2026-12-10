package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/media"
)

func uploadToFolder(t *testing.T, app *fiber.App, token, filename, folderID string, data []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	if folderID != "" {
		_ = w.WriteField("folder_id", folderID)
	}
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/media", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func decodeData[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var out struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out.Data
}

func TestMediaFoldersAPI(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	other := roleToken(t, pool, "author")
	editor := roleToken(t, pool, "editor")

	code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/folders", author, `{"name":" Posts "}`)
	if code != http.StatusCreated {
		t.Fatalf("create folder = %d %s", code, raw)
	}
	posts := decodeData[media.FolderDetail](t, raw)
	if posts.Name != "Posts" || posts.ParentID != nil {
		t.Fatalf("created folder = %+v", posts)
	}
	if code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/folders", author, `{"name":"posts"}`); code != http.StatusConflict {
		t.Fatalf("duplicate sibling name = %d %s, want 409", code, raw)
	}
	if code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/folders", author, `{"name":"  "}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("blank name = %d %s, want 422", code, raw)
	}
	code, raw = request(t, app, http.MethodPost, "/api/v1/admin/media/folders", author, `{"name":"winter-menu","parent_id":"`+posts.ID.String()+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("create subfolder = %d %s", code, raw)
	}
	winter := decodeData[media.FolderDetail](t, raw)

	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media/folders/"+winter.ID.String(), author, "")
	if code != http.StatusOK {
		t.Fatalf("get folder = %d %s", code, raw)
	}
	detail := decodeData[media.FolderDetail](t, raw)
	if len(detail.Breadcrumb) != 2 || detail.Breadcrumb[0].ID != posts.ID || detail.Breadcrumb[1].Name != "winter-menu" {
		t.Fatalf("breadcrumb = %+v, want Posts > winter-menu", detail.Breadcrumb)
	}
	if detail.FileCount != 0 || detail.FolderCount != 0 {
		t.Fatalf("new folder counts = %d files %d folders, want empty", detail.FileCount, detail.FolderCount)
	}

	code, raw = uploadToFolder(t, app, author, "Winter Soup (1).PNG", winter.ID.String(), pngBytes(t))
	if code != http.StatusCreated {
		t.Fatalf("upload into folder = %d %s", code, raw)
	}
	inFolder := decodeData[media.Item](t, raw)
	if inFolder.Filename != "winter-soup-1.png" || inFolder.FolderID == nil || *inFolder.FolderID != winter.ID {
		t.Fatalf("uploaded item = %+v, want clean name in winter-menu", inFolder)
	}
	code, raw = uploadToFolder(t, app, author, "root.png", "", pngBytes(t))
	if code != http.StatusCreated {
		t.Fatalf("upload at root = %d %s", code, raw)
	}
	atRoot := decodeData[media.Item](t, raw)
	if code, raw := uploadToFolder(t, app, author, "lost.png", uuid.NewString(), pngBytes(t)); code != http.StatusUnprocessableEntity {
		t.Fatalf("upload into unknown folder = %d %s, want 422", code, raw)
	}

	listPage := func(query string) media.Page {
		t.Helper()
		code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media"+query, author, "")
		if code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, code, raw)
		}
		var page media.Page
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	all := listPage("?limit=1")
	if all.Total != 2 || all.TotalBytes != inFolder.Size+atRoot.Size || len(all.Items) != 1 {
		t.Fatalf("library page = total %d bytes %d items %d, want 2 files, %d bytes, 1 item", all.Total, all.TotalBytes, len(all.Items), inFolder.Size+atRoot.Size)
	}
	if page := listPage("?folder_id=root"); page.Total != 1 || page.Items[0].ID != atRoot.ID {
		t.Fatalf("root page = %+v, want only the root file", page)
	}
	if page := listPage("?folder_id=" + winter.ID.String()); page.Total != 1 || page.Items[0].ID != inFolder.ID {
		t.Fatalf("folder page = %+v, want only the folder file", page)
	}
	if code, _ := request(t, app, http.MethodGet, "/api/v1/admin/media?folder_id=nope", author, ""); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad folder_id = %d, want 422", code)
	}

	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media/"+inFolder.ID.String(), author, "")
	if code != http.StatusOK {
		t.Fatalf("get media = %d %s", code, raw)
	}
	if got := decodeData[media.Detail](t, raw); got.UploadedByName == nil || *got.UploadedByName == "" || got.Filename != "winter-soup-1.png" {
		t.Fatalf("media detail = %+v, want uploader name", got)
	}

	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media/folders", author, "")
	var roots struct {
		Data  []media.Folder `json:"data"`
		Total int64          `json:"total"`
	}
	if err := json.Unmarshal(raw, &roots); code != http.StatusOK || err != nil {
		t.Fatalf("list folders = %d %s", code, raw)
	}
	if roots.Total != 1 || len(roots.Data) != 1 || roots.Data[0].ID != posts.ID || roots.Data[0].FolderCount != 1 {
		t.Fatalf("root folders = %+v", roots)
	}
	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media/folders?parent_id="+posts.ID.String(), author, "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"file_count":1`)) {
		t.Fatalf("subfolders = %d %s, want winter-menu with one file", code, raw)
	}

	winterPath := "/api/v1/admin/media/folders/" + winter.ID.String()
	if code, _ := request(t, app, http.MethodDelete, winterPath, author, ""); code != http.StatusForbidden {
		t.Fatalf("author folder delete = %d, want 403", code)
	}
	if code, raw := request(t, app, http.MethodDelete, winterPath, editor, ""); code != http.StatusConflict {
		t.Fatalf("delete non-empty folder = %d %s, want 409", code, raw)
	}
	if code, raw := request(t, app, http.MethodPatch, "/api/v1/admin/media/folders/"+posts.ID.String(), editor, `{"parent_id":"`+winter.ID.String()+`"}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("move folder into its child = %d %s, want 422", code, raw)
	}
	code, raw = request(t, app, http.MethodPatch, winterPath, editor, `{"name":"Winter","parent_id":null}`)
	if code != http.StatusOK {
		t.Fatalf("rename and move folder = %d %s", code, raw)
	}
	if moved := decodeData[media.FolderDetail](t, raw); moved.Name != "Winter" || moved.ParentID != nil || len(moved.Breadcrumb) != 1 {
		t.Fatalf("moved folder = %+v, want Winter at the root", moved)
	}

	rootPath := "/api/v1/admin/media/" + atRoot.ID.String()
	if code, raw := request(t, app, http.MethodPatch, rootPath, author, `{"alt":"changed by failed patch","folder_id":"`+uuid.NewString()+`"}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("patch with unknown folder = %d %s, want 422", code, raw)
	}
	var alt string
	if err := pool.QueryRow(t.Context(), `SELECT alt FROM media WHERE id=$1`, atRoot.ID).Scan(&alt); err != nil {
		t.Fatal(err)
	}
	if alt != atRoot.Alt {
		t.Fatalf("alt after failed patch = %q, want unchanged %q", alt, atRoot.Alt)
	}

	if code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/move", author, `{"ids":["`+inFolder.ID.String()+`"]}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("move without folder_id = %d %s, want 422", code, raw)
	}
	if page := listPage("?folder_id=" + winter.ID.String()); page.Total != 1 {
		t.Fatalf("winter-menu after rejected move holds %d files, want 1", page.Total)
	}

	move := `{"ids":["` + inFolder.ID.String() + `","` + atRoot.ID.String() + `"],"folder_id":"` + posts.ID.String() + `"}`
	if code, _ := request(t, app, http.MethodPost, "/api/v1/admin/media/move", other, move); code != http.StatusForbidden {
		t.Fatalf("other author bulk move = %d, want 403", code)
	}
	if code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/move", author, `{"ids":["`+uuid.NewString()+`"],"folder_id":null}`); code != http.StatusNotFound {
		t.Fatalf("move unknown file = %d %s, want 404", code, raw)
	}
	if code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/move", author, move); code != http.StatusNoContent {
		t.Fatalf("bulk move = %d %s, want 204", code, raw)
	}
	if page := listPage("?folder_id=" + posts.ID.String()); page.Total != 2 {
		t.Fatalf("Posts after bulk move holds %d files, want 2", page.Total)
	}

	code, raw = request(t, app, http.MethodPatch, "/api/v1/admin/media/"+atRoot.ID.String(), author, `{"folder_id":null}`)
	if code != http.StatusOK {
		t.Fatalf("patch folder_id = %d %s", code, raw)
	}
	if got := decodeData[media.Item](t, raw); got.FolderID != nil {
		t.Fatalf("patched item folder = %v, want root", got.FolderID)
	}
	if page := listPage("?folder_id=root"); page.Total != 1 || page.Items[0].ID != atRoot.ID {
		t.Fatalf("root after patch = %+v", page)
	}

	if code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/move", author, `{"ids":["`+inFolder.ID.String()+`"],"folder_id":null}`); code != http.StatusNoContent {
		t.Fatalf("move to root = %d %s, want 204", code, raw)
	}
	if page := listPage("?folder_id=root"); page.Total != 2 {
		t.Fatalf("root after move to root holds %d files, want 2", page.Total)
	}

	if code, raw := request(t, app, http.MethodDelete, winterPath, editor, ""); code != http.StatusNoContent {
		t.Fatalf("delete empty folder = %d %s, want 204", code, raw)
	}
	if code, _ := request(t, app, http.MethodGet, winterPath, author, ""); code != http.StatusNotFound {
		t.Fatalf("deleted folder = %d, want 404", code)
	}
}
