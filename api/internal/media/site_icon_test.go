package media

import (
	"bytes"
	"errors"
	"slices"
	"testing"
)

func TestSiteIconCountsAsAUse(t *testing.T) {
	f := newReplaceFixture(t, nil)
	icon := f.upload(t, "icon.png", pngOf(t, 40, 10, 10))
	other := f.upload(t, "other.png", pngOf(t, 40, 10, 20))
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_settings (id, site_icon_id) VALUES (true, $1)`, icon.ID); err != nil {
		t.Fatal(err)
	}

	list, err := f.store.ListPage(t.Context(), ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, item := range list.Items {
		counts[item.Filename] = item.UseCount
	}
	if counts["icon.png"] != 1 || counts["other.png"] != 0 {
		t.Errorf("use counts = %v, want 1 for icon.png and 0 for other.png", counts)
	}
	unused, err := f.store.ListPage(t.Context(), ListFilter{Limit: 10, Unused: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(unused.Items) != 1 || unused.Items[0].ID != other.ID {
		t.Errorf("unused files = %+v, want only %s", unused.Items, other.ID)
	}

	usage, err := f.store.Usage(t.Context(), icon.ID, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(usage.Settings, []string{"Site icon"}) {
		t.Errorf("settings uses = %v, want Site icon", usage.Settings)
	}

	if _, err := f.store.Delete(t.Context(), icon.ID, f.owner); err != nil {
		t.Fatalf("delete the icon: %v", err)
	}
	var left bool
	if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM site_settings WHERE site_icon_id=$1)`, icon.ID).Scan(&left); err != nil || left {
		t.Errorf("site icon after the delete = %v, %v; want the setting cleared", left, err)
	}
}

func TestSiteIconReplacementKeepsTheSizeRule(t *testing.T) {
	f := newReplaceFixture(t, nil)
	icon := f.upload(t, "icon.png", pngOf(t, 512, 512, 10))
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_settings (id, site_icon_id) VALUES (true, $1)`, icon.ID); err != nil {
		t.Fatal(err)
	}

	for name, replacement := range map[string][]byte{"small": pngOf(t, 511, 511, 20), "wide": pngOf(t, 512, 513, 30)} {
		_, err := f.store.replaceNow(t.Context(), icon.ID, bytes.NewReader(replacement), 10<<20, f.owner)
		var invalid ValidationError
		if !errors.As(err, &invalid) {
			t.Errorf("%s replacement error = %v, want a validation error", name, err)
		}
	}

	if _, err := f.store.replaceNow(t.Context(), icon.ID, bytes.NewReader(pngOf(t, 600, 600, 40)), 10<<20, f.owner); err != nil {
		t.Errorf("square 600 replacement: %v", err)
	}
}

func TestDefaultShareImageCountsAsAUse(t *testing.T) {
	f := newReplaceFixture(t, nil)
	share := f.upload(t, "share.png", pngOf(t, 40, 10, 10))
	other := f.upload(t, "other.png", pngOf(t, 40, 10, 20))
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_settings (id, seo_share_image_id) VALUES (true, $1)`, share.ID); err != nil {
		t.Fatal(err)
	}

	list, err := f.store.ListPage(t.Context(), ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, item := range list.Items {
		counts[item.Filename] = item.UseCount
	}
	if counts["share.png"] != 1 || counts["other.png"] != 0 {
		t.Errorf("use counts = %v, want 1 for share.png and 0 for other.png", counts)
	}
	unused, err := f.store.ListPage(t.Context(), ListFilter{Limit: 10, Unused: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(unused.Items) != 1 || unused.Items[0].ID != other.ID {
		t.Errorf("unused files = %+v, want only %s", unused.Items, other.ID)
	}

	usage, err := f.store.Usage(t.Context(), share.ID, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(usage.Settings, []string{"Default share image"}) {
		t.Errorf("settings uses = %v, want Default share image", usage.Settings)
	}
}
