package deploy

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/storage"
)

type staticMediaScanDriver struct {
	keys []string
}

func (d *staticMediaScanDriver) Put(context.Context, string, io.Reader, int64, string) error {
	return nil
}

func (d *staticMediaScanDriver) Open(_ context.Context, key string) (io.ReadCloser, error) {
	d.keys = append(d.keys, key)
	return nil, storage.ErrNotFound
}

func (d *staticMediaScanDriver) Delete(context.Context, string) error { return nil }

func scanBuiltStaticMediaKeys(t *testing.T, name, body string, origins []string) []string {
	t.Helper()
	buildDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(buildDir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("write built file: %v", err)
	}
	driver := &staticMediaScanDriver{}
	if err := copyStaticBuildMedia(t.Context(), driver, buildDir, origins); err != nil {
		t.Fatalf("copy static build media: %v", err)
	}
	return driver.keys
}

func TestCopyStaticBuildMediaRejectsMediaInsideAnotherAddress(t *testing.T) {
	origins := []string{"https://site.example"}
	tests := []struct {
		name string
		body string
	}{
		{"external query", `<a href="https://external.example/download?file=/media/private.pdf">x</a>`},
		{"external comma", `<a href="https://external.example/a,/media/private.pdf">x</a>`},
		{"other comma text", `<p>junk,/media/private.pdf</p>`},
		{"zero density descriptor", `<p>0x,/media/private.pdf</p>`},
		{"zero width descriptor", `<p>0w,/media/private.pdf</p>`},
		{"relative query", `<a href="/download?file=/media/private.pdf">x</a>`},
		{"own origin query", `<a href="https://site.example/download?file=/media/private.pdf">x</a>`},
		{"quote entities in an external query", `<a href="https://external.example/download?file=&quot;/media/private.pdf&quot;">x</a>`},
		{"own origin fragment", `<a href="https://site.example/download#/media/private.pdf">x</a>`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if keys := scanBuiltStaticMediaKeys(t, "index.html", test.body, origins); len(keys) != 0 {
				t.Fatalf("storage keys = %#v, want none", keys)
			}
		})
	}
}

func TestCopyStaticBuildMediaNormalizesScannedAddressOrigins(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		body string
	}{
		{
			"https uppercase host and default port",
			[]string{"SITE_URL=https://site.example"},
			`<a href="https://SITE.example:443/media/photo.png">photo</a>`,
		},
		{
			"http uppercase host and default port",
			[]string{"SITE_URL=http://site.example"},
			`<a href="http://SITE.example:80/media/photo.png">photo</a>`,
		},
		{
			"international host in the setting",
			[]string{"SITE_URL=https://bücher.example"},
			`<meta property="og:image" content="https://xn--bcher-kva.example/media/photo.png">`,
		},
		{
			"international host in the page",
			[]string{"SITE_URL=https://xn--bcher-kva.example"},
			`<a href="https://BÜCHER.example/media/photo.png">photo</a>`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			origins := staticMediaOrigins(test.env, "", "")
			want := []string{"photo.png"}
			if keys := scanBuiltStaticMediaKeys(t, "index.html", test.body, origins); !slices.Equal(keys, want) {
				t.Fatalf("storage keys = %#v, want %#v", keys, want)
			}
		})
	}
}

func TestCopyStaticBuildMediaAcceptsAddressTokenFormats(t *testing.T) {
	origins := []string{"https://site.example"}
	tests := []struct {
		name     string
		fileName string
		body     string
		want     []string
	}{
		{
			"srcset candidates",
			"index.html",
			`<img srcset="/media/first.png 1x, /media/second.png 2x,/media/third.png 300w,/media/fourth.png 3x">`,
			[]string{"first.png", "fourth.png", "second.png", "third.png"},
		},
		{
			"srcset candidate without a descriptor",
			"index.html",
			`<img srcset="/media/first.png, /media/second.png 2x">`,
			[]string{"first.png", "second.png"},
		},
		{
			"json attribute with an external address before an image",
			"index.html",
			`<div data-json="{&quot;text&quot;:&quot;see https://external.example/a&quot;,&quot;src&quot;:&quot;/media/json.png&quot;}"></div>`,
			[]string{"json.png"},
		},
		{
			"comma-only srcset prefix",
			"index.html",
			`<img srcset="/media/first.png 1x ,/media/second.png 2x">`,
			[]string{"first.png", "second.png"},
		},
		{
			"unquoted src",
			"index.html",
			`<img src=/media/photo.png>`,
			[]string{"photo.png"},
		},
		{
			"media path with media query and fragment",
			"index.html",
			`<a href="https://site.example/media/photo.png?file=/media/private.pdf#next=/media/fragment.png">photo</a>`,
			[]string{"photo.png"},
		},
		{
			"css url",
			"style.css",
			`a{background:url(/media/css.png)}`,
			[]string{"css.png"},
		},
		{
			"markdown link",
			"index.md",
			`[file](/media/file.pdf)`,
			[]string{"file.pdf"},
		},
		{
			"json quote entity",
			"index.html",
			`<div data-json="{&quot;src&quot;:&quot;/media/json.png&quot;}"></div>`,
			[]string{"json.png"},
		},
		{
			"json numeric quote entity",
			"index.html",
			`<div data-json="{&#34;src&#34;:&#34;/media/json.png&#34;}"></div>`,
			[]string{"json.png"},
		},
		{
			"json numeric apostrophe entity",
			"index.html",
			`<div data-json="{&#39;src&#39;:&#39;/media/json.png&#39;}"></div>`,
			[]string{"json.png"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if keys := scanBuiltStaticMediaKeys(t, test.fileName, test.body, origins); !slices.Equal(keys, test.want) {
				t.Fatalf("storage keys = %#v, want %#v", keys, test.want)
			}
		})
	}
}

func TestCopyStaticBuildMediaIgnoresOverlongAddressToken(t *testing.T) {
	body := `<img src="/media/` + strings.Repeat("a", staticMediaAddressLimit) + `.png">`
	if keys := scanBuiltStaticMediaKeys(t, "index.html", body, []string{"https://site.example"}); len(keys) != 0 {
		t.Fatalf("storage keys = %#v, want none", keys)
	}
}
