package deploy_test

import (
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/scheduler"
	"gocms/api/internal/settings"
	"gocms/api/internal/terms"
)

// TestStoresRejectANilNotifier covers every constructor that takes a
// PublicChangeNotifier: a store without one would change the public site and
// never republish it.
func TestStoresRejectANilNotifier(t *testing.T) {
	constructors := map[string]func(){
		"content":   func() { content.NewStore(nil, nil) },
		"terms":     func() { terms.NewStore(nil, nil) },
		"menus":     func() { menus.NewStore(nil, nil) },
		"redirects": func() { redirects.NewStore(nil, nil) },
		"settings":  func() { settings.NewStore(nil, nil) },
		"media":     func() { media.NewStore(nil, nil, nil, nil) },
		"scheduler": func() { scheduler.NewWorker(nil, nil) },
	}
	for name, construct := range constructors {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("%s accepted a nil notifier", name)
				}
			}()
			construct()
		})
	}
}

func TestRequireNotifierRejectsTypedNil(t *testing.T) {
	cases := map[string]deploy.PublicChangeNotifier{
		"nil pointer":  (*deploy.Notifier)(nil),
		"nil function": deploy.NotifierFunc(nil),
	}
	for name, n := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("RequireNotifier accepted a %s", name)
				}
			}()
			deploy.RequireNotifier(n)
		})
	}
}
