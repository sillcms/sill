package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

func readFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/representative.wxr")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestValidateWXRAcceptsRepresentative(t *testing.T) {
	info, err := ValidateWXR(bytes.NewReader(readFixture(t)), MaxWXRBytes)
	if err != nil {
		t.Fatalf("ValidateWXR: %v", err)
	}
	if info.SiteURL != "https://wp.example.com" {
		t.Fatalf("SiteURL = %q", info.SiteURL)
	}
	if info.WXRVersion != "1.2" {
		t.Fatalf("WXRVersion = %q", info.WXRVersion)
	}
}

func TestValidateWXRRejectsMalformed(t *testing.T) {
	cases := map[string]string{
		"not xml":        "this is not xml at all",
		"wrong root":     `<html><body></body></html>`,
		"no wxr version": `<?xml version="1.0"?><rss version="2.0"><channel><title>x</title></channel></rss>`,
		"truncated":      `<?xml version="1.0"?><rss version="2.0"><channel><wp:wxr_version>1.2</wp:wxr_version><item>`,
		"broken markup":  `<?xml version="1.0"?><rss version="2.0"><channel><wp:wxr_version>1.2</wp:wxr_version><item></rss>`,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ValidateWXR(strings.NewReader(input), MaxWXRBytes)
			var validation ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("err = %v, want a ValidationError", err)
			}
			if validation.Msg == "" || strings.Contains(validation.Msg, "XML syntax") {
				t.Fatalf("message %q must not expose parser internals", validation.Msg)
			}
		})
	}
}

func TestValidateWXRRejectsOversized(t *testing.T) {
	_, err := ValidateWXR(bytes.NewReader(readFixture(t)), 100)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func scanAll(t *testing.T, data []byte) (*scanState, []ObjectIdentity) {
	t.Helper()
	state := &scanState{}
	var objects []ObjectIdentity
	err := scanWXR(context.Background(), bytes.NewReader(data), 0, state,
		func(got []ObjectIdentity, _ int64) error {
			objects = append(objects, got...)
			return nil
		})
	if err != nil {
		t.Fatalf("scanWXR: %v", err)
	}
	return state, objects
}

func TestScanWXRReport(t *testing.T) {
	state, _ := scanAll(t, readFixture(t))
	report := state.report()
	if report.Posts != 4 {
		t.Fatalf("posts = %d, want 4", report.Posts)
	}
	if report.Pages != 3 {
		t.Fatalf("pages = %d, want 3", report.Pages)
	}
	if report.Categories != 2 {
		t.Fatalf("categories = %d, want 2", report.Categories)
	}
	if report.Tags != 2 {
		t.Fatalf("tags = %d, want 2", report.Tags)
	}
	if report.Authors != 2 {
		t.Fatalf("authors = %d, want 2", report.Authors)
	}
	if report.Media != 1 {
		t.Fatalf("media = %d, want 1", report.Media)
	}
	if report.Menus != 1 {
		t.Fatalf("menus = %d, want 1", report.Menus)
	}
	if report.Comments != 2 {
		t.Fatalf("comments = %d, want 2", report.Comments)
	}
	if !reflect.DeepEqual(report.UnsupportedPostTypes, map[string]int{"portfolio": 1}) {
		t.Fatalf("unsupported post types = %v", report.UnsupportedPostTypes)
	}
	if report.UnsupportedContent != 3 {
		t.Fatalf("unsupported content = %d, want 3", report.UnsupportedContent)
	}
	wantBuilders := []string{"Divi", "Elementor", "WPBakery"}
	if !reflect.DeepEqual(report.PageBuilders, wantBuilders) {
		t.Fatalf("page builders = %v, want %v", report.PageBuilders, wantBuilders)
	}
	mappings, err := scanPermalinkMappings(context.Background(), bytes.NewReader(readFixture(t)), "https://wp.example.com")
	if err != nil {
		t.Fatalf("scanPermalinkMappings: %v", err)
	}
	kept, needRedirect := permalinkEntryCounts(mappings)
	if kept != 3 || needRedirect != 2 {
		t.Fatalf("permalink counts = kept %d need redirect %d, want kept 3 redirect 2", kept, needRedirect)
	}
}

func TestScanWXRIdentifiesBuildersWithoutConversionClaim(t *testing.T) {
	state, _ := scanAll(t, readFixture(t))
	byPost := map[string]UnsupportedItem{}
	for _, u := range state.Unsupported {
		byPost[u.PostID] = u
	}
	if got := byPost["102"].Builders; !reflect.DeepEqual(got, []string{"Elementor"}) {
		t.Fatalf("post 102 builders = %v", got)
	}
	if got := byPost["203"].Builders; !reflect.DeepEqual(got, []string{"Divi"}) {
		t.Fatalf("page 203 builders = %v", got)
	}
	if got := byPost["501"].Builders; !reflect.DeepEqual(got, []string{"WPBakery"}) {
		t.Fatalf("portfolio 501 builders = %v", got)
	}
	for _, u := range state.Unsupported {
		if strings.Contains(strings.ToLower(u.Reason), "converted into") ||
			strings.Contains(strings.ToLower(u.Reason), "will be converted") {
			t.Fatalf("reason %q must not claim conversion", u.Reason)
		}
		if !strings.Contains(u.Reason, "unsupported") {
			t.Fatalf("reason %q must identify the markup as unsupported", u.Reason)
		}
	}
}

func TestScanWXRStableIdentities(t *testing.T) {
	data := readFixture(t)
	_, first := scanAll(t, data)
	_, second := scanAll(t, data)
	if len(first) == 0 {
		t.Fatal("scan emitted no object identities")
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("identities differ between scans:\n%v\n%v", first, second)
	}
	seen := map[[2]string]int{}
	for _, obj := range first {
		seen[[2]string{obj.Kind, obj.SourceID}]++
	}
	for key, n := range seen {
		if n != 1 {
			t.Fatalf("identity %v emitted %d times", key, n)
		}
	}
	for _, want := range [][2]string{
		{"post", "101"}, {"page", "201"}, {"media", "301"}, {"menu_item", "401"},
		{"custom_post", "501"}, {"comment", "1001"}, {"author", "1"},
		{"term", "category:11"}, {"term", "post_tag:21"}, {"menu", "31"},
	} {
		if seen[want] != 1 {
			t.Fatalf("identity %v missing from %v", want, seen)
		}
	}
}

// roundTrip mimics checkpoint persistence: the resumed scan must continue
// from the state exactly as it survives JSON marshalling.
func roundTrip(t *testing.T, state *scanState) *scanState {
	t.Helper()
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	out := &scanState{}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestScanWXRCheckpointResume(t *testing.T) {
	data := readFixture(t)
	wantState, wantObjects := scanAll(t, data)

	// First pass: stop after a few elements, capturing the checkpoint the way
	// the worker would have written it with that element's objects.
	const stopAfter = 18
	state := &scanState{}
	var firstObjects []ObjectIdentity
	var savedState *scanState
	var savedOffset int64
	calls := 0
	stop := errors.New("stop scan")
	err := scanWXR(context.Background(), bytes.NewReader(data), 0, state,
		func(objects []ObjectIdentity, offset int64) error {
			firstObjects = append(firstObjects, objects...)
			calls++
			if calls == stopAfter {
				savedState = roundTrip(t, state)
				savedOffset = offset
				return stop
			}
			return nil
		})
	if !errors.Is(err, stop) {
		t.Fatalf("first pass err = %v, want stop", err)
	}
	if savedOffset <= 0 {
		t.Fatalf("checkpoint offset = %d", savedOffset)
	}
	if len(firstObjects) == 0 {
		t.Fatal("first pass emitted no objects: the resume assertion would be vacuous")
	}

	// Second pass: resume from the persisted checkpoint on a fresh reader.
	var resumedObjects []ObjectIdentity
	err = scanWXR(context.Background(), bytes.NewReader(data), savedOffset, savedState,
		func(objects []ObjectIdentity, _ int64) error {
			resumedObjects = append(resumedObjects, objects...)
			return nil
		})
	if err != nil {
		t.Fatalf("resumed scan: %v", err)
	}

	gotReport := savedState.report()
	wantReport := wantState.report()
	if !reflect.DeepEqual(gotReport, wantReport) {
		gotJSON, _ := json.Marshal(gotReport)
		wantJSON, _ := json.Marshal(wantReport)
		t.Fatalf("resumed report = %s, want %s", gotJSON, wantJSON)
	}

	allObjects := append(append([]ObjectIdentity{}, firstObjects...), resumedObjects...)
	if !reflect.DeepEqual(allObjects, wantObjects) {
		t.Fatalf("resumed scan objects differ: got %d want %d\nfirst: %v\nresumed: %v\nuninterrupted: %v",
			len(allObjects), len(wantObjects), firstObjects, resumedObjects, wantObjects)
	}
}

func TestScanWXRRejectsNonSeekableResumeOffsetBeyondEOF(t *testing.T) {
	data := readFixture(t)
	state := &scanState{}
	err := scanWXR(context.Background(), bytes.NewReader(data), int64(len(data)+100), state, nil)
	if err == nil {
		t.Fatal("scanning past EOF must fail, not silently report an empty scan")
	}
}

func FuzzValidateWXR(f *testing.F) {
	seed, err := os.ReadFile("testdata/representative.wxr")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte("not xml"))
	f.Add([]byte(`<?xml version="1.0"?><rss version="2.0"><channel></channel></rss>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		fuzzCheckWXR(t, data, false)
		if len(data) > 64<<10 {
			return
		}
		generated := fuzzGeneratedWXR(data)
		if len(generated) <= 64<<10 {
			fuzzCheckWXR(t, generated, true)
		}
	})
}

func fuzzCheckWXR(t *testing.T, data []byte, mustValidate bool) {
	t.Helper()
	info, err := ValidateWXR(bytes.NewReader(data), MaxWXRBytes)
	if err != nil {
		if mustValidate {
			t.Fatalf("generated WXR does not validate: %v", err)
		}
		var validation ValidationError
		if !errors.As(err, &validation) && !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err %v is neither a safe validation error nor ErrTooLarge", err)
		}
		return
	}
	if info.WXRVersion == "" {
		t.Fatal("accepted WXR has no version")
	}
	doc, err := parseWXRImportDocument(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("validated WXR fails the import parse: %v", err)
	}
	again, againErr := parseWXRImportDocument(bytes.NewReader(data))
	if againErr != nil || !reflect.DeepEqual(doc, again) {
		t.Fatalf("validated WXR parse is not stable: first %+v, second %+v, second err %v", doc, again, againErr)
	}
}

// fuzzGeneratedWXR uses arbitrary bytes as field content inside fixed, well-
// formed XML. Byte-level mutation of a whole XML document almost always makes
// it invalid before the import parser is reached; this shape keeps fuzzing on
// the accepted path while the raw input above still covers malformed XML.
func fuzzGeneratedWXR(data []byte) []byte {
	parts := bytes.Split(data, []byte{0})
	part := func(i int, fallback string) string {
		if i < len(parts) && len(parts[i]) != 0 {
			return fuzzXMLText(parts[i])
		}
		return fallback
	}
	items := 1
	if len(data) != 0 {
		items += int(data[0] & 3)
	}
	var out strings.Builder
	out.WriteString(`<?xml version="1.0"?><rss version="2.0" xmlns:wp="http://wordpress.org/export/1.2/" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>`)
	fuzzWriteXMLElement(&out, "title", part(1, "Fuzz site"))
	fuzzWriteXMLElement(&out, "link", part(2, "https://wp.example.test"))
	fuzzWriteXMLElement(&out, "wp:base_site_url", part(3, "https://wp.example.test"))
	version := part(4, "1.2")
	if strings.TrimSpace(version) == "" {
		version = "1.2"
	}
	fuzzWriteXMLElement(&out, "wp:wxr_version", version)
	out.WriteString("<wp:author>")
	fuzzWriteXMLElement(&out, "wp:author_id", part(5, "7"))
	fuzzWriteXMLElement(&out, "wp:author_login", part(6, "author"))
	fuzzWriteXMLElement(&out, "wp:author_email", part(7, "author@example.test"))
	out.WriteString("</wp:author>")
	for i := 0; i < items; i++ {
		out.WriteString("<item>")
		fuzzWriteXMLElement(&out, "title", part(8+i, "Post"))
		fuzzWriteXMLElement(&out, "wp:post_id", part(12+i, "10"))
		fuzzWriteXMLElement(&out, "wp:post_type", part(16+i, "post"))
		fuzzWriteXMLElement(&out, "wp:status", part(20+i, "publish"))
		fuzzWriteXMLElement(&out, "content:encoded", part(24+i, "body"))
		out.WriteString("<wp:postmeta>")
		fuzzWriteXMLElement(&out, "wp:meta_key", part(28+i, "_menu_item_type"))
		fuzzWriteXMLElement(&out, "wp:meta_value", part(32+i, "custom"))
		out.WriteString("</wp:postmeta>")
		out.WriteString("</item>")
	}
	out.WriteString("</channel></rss>")
	return []byte(out.String())
}

func fuzzWriteXMLElement(out *strings.Builder, name, value string) {
	out.WriteString("<" + name + ">")
	_ = xml.EscapeText(out, []byte(value))
	out.WriteString("</" + name + ">")
}

func fuzzXMLText(data []byte) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r < 0xd800 || r > 0xdfff && r <= 0x10ffff {
			return r
		}
		return -1
	}, strings.ToValidUTF8(string(data), "\ufffd"))
}
