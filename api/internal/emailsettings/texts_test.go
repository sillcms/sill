package emailsettings

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/email"
	"gocms/api/internal/mailtexts"
	"gocms/api/internal/notifications"
	"gocms/api/internal/testdb"
)

// A version that drops or adds a placeholder finds texts from before it.
func TestAnEditedTextThatNoLongerFitsNeverStopsTheMail(t *testing.T) {
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	mailer := &recordingMailer{}
	s := NewStore(testdb.Open(t), testConfig, mailer)
	save := func(subject, text string) {
		t.Helper()
		if _, err := s.pool.Exec(t.Context(), `INSERT INTO email_texts (key, subject, text) VALUES ('invite', $1, $2)
			ON CONFLICT (key) DO UPDATE SET subject = $1, text = $2, updated_at = now()`, subject, text); err != nil {
			t.Fatal(err)
		}
	}
	m := email.Message{To: "ana@example.com", Subject: "Built in", Text: "Built in", Key: mailtexts.Invite.Key, Values: mailtexts.Values{"link": "https://admin.example.test/x"}}
	send := func(want string) {
		t.Helper()
		if err := s.Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if got := mailer.sent[len(mailer.sent)-1]; got.To != m.To || got.Subject != want || !strings.HasPrefix(got.Text, want) {
			t.Errorf("sent %+v, want the text %q", got, want)
		}
	}
	for i, text := range []string{"Welcome to {site_name}: {link}", "Welcome, without the link"} {
		save("Ours", text)
		for range 3 {
			send("Built in")
		}
		if n := strings.Count(logged.String(), "email.text_not_usable"); n != i+1 {
			t.Errorf("%q: logged %d times, want once for each saved text:\n%s", text, n, logged.String())
		}
		texts, err := s.Texts(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		shown := texts[slices.IndexFunc(texts, func(t Text) bool { return t.Key == m.Key })]
		if !shown.Edited || shown.Text != text || shown.Problem == nil {
			t.Errorf("the settings show %+v, want the text with its problem", shown)
		}
		previews, err := s.Previews(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(previews, func(p Preview) bool { return p.Key == m.Key }); previews[i].Subject != mailtexts.Invite.Subject {
			t.Errorf("the preview has the subject %q, which no mail goes out with", previews[i].Subject)
		}
	}
	save("Ours", "Ours {link}")
	send("Ours")
}

// Reads the source, so that a mail added later fails here until it has an entry in
// mailtexts, and so an edited text, a preview and a place in the failures.
func TestEveryMailTheServerSendsHasAnEntry(t *testing.T) {
	jobs, events, written := []string{}, []string{}, 0
	entry := func(at token.Position, expr ast.Expr) {
		if lit, ok := expr.(*ast.BasicLit); ok {
			if key, _ := strconv.Unquote(lit.Value); mailtexts.Find(key) == nil {
				t.Errorf("%s: %s has no entry in mailtexts", at, lit.Value)
			}
		}
	}
	files := token.NewFileSet()
	for _, root := range []string{"..", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					// A literal of one of these types that has a subject or title is a mail.
					var name string
					switch typ := n.Type.(type) {
					case *ast.Ident:
						name = file.Name.Name + "." + typ.Name
					case *ast.SelectorExpr:
						if pkg, ok := typ.X.(*ast.Ident); ok {
							name = pkg.Name + "." + typ.Sel.Name
						}
					}
					words := map[string][2]string{"auth.Mail": {"Subject", "Key"}, "email.Message": {"Subject", "Key"}, "notifications.New": {"Title", "mailKey"}}[name]
					fields := map[string]ast.Expr{}
					for _, e := range n.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok {
							if key, ok := kv.Key.(*ast.Ident); ok {
								fields[key.Name] = kv.Value
							}
						}
					}
					if fields[words[0]] == nil {
						return true
					}
					written++
					if fields[words[1]] == nil {
						t.Errorf("%s: this %s names no entry of mailtexts in %s", files.Position(n.Pos()), name, words[1])
						return true
					}
					entry(files.Position(n.Pos()), fields[words[1]])
				case *ast.FuncDecl:
					if n.Name.Name != "Kind" || n.Recv == nil || len(n.Body.List) != 1 {
						return true
					}
					if ret, ok := n.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
						if lit, ok := ret.Results[0].(*ast.BasicLit); ok && strings.HasSuffix(lit.Value, `_mail"`) {
							kind, _ := strconv.Unquote(lit.Value)
							jobs = append(jobs, kind)
						}
					}
				case *ast.ValueSpec:
					for i, name := range n.Names {
						if file.Name.Name == "notifications" && strings.HasPrefix(name.Name, "Event") && i < len(n.Values) {
							events = append(events, name.Name)
							entry(files.Position(n.Pos()), n.Values[i])
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range jobs {
		if mailJobs[kind] == "" {
			t.Errorf("the job %q sends mail and is not in mailJobs", kind)
		}
	}
	// The walk itself must find what is there today.
	if len(jobs) != len(mailJobs) || len(events) < 4 || written < 4 {
		t.Errorf("found %d mail jobs of %d, %d events and %d mails in the source", len(jobs), len(mailJobs), len(events), written)
	}
	for kind, key := range mailJobs {
		if mailtexts.Find(key) == nil && kind != (notifications.MailArgs{}).Kind() {
			t.Errorf("the job %q sends the mail %q, which has no entry in mailtexts", kind, key)
		}
	}
}

// Both start from the same read; the save commits while the restore waits for its
// row. The newer text stays in use, so the restore must not say it was removed.
func TestARestoreThatWaitedForASaveIsStale(t *testing.T) {
	s, _, pool := newRefusalTest(t)
	read, err := s.PutText(t.Context(), "invite", TextInput{Subject: "First", Text: "Join: {link}"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	save, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = save.Rollback(context.Background()) }()
	if _, err := save.Exec(t.Context(), `UPDATE email_texts SET subject = 'Newer', updated_at = updated_at + interval '1 second' WHERE key = 'invite'`); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := save.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	restored := make(chan error, 1)
	go func() {
		_, err := s.RestoreText(t.Context(), "invite", &read.UpdatedAt, nil)
		restored <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the restore never waited for the save")
		}
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND $1::int = ANY (pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := save.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-restored; !errors.Is(err, ErrStaleText) {
		t.Fatalf("restore after a newer save = %v, want ErrStaleText", err)
	}
	texts, err := savedTexts(t.Context(), pool, "invite")
	if err != nil || !texts["invite"].Edited || texts["invite"].Subject != "Newer" {
		t.Fatalf("text in use = %+v, %v; want the newer save", texts["invite"], err)
	}
}
