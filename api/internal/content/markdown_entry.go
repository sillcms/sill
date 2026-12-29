package content

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/slug"
)

const (
	// MaxMarkdownFile is the largest Markdown file ImportMarkdown is made for.
	MaxMarkdownFile = 1 << 20
	// MaxMarkdownZip bounds the entries of one export together, uncompressed:
	// the work grows with that size, however small the zip is.
	MaxMarkdownZip = 32 << 20
)

// frontMatter is the YAML at the top of an exported entry.
type frontMatter struct {
	Title          yamlText  `yaml:"title"`
	Slug           string    `yaml:"slug"`
	Lang           string    `yaml:"lang"`
	Type           string    `yaml:"type"`
	Excerpt        yamlText  `yaml:"excerpt,omitempty"`
	CommentsClosed bool      `yaml:"comments_closed,omitempty"`
	SEO            markedSEO `yaml:"seo,omitempty"`
	// Fields are the custom fields, and AdminOnlyFields the keys of those that
	// this site shows only in the admin, as in ExportedEntry.
	Fields          *yaml.Node `yaml:"fields,omitempty"`
	AdminOnlyFields []string   `yaml:"admin_only_fields,omitempty"`
}

type markedSEO struct {
	Title       yamlText `yaml:"title,omitempty" json:"title,omitempty"`
	Description yamlText `yaml:"description,omitempty" json:"description,omitempty"`
}

// yamlText is a text the YAML library can read back. It writes several lines
// as a block, which it can't read when a line starts with a tab.
type yamlText string

func (t yamlText) MarshalYAML() (any, error) {
	return t.node(), nil
}

func (t yamlText) node() *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: string(t)}
	if strings.Contains(n.Value, "\t") {
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

// ExportMarkdown writes the entry as the admin shows it, its working draft
// included, as a Markdown file with front matter. It returns ErrForbidden when
// u may not read the entry.
func (s *Store) ExportMarkdown(ctx context.Context, id uuid.UUID, u *auth.User) (Entry, []byte, error) {
	work := newMDWork(mdMaxWork)
	return s.exportMarkdown(ctx, id, u, math.MaxInt, &work)
}

// exportMarkdown is ExportMarkdown for a zip with room for limit bytes and with
// work left for writeMarkdown. It returns ErrMarkdownZipTooLarge without building
// more of the file than that.
func (s *Store) exportMarkdown(ctx context.Context, id uuid.UUID, u *auth.User, limit int, work *mdWork) (Entry, []byte, error) {
	e, err := s.GetForEdit(ctx, id)
	if err != nil {
		return Entry{}, nil, err
	}
	if !u.Has(auth.CapEntriesRead) || !auth.CanAccessEntry(u, e.AuthorID) {
		return Entry{}, nil, ErrForbidden
	}
	// A body in many short pieces is larger as stored than in its file.
	if len(e.Body) > limit {
		return Entry{}, nil, ErrMarkdownZipTooLarge
	}
	front := frontMatter{Title: yamlText(e.Title), Slug: e.Slug, Lang: e.Lang, Type: e.Type, Excerpt: yamlText(e.Excerpt), CommentsClosed: e.CommentsClosed, AdminOnlyFields: s.adminOnlyKeys(e)}
	if err := json.Unmarshal(CheckedSEO(e.SEO), &front.SEO); err != nil {
		return Entry{}, nil, fmt.Errorf("decode stored seo: %w", err)
	}
	if front.Fields, err = fieldsYAML(e.Fields); err != nil {
		return Entry{}, nil, err
	}
	var images []struct {
		Src any `json:"src"`
	}
	if err := json.Unmarshal(e.Body, &images); err != nil {
		return Entry{}, nil, fmt.Errorf("decode stored body: %w", err)
	}
	var srcs []string
	for _, image := range images {
		if src, ok := image.Src.(string); ok {
			srcs = append(srcs, src)
		}
	}
	sizes, err := s.imageSizes(ctx, srcs)
	if err != nil {
		return Entry{}, nil, err
	}
	body, err := writeMarkdown(e.Body, sizes, limit, work)
	if err != nil {
		return Entry{}, nil, err
	}
	file, err := markdownFile(front, body)
	if err == nil && len(file) > limit {
		err = ErrMarkdownZipTooLarge
	}
	return e, file, err
}

func markdownFile(front frontMatter, body string) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString("---\n")
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(front); err != nil {
		return nil, fmt.Errorf("write front matter: %w", err)
	}
	out.WriteString("---\n")
	if body != "" {
		out.WriteString("\n" + body)
	}
	return out.Bytes(), nil
}

// ErrMarkdownZipTooLarge refuses an export of more than MaxMarkdownZip.
var ErrMarkdownZipTooLarge = fmt.Errorf("the selected entries are larger than %d MB together: select fewer entries", MaxMarkdownZip>>20)

// ExportMarkdownZip writes one Markdown file for each of ids that u may read.
// skipped holds the others, unknown ids included, which skipped.txt in the zip
// lists too.
func (s *Store) ExportMarkdownZip(ctx context.Context, ids []uuid.UUID, u *auth.User) (file []byte, skipped []uuid.UUID, err error) {
	if len(ids) == 0 || len(ids) > MaxBulkIDs {
		return nil, nil, ValidationError{Msg: fmt.Sprintf("ids must name 1 to %d entries", MaxBulkIDs), Field: "ids"}
	}
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	now := time.Now()
	add := func(name string, content []byte) error {
		w, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		_, err = w.Write(content)
		return err
	}
	names, done, size, work := map[string]bool{}, map[uuid.UUID]bool{}, 0, newMDWork(mdMaxZipWork)
	for _, id := range ids {
		if done[id] {
			continue
		}
		done[id] = true
		e, content, err := s.exportMarkdown(ctx, id, u, MaxMarkdownZip-size, &work)
		if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
			skipped = append(skipped, id)
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("export entry %s: %w", id, err)
		}
		size += max(len(content), len(e.Body))
		// Entries of another type or language can have the same slug.
		base := strings.TrimSuffix(MarkdownFileName(e), ".md")
		name := base
		for n := 2; names[name]; n++ {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		names[name] = true
		if err := add(name+".md", content); err != nil {
			return nil, nil, err
		}
	}
	if len(skipped) > 0 {
		list := "These entries were not exported, because they do not exist or you may not read them:\n"
		for _, id := range skipped {
			list += id.String() + "\n"
		}
		if err := add("skipped.txt", []byte(list)); err != nil {
			return nil, nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, nil, err
	}
	return out.Bytes(), skipped, nil
}

// MarkdownFileName is the name of e's Markdown file, without a path.
func MarkdownFileName(e Entry) string {
	// Older rows can hold a slug that a save would refuse.
	if !slug.Valid(e.Slug) {
		return e.ID.String() + ".md"
	}
	return e.Slug + ".md"
}

// ImportMarkdown creates a draft owned by u from a Markdown file like the ones
// ExportMarkdown writes. Only a title is required: the type, language and slug
// default to post, the default language, and the title or name, the file's
// name. A taken slug gets the suffix Duplicate gives. The draft passes the
// checks of any new entry; notes says what the file held that it does not.
func (s *Store) ImportMarkdown(ctx context.Context, name string, file []byte, u *auth.User) (e Entry, notes []string, err error) {
	in, notes, err := s.readMarkdownFile(ctx, name, file)
	if err != nil {
		return Entry{}, nil, err
	}
	src := Entry{Type: in.Type, Lang: in.Lang, Slug: in.Slug}
	for conflicts := 0; ; {
		e, err := s.create(ctx, in, u, nil)
		if errors.Is(err, db.ErrConflict) && conflicts < 5 {
			conflicts++
			if in.Slug, err = s.copySlug(ctx, src); err != nil {
				return Entry{}, nil, err
			}
			continue
		}
		// A copy cannot have the unique values of the entry it comes from.
		if label, ok := s.dropUsedField(&in, err); ok {
			notes = append(notes, label+" was left out: another entry has the same value, and it must be unique.")
			continue
		}
		return e, notes, err
	}
}

// dropUsedField takes the field out of in that err says another entry has the
// value of. It leaves a required field, which the entry cannot be without.
func (s *Store) dropUsedField(in *Input, err error) (label string, ok bool) {
	problem, isProblem := errors.AsType[ValidationError](err)
	if !isProblem {
		return "", false
	}
	t, _ := s.model.Type(in.Type)
	for _, f := range t.Fields {
		if f.Required || problem.Field != "fields."+f.Key || problem.Msg != f.Label+" "+usedProblem {
			continue
		}
		values, err := model.ParseValues(in.Fields)
		if err != nil {
			return "", false
		}
		delete(values, f.Key)
		if in.Fields, err = values.JSON(); err != nil {
			return "", false
		}
		return f.Label, true
	}
	return "", false
}

// openMarkdownFile reads all of a file but its body, which it leaves as text.
func openMarkdownFile(file []byte) (markdownInput, []string, error) {
	if !utf8.Valid(file) || bytes.IndexByte(file, 0) >= 0 {
		return markdownInput{}, nil, ValidationError{Msg: "the file must be UTF-8 text", Field: "file"}
	}
	front, text, textLine, err := cutFrontMatter(mdLineEnds.Replace(strings.TrimPrefix(string(file), "\ufeff")))
	if err != nil {
		return markdownInput{}, nil, err
	}
	in, notes, err := readFrontMatter(front)
	in.text, in.textLine = text, textLine
	return in, notes, err
}

func (s *Store) readMarkdownFile(ctx context.Context, name string, file []byte) (Input, []string, error) {
	in, notes, err := openMarkdownFile(file)
	if err != nil {
		return Input{}, nil, err
	}
	if in.Title == "" {
		return Input{}, nil, ValidationError{Msg: "the file needs a title in its front matter", Field: "title"}
	}
	if in.Type == "" {
		in.Type = "post"
	}
	if in.Lang == "" {
		langs, err := s.Languages(ctx)
		if err != nil {
			return Input{}, nil, err
		}
		if len(langs) > 0 {
			in.Lang = langs[0].Code // the default language comes first
		}
	}
	for _, source := range []string{in.Title, strings.TrimSuffix(name, ".md"), "imported"} {
		if in.Slug == "" {
			in.Slug = slugFrom(source)
		}
	}
	if err := checkAdminOnlyFields(s.model, in.Type, in.Fields, in.adminOnlyFields); err != nil {
		return Input{}, nil, err
	}

	read, err := readMarkdown([]byte(in.text), in.textLine)
	if err != nil {
		return Input{}, nil, err
	}
	sizes, err := s.imageSizes(ctx, read.images())
	if err != nil {
		return Input{}, nil, err
	}
	read.sizeImages(sizes)
	if in.Body, err = read.JSON(); err != nil {
		return Input{}, nil, err
	}
	return in.Input, append(notes, read.notes()...), nil
}

func (b *mdBody) notes() []string {
	var list []string
	for _, note := range []struct {
		n         int
		one, many string
	}{
		{b.lostImages, "1 image became a link: it is not in the media library.", "%d images became links: they are not in the media library."},
		{b.lostLinks, "1 link was left out: its address must start with https://, http://, mailto:, tel: or /.", "%d links were left out: an address must start with https://, http://, mailto:, tel: or /."},
		{b.keptHTML, "1 piece of HTML was kept for you to rewrite. The site does not show it.", "%d pieces of HTML were kept for you to rewrite. The site does not show them."},
		{b.lostTags, "1 HTML tag inside text was left out.", "%d HTML tags inside text were left out."},
	} {
		switch {
		case note.n == 1:
			list = append(list, note.one)
		case note.n > 1:
			list = append(list, fmt.Sprintf(note.many, note.n))
		}
	}
	return list
}

var slugSeparator = regexp.MustCompile(`[^a-z0-9]+`)

func slugFrom(s string) string {
	slug := strings.Trim(slugSeparator.ReplaceAllString(strings.ToLower(s), "-"), "-")
	return strings.TrimRight(slug[:min(len(slug), 200)], "-")
}

// imageSizes returns the size of each of srcs that is an image in the media library.
func (s *Store) imageSizes(ctx context.Context, srcs []string) (map[string]mdSize, error) {
	sizes := map[string]mdSize{}
	if len(srcs) == 0 {
		return sizes, nil
	}
	keys := make([]string, len(srcs))
	for i, src := range srcs {
		keys[i] = strings.TrimPrefix(src, "/media/")
	}
	rows, err := s.pool.Query(ctx, `SELECT storage_key, width, height FROM media
		WHERE storage_key = ANY($1) AND status = 'live' AND width > 0 AND height > 0`, keys)
	if err != nil {
		return nil, err
	}
	var key string
	var size mdSize
	_, err = pgx.ForEachRow(rows, []any{&key, &size.width, &size.height}, func() error {
		sizes["/media/"+key] = size
		return nil
	})
	return sizes, err
}

// cutFrontMatter splits a file into the YAML between its first line, ---, and
// the next such line, and the text behind it, which starts on line bodyLine.
func cutFrontMatter(file string) (front, body string, bodyLine int, err error) {
	first, rest, _ := strings.Cut(file, "\n")
	if strings.TrimRight(first, " \t") != "---" {
		return "", file, 1, nil
	}
	bodyLine = 1
	for start := 0; start < len(rest); {
		line, _, _ := strings.Cut(rest[start:], "\n")
		bodyLine++
		next := min(start+len(line)+1, len(rest))
		if strings.TrimRight(line, " \t") == "---" {
			return rest[:start], rest[next:], bodyLine + 1, nil
		}
		start = next
	}
	return "", "", 0, ValidationError{Msg: "the front matter has no closing --- line", Field: "file"}
}

// markdownInput is the entry a file describes. The body is still Markdown, in
// text, which starts on line textLine of the file.
type markdownInput struct {
	Input
	adminOnlyFields []string
	text            string
	textLine        int
}

var yamlErrorLine = regexp.MustCompile(`\bline (\d+):`)

func readFrontMatter(front string) (in markdownInput, notes []string, err error) {
	const problem = "the front matter is not valid YAML with one value for each key"
	// The nodes are read as they are: decoding them into a map expands merge
	// keys, which takes minutes for a file full of them.
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(front), &doc); err != nil {
		if m := yamlErrorLine.FindStringSubmatch(err.Error()); m != nil {
			line, _ := strconv.Atoi(m[1])
			return in, nil, ValidationError{Msg: fmt.Sprintf("line %d: %s", line+1, problem), Field: "file"} // --- is line 1
		}
		return in, nil, ValidationError{Msg: problem, Field: "file"}
	}
	values := map[string]*yaml.Node{}
	if len(doc.Content) > 0 {
		var ok bool
		if values, ok = yamlMap(doc.Content[0]); !ok {
			return in, nil, ValidationError{Msg: problem, Field: "file"}
		}
	}
	take := func(values map[string]*yaml.Node, key string) *yaml.Node {
		n := values[key]
		delete(values, key)
		if n == nil || n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
			return nil
		}
		return n
	}
	seo := map[string]*yaml.Node{}
	if n := take(values, "seo"); n != nil {
		var ok bool
		if seo, ok = yamlMap(n); !ok {
			return in, nil, ValidationError{Msg: "seo must hold title and description in the front matter", Field: "seo"}
		}
	}
	var excerpt, seoTitle, seoDescription string
	for _, text := range []struct {
		values     map[string]*yaml.Node
		key, field string
		to         *string
	}{
		{values, "title", "title", &in.Title}, {values, "slug", "slug", &in.Slug}, {values, "lang", "lang", &in.Lang}, {values, "type", "type", &in.Type},
		{values, "excerpt", "excerpt", &excerpt}, {seo, "title", "seo", &seoTitle}, {seo, "description", "seo", &seoDescription},
	} {
		n := take(text.values, text.key)
		if n == nil {
			continue
		}
		if n.Kind != yaml.ScalarNode {
			return in, nil, ValidationError{Msg: text.key + " must be text in the front matter", Field: text.field}
		}
		*text.to = n.Value
	}
	in.Excerpt = &excerpt
	if n := take(values, "comments_closed"); n != nil {
		if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!bool" {
			return in, nil, ValidationError{Msg: "comments_closed must be true or false in the front matter", Field: "comments_closed"}
		}
		closed, parseErr := strconv.ParseBool(n.Value)
		if parseErr != nil {
			return in, nil, ValidationError{Msg: "comments_closed must be true or false in the front matter", Field: "comments_closed"}
		}
		in.CommentsClosed = &closed
	}
	if in.SEO, err = json.Marshal(markedSEO{Title: yamlText(seoTitle), Description: yamlText(seoDescription)}); err != nil {
		return in, nil, err
	}
	if n := take(values, "fields"); n != nil {
		value, ok := yamlValue(n)
		if !ok {
			return in, nil, ValidationError{Msg: "fields must not use YAML aliases, a key twice, or keys that are not text", Field: "fields"}
		}
		if in.Fields, err = json.Marshal(value); err != nil {
			return in, nil, err
		}
	}
	if n := take(values, "admin_only_fields"); n != nil {
		value, _ := yamlValue(n)
		keys, ok := value.([]any)
		for _, key := range keys {
			name, isText := key.(string)
			ok = ok && isText
			in.adminOnlyFields = append(in.adminOnlyFields, name)
		}
		if !ok {
			return in, nil, ValidationError{Msg: "admin_only_fields must be a list of field keys", Field: "admin_only_fields"}
		}
	}
	unused := slices.Sorted(maps.Keys(values))
	for _, key := range slices.Sorted(maps.Keys(seo)) {
		unused = append(unused, "seo."+key)
	}
	if len(unused) > 0 {
		// A file from another tool can have hundreds of keys.
		list := strings.Join(unused[:min(len(unused), 10)], ", ")
		if len(unused) > 10 {
			list += fmt.Sprintf(" and %d more", len(unused)-10)
		}
		notes = append(notes, "Not imported from the front matter: "+list+".")
	}
	return in, notes, nil
}

// yamlMap is the values of n by key; ok is false when n is not a map with
// different texts as its keys.
func yamlMap(n *yaml.Node) (values map[string]*yaml.Node, ok bool) {
	if n.Kind != yaml.MappingNode {
		return nil, false
	}
	values = make(map[string]*yaml.Node, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := n.Content[i]
		if key.Kind != yaml.ScalarNode || values[key.Value] != nil {
			return nil, false
		}
		values[key.Value] = n.Content[i+1]
	}
	return values, true
}

// fieldsYAML is an object of custom fields as YAML, nil when it is empty.
func fieldsYAML(fields json.RawMessage) (*yaml.Node, error) {
	decoder := json.NewDecoder(bytes.NewReader(fields))
	decoder.UseNumber()
	var values map[string]any
	if len(fields) == 0 {
		return nil, nil
	}
	if err := decoder.Decode(&values); err != nil {
		return nil, fmt.Errorf("decode stored fields: %w", err)
	}
	if len(values) == 0 {
		return nil, nil
	}
	return yamlNode(values), nil
}

func yamlNode(v any) *yaml.Node {
	scalar := func(tag, value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value}
	}
	switch v := v.(type) {
	case map[string]any:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, key := range slices.Sorted(maps.Keys(v)) {
			n.Content = append(n.Content, yamlText(key).node(), yamlNode(v[key]))
		}
		return n
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, item := range v {
			n.Content = append(n.Content, yamlNode(item))
		}
		return n
	case string:
		return yamlText(v).node()
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return scalar("!!float", v.String())
		}
		return scalar("!!int", v.String())
	case bool:
		return scalar("!!bool", strconv.FormatBool(v))
	}
	return scalar("!!null", "null")
}

// yamlValue is the JSON value of n: a number keeps its digits, and what YAML
// has and JSON does not, such as a date, is text. ok is false for an alias,
// which could make a small file huge, and for keys yamlMap does not take.
func yamlValue(n *yaml.Node) (v any, ok bool) {
	switch n.Kind {
	case yaml.MappingNode:
		values, ok := yamlMap(n)
		if !ok {
			return nil, false
		}
		out := make(map[string]any, len(values))
		for key, value := range values {
			if out[key], ok = yamlValue(value); !ok {
				return nil, false
			}
		}
		return out, true
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, item := range n.Content {
			if out[i], ok = yamlValue(item); !ok {
				return nil, false
			}
		}
		return out, true
	case yaml.ScalarNode:
		switch n.ShortTag() {
		case "!!null":
			return nil, true
		case "!!bool":
			var b bool
			err := n.Decode(&b)
			return b, err == nil
		case "!!int", "!!float":
			if json.Valid([]byte(n.Value)) {
				return json.Number(n.Value), true
			}
		}
		return n.Value, true
	}
	return nil, false
}
