package media

import "testing"

func TestCleanFilename(t *testing.T) {
	for _, tc := range []struct{ name, ext, want string }{
		{"Winter Soup (1).JPG", ".jpg", "winter-soup-1.jpg"},
		{"../../evil name.png", ".png", "evil-name.png"},
		{`C:\photos\Lake.PNG`, ".png", "lake.png"},
		{"photo.png", ".webp", "photo.webp"},
		{"  --Ünïcode__Café--.gif", ".gif", "ünïcode-café.gif"},
		{"(((.png", ".png", "file.png"},
		{"", ".pdf", "file.pdf"},
	} {
		if got := cleanFilename(tc.name, tc.ext); got != tc.want {
			t.Errorf("cleanFilename(%q, %q) = %q, want %q", tc.name, tc.ext, got, tc.want)
		}
	}
}
