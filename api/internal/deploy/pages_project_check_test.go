package deploy_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// uploadOnce connects stored-site, project id project-id, and publishes it by
// hand with a fake Wrangler that succeeds. Until Wrangler has run the host
// answers a project read with project-id; from then on with after.
func uploadOnce(t *testing.T, after http.HandlerFunc) (deploy.HostConnection, deploy.PagesState, error) {
	t.Helper()
	pool := testdb.Open(t)
	outputDir, logDir := t.TempDir(), t.TempDir()
	writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
	uploaded := filepath.Join(logDir, "uploaded")
	command := writeFakeWrangler(t, logDir, `touch `+staticShellQuote(uploaded)+`
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"stored-site","deployment_id":"d1","url":"https://d1.stored-site.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(uploaded); err == nil {
			after(w, r)
			return
		}
		answerProject(w, "project-id")
	}))
	t.Cleanup(server.Close)
	connections, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connections.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "stored-account", Project: "stored-site", ProjectID: "project-id", Address: "https://stored-site.pages.dev",
	}, "stored-token"); err != nil {
		t.Fatal(err)
	}
	publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
	publisher.AccountID, publisher.Token, publisher.Project = "", "", ""
	publisher.Connections = connections
	publisher.Host = deploy.NewCloudflareHost(cloudflareClient(server.URL))

	publishErr := publisher.Publish(t.Context(), manualPublish(t, connections))

	if _, err := os.Stat(uploaded); err != nil {
		t.Fatalf("wrangler did not run: %v; Publish: %v", err, publishErr)
	}
	connection, err := connections.Connection(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	state, err := deploy.ReadPagesState(outputDir, "stored-site")
	if err != nil {
		t.Fatal(err)
	}
	return connection, state, publishErr
}

func answerProject(w http.ResponseWriter, id string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":{"id":%q,"name":"stored-site","subdomain":"stored-site.pages.dev","domains":["stored-site.pages.dev"],"production_branch":"main"}}`, id)
}

func TestAProjectThatChangedDuringTheUploadIsAFailedPublish(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after http.HandlerFunc
		want  string
	}{
		{"replaced", func(w http.ResponseWriter, _ *http.Request) { answerProject(w, "replacement-project-id") },
			"The Cloudflare Pages project was replaced and has to be connected again."},
		{"deleted", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"success":false,"errors":[{"code":8000007,"message":"Project not found."}],"messages":[],"result":null}`)
		}, "The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection, state, err := uploadOnce(t, tc.after)

			if err == nil {
				t.Error("Publish = nil, want a failure")
			}
			if connection.LastPublishedAt != nil || connection.FirstPublishDone || connection.AutoPublish {
				t.Errorf("connection last_published_at=%v first_publish_done=%v auto_publish=%v, want no recorded success",
					connection.LastPublishedAt, connection.FirstPublishDone, connection.AutoPublish)
			}
			if connection.LastFailureReason != tc.want || state.Failure != tc.want {
				t.Errorf("recorded reason = %q on the connection, %q for the site; want %q", connection.LastFailureReason, state.Failure, tc.want)
			}
		})
	}
}

func TestAnUploadCountsWhenTheProjectCannotBeReadAgain(t *testing.T) {
	connection, state, err := uploadOnce(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	if err != nil {
		t.Fatalf("Publish = %v, want the finished upload to count", err)
	}
	if connection.LastPublishedAt == nil || state.Failure != "" || state.UploadedAt == nil {
		t.Fatalf("connection last_published_at = %v, site state = %+v, want a recorded success", connection.LastPublishedAt, state)
	}
}

func TestTheProjectIsReadAfterTheBuildScan(t *testing.T) {
	pool := testdb.Open(t)
	outputDir, logDir := t.TempDir(), t.TempDir()
	buildDir := writeCurrentBuild(t, outputDir, map[string]string{"big.bin": ""})
	if err := os.Truncate(filepath.Join(buildDir, "big.bin"), 25*1024*1024+1); err != nil {
		t.Fatal(err)
	}
	reads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads++
		answerProject(w, "project-id")
	}))
	t.Cleanup(server.Close)
	connections, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connections.Connect(t.Context(), deploy.HostConnectionInput{
		Kind: "cloudflare", AccountID: "stored-account", Project: "stored-site", ProjectID: "project-id", Address: "https://stored-site.pages.dev",
	}, "stored-token"); err != nil {
		t.Fatal(err)
	}
	publisher := pagesTestPublisher(outputDir, t.TempDir(), writeFakeWrangler(t, logDir, "exit 1\n"))
	publisher.AccountID, publisher.Token, publisher.Project = "", "", ""
	publisher.Connections = connections
	publisher.Host = deploy.NewCloudflareHost(cloudflareClient(server.URL))

	if err := publisher.Publish(t.Context(), manualPublish(t, connections)); err == nil {
		t.Fatal("Publish = nil, want the build refused for its size")
	}
	if reads != 0 {
		t.Fatalf("project reads before the build scan ended = %d, want none", reads)
	}
}
