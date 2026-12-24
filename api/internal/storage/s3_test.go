package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
)

func testS3Config() S3Config {
	return S3Config{
		Endpoint: "localhost:9490", Region: "us-east-1", Bucket: "media", Prefix: "site/media",
		AccessKeyID: "key", SecretAccessKey: "secret", PathStyle: true,
		PublicURL: "https://media.example.com/base",
	}
}

func TestS3ObjectKeysAndPublicURLs(t *testing.T) {
	d, err := NewS3(testS3Config())
	if err != nil {
		t.Fatal(err)
	}
	key, err := d.ObjectKey("2026/12/a.png")
	if err != nil {
		t.Fatal(err)
	}
	if key != "site/media/2026/12/a.png" {
		t.Fatalf("object key = %q", key)
	}
	if got := d.PublicURL("2026/12/a.png"); got != "https://media.example.com/base/site/media/2026/12/a.png" {
		t.Fatalf("public URL = %q", got)
	}
	for _, bad := range []string{"../a.png", "a/../b.png", "/a.png", "a//b.png", ""} {
		if _, err := d.ObjectKey(bad); err == nil {
			t.Fatalf("ObjectKey(%q) succeeded", bad)
		}
		if got := d.PublicURL(bad); got != "" {
			t.Fatalf("PublicURL(%q) = %q", bad, got)
		}
	}
}

func TestS3RejectsInvalidConfiguration(t *testing.T) {
	valid := testS3Config()
	for name, change := range map[string]func(*S3Config){
		"missing bucket":       func(c *S3Config) { c.Bucket = "" },
		"missing access key":   func(c *S3Config) { c.AccessKeyID = "" },
		"missing secret":       func(c *S3Config) { c.SecretAccessKey = "" },
		"prefix leading slash": func(c *S3Config) { c.Prefix = "/media" },
		"prefix dot segment":   func(c *S3Config) { c.Prefix = "media/../x" },
		"public URL query":     func(c *S3Config) { c.PublicURL = "https://media.example.com?x=1" },
	} {
		cfg := valid
		change(&cfg)
		if _, err := NewS3(cfg); err == nil {
			t.Fatalf("NewS3 succeeded with %s", name)
		}
	}
}

func TestS3PresignsContentTypeAndLength(t *testing.T) {
	d, err := NewS3(testS3Config())
	if err != nil {
		t.Fatal(err)
	}
	grant, err := d.PresignPut(context.Background(), "2026/12/a.png", "image/png", 1234, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if grant.Method != "PUT" || grant.Headers["Content-Type"] != "image/png" {
		t.Fatalf("grant method/headers = %q %#v", grant.Method, grant.Headers)
	}
	u, err := url.Parse(grant.URL)
	if err != nil {
		t.Fatal(err)
	}
	if signed := u.Query().Get("X-Amz-SignedHeaders"); signed != "content-length;content-type;host" {
		t.Fatalf("signed headers = %q", signed)
	}
	if time.Until(grant.ExpiresAt) <= 14*time.Minute || time.Until(grant.ExpiresAt) > 15*time.Minute {
		t.Fatalf("expires at = %s", grant.ExpiresAt)
	}
}

func testS3IntegrationDriver(t *testing.T) *S3 {
	t.Helper()
	endpoint := os.Getenv("TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("TEST_S3_ENDPOINT is not set")
	}
	cfg := testS3Config()
	cfg.Endpoint = endpoint
	cfg.Bucket = "media-test-" + strings.ToLower(uuid.NewString()[:8])
	cfg.AccessKeyID, cfg.SecretAccessKey = "minioadmin", "minioadmin"
	d, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.client.MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatalf("MakeBucket: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for object := range d.client.ListObjects(ctx, cfg.Bucket, minio.ListObjectsOptions{Recursive: true}) {
			_ = d.client.RemoveObject(ctx, cfg.Bucket, object.Key, minio.RemoveObjectOptions{})
		}
		_ = d.client.RemoveBucket(ctx, cfg.Bucket)
	})
	return d
}

func TestS3RoundTripPrefixAndMetadata(t *testing.T) {
	d := testS3IntegrationDriver(t)
	ctx := context.Background()
	body := []byte("media round trip")
	if err := d.Put(ctx, "2026/12/file.txt", bytes.NewReader(body), int64(len(body)), "text/plain"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	object, err := d.client.StatObject(ctx, d.bucket, "site/media/2026/12/file.txt", minio.StatObjectOptions{})
	if err != nil {
		t.Fatalf("prefixed StatObject: %v", err)
	}
	if got := object.Metadata.Get("Cache-Control"); got != "public, max-age=0, must-revalidate" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if object.ContentType != "text/plain" {
		t.Fatalf("Content-Type = %q", object.ContentType)
	}
	r, err := d.Open(ctx, "2026/12/file.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body = %q", got)
	}
	meta, ok := r.(ObjectReader)
	if !ok || meta.Size() != int64(len(body)) || meta.ETag() == "" {
		t.Fatalf("object metadata = %#v size implementation %v", meta, ok)
	}
	stat, err := d.Stat(ctx, "2026/12/file.txt")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if stat.Size != int64(len(body)) || stat.CacheControl != "public, max-age=0, must-revalidate" {
		t.Fatalf("Stat = %+v", stat)
	}
	if err := d.Delete(ctx, "2026/12/file.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := d.Open(ctx, "2026/12/file.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open after Delete error = %v", err)
	}
}

func TestS3MissingObjectIsErrNotFound(t *testing.T) {
	d := testS3IntegrationDriver(t)
	if _, err := d.Open(context.Background(), "missing.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open error = %v", err)
	}
	if _, err := d.Stat(context.Background(), "missing.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat error = %v", err)
	}
}

func TestS3PresignedPutUploadsWithItsContentTypeOnly(t *testing.T) {
	d := testS3IntegrationDriver(t)
	ctx := context.Background()
	grant, err := d.PresignPut(ctx, "2026/12/upload.png", "image/png", int64(len("png-bytes")), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	put := func(contentType string) int {
		req, err := http.NewRequestWithContext(ctx, grant.Method, grant.URL, strings.NewReader("png-bytes"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if status := put("text/html"); status < 400 {
		t.Fatalf("upload with a different Content-Type = %d, want it refused", status)
	}
	if status := put("image/png"); status != http.StatusOK {
		t.Fatalf("upload with the signed Content-Type = %d, want 200", status)
	}
	info, err := d.Stat(ctx, "2026/12/upload.png")
	if err != nil || info.Size != int64(len("png-bytes")) {
		t.Fatalf("Stat after upload = %+v, %v", info, err)
	}
}

func TestS3PresignedPutRefusesOtherSizes(t *testing.T) {
	d := testS3IntegrationDriver(t)
	ctx := context.Background()
	grant, err := d.PresignPut(ctx, "pending/2026/12/upload.png", "image/png", 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	put := func(size int) int {
		req, err := http.NewRequestWithContext(ctx, grant.Method, grant.URL, bytes.NewReader(make([]byte, size)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "image/png")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if status := put(20 << 20); status < 400 {
		t.Fatalf("20 MiB upload to a 10-byte grant = %d, want it refused", status)
	}
	if _, err := d.Stat(ctx, "pending/2026/12/upload.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat after refused upload error = %v, want ErrNotFound", err)
	}
	if status := put(10); status != http.StatusOK {
		t.Fatalf("upload of the signed size = %d, want 200", status)
	}
}

func TestS3ListReturnsDriverKeysUnderPrefix(t *testing.T) {
	d := testS3IntegrationDriver(t)
	ctx := context.Background()
	for _, key := range []string{"pending/2026/12/a.png", "pending/2026/12/b.png", "2026/12/c.png"} {
		if err := d.Put(ctx, key, strings.NewReader("x"), 1, "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.List(ctx, "pending/", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Key != "pending/2026/12/a.png" || got[1].Key != "pending/2026/12/b.png" || got[0].LastModified.IsZero() {
		t.Fatalf("List = %+v", got)
	}
	if got, err := d.List(ctx, "pending/", "", 1); err != nil || len(got) != 1 {
		t.Fatalf("List with max 1 = %+v, %v", got, err)
	}
}

func TestS3PutStoresPDFAsAttachment(t *testing.T) {
	d := testS3IntegrationDriver(t)
	ctx := context.Background()
	for key, want := range map[string]string{"2026/12/file.pdf": "attachment", "2026/12/file.png": ""} {
		mime := "image/png"
		if strings.HasSuffix(key, ".pdf") {
			mime = "application/pdf"
		}
		if err := d.Put(ctx, key, strings.NewReader("x"), 1, mime); err != nil {
			t.Fatal(err)
		}
		object, err := d.client.StatObject(ctx, d.bucket, "site/media/"+key, minio.StatObjectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := object.Metadata.Get("Content-Disposition"); got != want {
			t.Fatalf("%s Content-Disposition = %q, want %q", key, got, want)
		}
	}
}

func TestS3PutNewAsksForNoExistingObject(t *testing.T) {
	var ifNoneMatch []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ifNoneMatch = append(ifNoneMatch, r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(http.StatusPreconditionFailed)
		}
	}))
	defer server.Close()
	cfg := testS3Config()
	cfg.Endpoint = server.URL
	d, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.PutNew(t.Context(), "file.txt", strings.NewReader("x"), 1, "text/plain"); !errors.Is(err, ErrExists) {
		t.Errorf("PutNew over an object = %v, want ErrExists", err)
	}
	if err := d.Put(t.Context(), "file.txt", strings.NewReader("x"), 1, "text/plain"); err != nil {
		t.Errorf("Put over an object = %v, want it replaced", err)
	}
	if len(ifNoneMatch) != 2 || ifNoneMatch[0] != "*" || ifNoneMatch[1] != "" {
		t.Errorf("If-None-Match headers = %q, want only PutNew to send *", ifNoneMatch)
	}
}

func TestS3CopyKeepsMetadata(t *testing.T) {
	d := testS3IntegrationDriver(t)
	ctx := t.Context()
	for key, body := range map[string]string{"pending/new.pdf": "new", "2026/12/file.pdf": "old"} {
		if err := d.Put(ctx, key, strings.NewReader(body), int64(len(body)), "application/pdf"); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Copy(ctx, "pending/new.pdf", "2026/12/file.pdf"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	r, err := d.Open(ctx, "2026/12/file.pdf")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if got, err := io.ReadAll(r); err != nil || string(got) != "new" {
		t.Errorf("copied object = %q, %v, want the source's bytes", got, err)
	}
	object, err := d.client.StatObject(ctx, d.bucket, "site/media/2026/12/file.pdf", minio.StatObjectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if object.ContentType != "application/pdf" || object.Metadata.Get("Cache-Control") != s3CacheControl || object.Metadata.Get("Content-Disposition") != "attachment" {
		t.Errorf("copied object is %q with %v, want the headers Put sets", object.ContentType, object.Metadata)
	}
	if err := d.Copy(ctx, "pending/missing.pdf", "2026/12/file.pdf"); !errors.Is(err, ErrNotFound) {
		t.Errorf("copy of a missing object = %v, want ErrNotFound", err)
	}
}

func TestS3CopyNeedsAConfirmation(t *testing.T) {
	var source, target string
	answer := `<CopyObjectResult><ETag>"new"</ETag></CopyObjectResult>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source, target = r.Header.Get("X-Amz-Copy-Source"), r.URL.Path
		_, _ = io.WriteString(w, answer)
	}))
	defer server.Close()
	cfg := testS3Config()
	cfg.Endpoint = server.URL
	d, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Copy(t.Context(), "pending/a.png", "2026/12/a.png"); err != nil {
		t.Errorf("Copy = %v", err)
	}
	if source != "media/site/media/pending/a.png" || target != "/media/site/media/2026/12/a.png" {
		t.Errorf("copied %q to %q, want both under the prefix", source, target)
	}
	answer = `<Error><Code>InternalError</Code><Message>try again</Message></Error>`
	if err := d.Copy(t.Context(), "pending/a.png", "2026/12/a.png"); err == nil {
		t.Error("a 200 answer that holds an error counted as a copy")
	}
}

func TestS3PutNewSendsALargeFileInOneConditionalRequest(t *testing.T) {
	const size = s3PartSize + 1
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Error(err)
		}
		requests = append(requests, fmt.Sprintf("%s %s If-None-Match=%s whole=%t", r.Method, r.URL.RawQuery, r.Header.Get("If-None-Match"), n >= size))
		w.WriteHeader(http.StatusPreconditionFailed)
	}))
	defer server.Close()
	cfg := testS3Config()
	cfg.Endpoint = server.URL
	d, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.PutNew(t.Context(), "file.bin", bytes.NewReader(make([]byte, size)), size, "application/octet-stream"); !errors.Is(err, ErrExists) {
		t.Errorf("PutNew over an object = %v, want ErrExists", err)
	}
	if want := []string{"PUT  If-None-Match=* whole=true"}; !slices.Equal(requests, want) {
		t.Errorf("requests = %q, want %q", requests, want)
	}
}
