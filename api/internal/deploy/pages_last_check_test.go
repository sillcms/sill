package deploy_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

// An administrator can change the connection while a publish scans the build and
// reads the project. The stand-in for the host makes that change while it
// answers the last project read before Wrangler.
func TestAConnectionChangedBeforeTheUploadStartsStopsIt(t *testing.T) {
	disconnect := func(t *testing.T, s *deploy.HostConnectionStore, c deploy.HostConnection) {
		if err := s.Disconnect(t.Context(), c.ID, c.Version, c.Restored); err != nil {
			t.Error(err)
		}
	}
	settings := func(auto, enabled bool) func(*testing.T, *deploy.HostConnectionStore, deploy.HostConnection) {
		return func(t *testing.T, s *deploy.HostConnectionStore, c deploy.HostConnection) {
			if _, err := s.UpdateSettings(t.Context(), c.ID, c.Version, c.Restored, auto, enabled); err != nil {
				t.Error(err)
			}
		}
	}
	for _, tc := range []struct {
		name      string
		automatic bool
		change    func(*testing.T, *deploy.HostConnectionStore, deploy.HostConnection)
		wantErr   string
		wantToken string
	}{
		{name: "by hand, disconnected", change: disconnect, wantErr: "connection"},
		{name: "by hand, publishing off", change: settings(false, false)},
		{name: "automatic, disconnected", automatic: true, change: disconnect},
		{name: "automatic, automatic publishing off", automatic: true, change: settings(false, true)},
		{name: "by hand, key replaced", change: func(t *testing.T, s *deploy.HostConnectionStore, c deploy.HostConnection) {
			if err := s.ReplaceToken(t.Context(), c.ID, c.Version, c.Restored, "second-token"); err != nil {
				t.Error(err)
			}
		}, wantToken: "second-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.Open(t)
			outputDir, logDir := t.TempDir(), t.TempDir()
			writeCurrentBuild(t, outputDir, map[string]string{"index.html": "<h1>ok</h1>"})
			tokenLog := filepath.Join(logDir, "token")
			command := writeFakeWrangler(t, logDir, `printf '%s' "$CLOUDFLARE_API_TOKEN" > `+staticShellQuote(tokenLog)+`
printf '%s\n' '{"type":"pages-deploy","version":1,"pages_project":"stored-site","deployment_id":"d1","url":"https://d1.stored-site.pages.dev"}' >> "$WRANGLER_OUTPUT_FILE_PATH"
`)
			connections, err := deploy.NewHostConnectionStore(pool, "test session encryption key")
			if err != nil {
				t.Fatal(err)
			}
			connection := connectStoredSite(t, connections)
			event := manualPublish(t, connections)
			if tc.automatic {
				if err := connections.RecordPublishSuccess(t.Context(), connection.ID, connection.Restored, true); err != nil {
					t.Fatal(err)
				}
				event.Reason, event.HostConnectionID = "content", nil
			}
			if connection, err = connections.Connection(t.Context()); err != nil {
				t.Fatal(err)
			}
			changed := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if !changed {
					changed = true
					tc.change(t, connections, connection)
				}
				answerProject(w, "project-id")
			}))
			t.Cleanup(server.Close)
			publisher := pagesTestPublisher(outputDir, t.TempDir(), command)
			publisher.AccountID, publisher.Token, publisher.Project = "", "", ""
			publisher.Connections = connections
			publisher.Host = deploy.NewCloudflareHost(cloudflareClient(server.URL))

			err = publisher.Publish(t.Context(), event)

			if !changed {
				t.Fatal("the project was not read, so the connection never changed")
			}
			if (err != nil) != (tc.wantErr != "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Publish = %v, want an error naming %q", err, tc.wantErr)
			}
			token, err := os.ReadFile(tokenLog)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if string(token) != tc.wantToken {
				t.Errorf("uploaded with key %q, want %q (empty: no upload)", token, tc.wantToken)
			}
		})
	}
}
