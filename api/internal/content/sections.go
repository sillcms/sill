package content

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gocms/api/internal/redirects"
)

// SectionTypePrefix starts the _type of every page section block.
const SectionTypePrefix = "section"

// Limits of the section shapes.
const (
	MinSectionColumns = 2
	MaxSectionColumns = 3
	MinSectionCards   = 2
	MaxSectionCards   = 6
	MaxSectionButtons = 2
	// These bound the work one body adds to search indexing and rendering.
	// Bodies stored before the limits still load; only saving one over a
	// limit is refused.
	MaxColumnBlocks    = 200
	MaxFaqItems        = 100
	MaxFaqAnswerBlocks = 20
	MaxSectionLogos    = 100
	MinInstallCommands = 1
	MaxInstallCommands = 5
	// MaxInstallCommand is the longest command, in characters.
	MaxInstallCommand = 300

	MinComparisonColumns = 2
	MaxComparisonColumns = 6
	MaxComparisonRows    = 40
	// MaxComparisonCellText is in characters, not bytes.
	MaxComparisonCellText = 120
	// MaxSectionLabel is the longest label, in characters, after trimming.
	MaxSectionLabel = 80
	// MaxCardLinkLabel and MaxSectionBadge are in characters, after trimming.
	MaxCardLinkLabel = 80
	MaxSectionBadge  = 30
)

// These sections validate the blocks they hold through blockSchemas, which
// would make an initialization cycle in its map literal.
func init() {
	blockSchemas["sectionColumns"] = []blockSchema{sectionColumnsV1}
	blockSchemas["sectionFaq"] = []blockSchema{sectionFaqV1}
}

// IsSection reports whether blockType is a page section.
func IsSection(blockType string) bool {
	_, known := blockSchemas[blockType]
	return known && strings.HasPrefix(blockType, SectionTypePrefix)
}

var (
	sectionBackgrounds = []string{"default", "muted", "accent", "dark"}
	sectionSpacings    = []string{"none", "small", "medium", "large"}
	sectionWidths      = []string{"narrow", "normal", "wide", "full"}
	heroAlignments     = []string{"left", "center", "right"}
	ctaStyles          = []string{"default", "accent"}
	comparisonValues   = []string{"yes", "no", "partial", "text"}
	anchorIDPattern    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	// SectionStylePattern is a style key a theme declares. Any key that fits is
	// stored, declared by the active theme or not, so switching themes never
	// makes a body invalid.
	SectionStylePattern = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
)

// sectionCommonProblem checks the fields every section carries: the label
// shown above its heading, settings, which themes read, and collapsed, which
// only the editor reads.
func sectionCommonProblem(b map[string]any) *blockProblem {
	if p := optionalShortText(b, "label", "", MaxSectionLabel); p != nil {
		return p
	}
	if raw, present := b["collapsed"]; present {
		if _, ok := raw.(bool); !ok {
			return &blockProblem{".collapsed", "collapsed must be a boolean"}
		}
	}
	raw, present := b["settings"]
	if !present {
		return nil
	}
	settings, ok := raw.(map[string]any)
	if !ok {
		return &blockProblem{".settings", "settings must be an object"}
	}
	for _, f := range []struct {
		key     string
		allowed []string
	}{{"background", sectionBackgrounds}, {"spacing", sectionSpacings}, {"width", sectionWidths}} {
		if p := optionalChoice(settings, f.key, f.allowed, ".settings."+f.key); p != nil {
			return p
		}
	}
	if raw, present := settings["anchorId"]; present {
		if id, ok := raw.(string); !ok || !anchorIDPattern.MatchString(id) {
			return &blockProblem{".settings.anchorId", "anchorId must start with a letter and hold at most 64 letters, digits, - or _"}
		}
	}
	if raw, present := settings["style"]; present {
		if style, ok := raw.(string); !ok || !SectionStylePattern.MatchString(style) {
			return &blockProblem{".settings.style", "style must be 1 to 40 lowercase letters, digits or -"}
		}
	}
	if raw, present := settings["hidden"]; present {
		if _, ok := raw.(bool); !ok {
			return &blockProblem{".settings.hidden", "hidden must be a boolean"}
		}
	}
	return nil
}

func sectionHeroV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if p := requiredText(b, "heading", ""); p != nil {
		return p
	}
	if !optionalString(b, "subheading") {
		return &blockProblem{".subheading", "subheading must be a string"}
	}
	if p := optionalImage(b, "image", ""); p != nil {
		return p
	}
	if p := optionalButtons(b); p != nil {
		return p
	}
	return optionalChoice(b, "alignment", heroAlignments, ".alignment")
}

func sectionColumnsV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	columns, ok := b["columns"].([]any)
	if !ok || len(columns) < MinSectionColumns || len(columns) > MaxSectionColumns {
		return &blockProblem{".columns", fmt.Sprintf("columns must be an array of %d to %d", MinSectionColumns, MaxSectionColumns)}
	}
	for j, raw := range columns {
		at := fmt.Sprintf(".columns[%d]", j)
		column, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "columns must be objects"}
		}
		blocks, ok := column["blocks"].([]any)
		if !ok {
			return &blockProblem{at + ".blocks", "column blocks must be an array"}
		}
		if len(blocks) > MaxColumnBlocks {
			return &blockProblem{at + ".blocks", fmt.Sprintf("a column holds at most %d blocks", MaxColumnBlocks)}
		}
		for k, raw := range blocks {
			bt := fmt.Sprintf("%s.blocks[%d]", at, k)
			block, ok := raw.(map[string]any)
			if !ok {
				return &blockProblem{bt, "column blocks must be objects"}
			}
			t, _ := block["_type"].(string)
			if t == "" {
				return &blockProblem{bt + "._type", "every column block needs a _type"}
			}
			if strings.HasPrefix(t, SectionTypePrefix) {
				return &blockProblem{bt + "._type", "a column cannot hold a section"}
			}
			if p := blockProblemOf(t, block); p != nil {
				return &blockProblem{bt + p.path, p.msg}
			}
		}
	}
	return nil
}

func sectionCardsV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if !optionalString(b, "heading") {
		return &blockProblem{".heading", "heading must be a string"}
	}
	if p := introAndButtonsProblem(b); p != nil {
		return p
	}
	cards, ok := b["cards"].([]any)
	if !ok || len(cards) < MinSectionCards || len(cards) > MaxSectionCards {
		return &blockProblem{".cards", fmt.Sprintf("cards must be an array of %d to %d", MinSectionCards, MaxSectionCards)}
	}
	for j, raw := range cards {
		at := fmt.Sprintf(".cards[%d]", j)
		card, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "cards must be objects"}
		}
		if p := requiredText(card, "title", at); p != nil {
			return p
		}
		if !optionalString(card, "text") {
			return &blockProblem{at + ".text", "card text must be a string"}
		}
		if p := optionalShortText(card, "badge", at, MaxSectionBadge); p != nil {
			return p
		}
		if p := optionalShortText(card, "linkLabel", at, MaxCardLinkLabel); p != nil {
			return p
		}
		if p := optionalImage(card, "image", at); p != nil {
			return p
		}
		if p := optionalHref(card, at); p != nil {
			return p
		}
	}
	return nil
}

func sectionCtaV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if p := requiredText(b, "heading", ""); p != nil {
		return p
	}
	if !optionalString(b, "text") {
		return &blockProblem{".text", "text must be a string"}
	}
	if p := sectionButtonProblem(b["button"], ".button"); p != nil {
		return p
	}
	return optionalChoice(b, "style", ctaStyles, ".style")
}

func sectionFaqV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if !optionalString(b, "heading") {
		return &blockProblem{".heading", "heading must be a string"}
	}
	if p := introAndButtonsProblem(b); p != nil {
		return p
	}
	items, ok := b["items"].([]any)
	if !ok || len(items) == 0 {
		return &blockProblem{".items", "items must be a non-empty array"}
	}
	if len(items) > MaxFaqItems {
		return &blockProblem{".items", fmt.Sprintf("items must hold at most %d questions", MaxFaqItems)}
	}
	for j, raw := range items {
		at := fmt.Sprintf(".items[%d]", j)
		item, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "items must be objects"}
		}
		if p := requiredText(item, "question", at); p != nil {
			return p
		}
		if p := optionalShortText(item, "badge", at, MaxSectionBadge); p != nil {
			return p
		}
		answer, ok := item["answer"].([]any)
		if !ok || len(answer) == 0 {
			return &blockProblem{at + ".answer", "answer must be a non-empty array of text blocks"}
		}
		if len(answer) > MaxFaqAnswerBlocks {
			return &blockProblem{at + ".answer", fmt.Sprintf("an answer holds at most %d text blocks", MaxFaqAnswerBlocks)}
		}
		for k, raw := range answer {
			bt := fmt.Sprintf("%s.answer[%d]", at, k)
			block, ok := raw.(map[string]any)
			if !ok || block["_type"] != "block" {
				return &blockProblem{bt, "answer blocks must be text blocks"}
			}
			if p := blockProblemOf("block", block); p != nil {
				return &blockProblem{bt + p.path, p.msg}
			}
		}
	}
	return nil
}

func sectionQuoteV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if p := requiredText(b, "quote", ""); p != nil {
		return p
	}
	if !optionalString(b, "name") {
		return &blockProblem{".name", "name must be a string"}
	}
	if !optionalString(b, "role") {
		return &blockProblem{".role", "role must be a string"}
	}
	return optionalImage(b, "photo", "")
}

func sectionLogosV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if !optionalString(b, "heading") {
		return &blockProblem{".heading", "heading must be a string"}
	}
	logos, ok := b["logos"].([]any)
	if !ok || len(logos) == 0 {
		return &blockProblem{".logos", "logos must be a non-empty array"}
	}
	if len(logos) > MaxSectionLogos {
		return &blockProblem{".logos", fmt.Sprintf("logos must hold at most %d logos", MaxSectionLogos)}
	}
	for j, raw := range logos {
		at := fmt.Sprintf(".logos[%d]", j)
		logo, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "logos must be objects"}
		}
		if p := imageProblem(logo, at); p != nil {
			return p
		}
		if p := optionalHref(logo, at); p != nil {
			return p
		}
	}
	return nil
}

func sectionInstallV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if !optionalString(b, "heading") {
		return &blockProblem{".heading", "heading must be a string"}
	}
	if !optionalString(b, "intro") {
		return &blockProblem{".intro", "intro must be a string"}
	}
	commands, ok := b["commands"].([]any)
	if !ok || len(commands) < MinInstallCommands || len(commands) > MaxInstallCommands {
		return &blockProblem{".commands", fmt.Sprintf("commands must be an array of %d to %d", MinInstallCommands, MaxInstallCommands)}
	}
	for j, raw := range commands {
		at := fmt.Sprintf(".commands[%d]", j)
		command, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "commands must be objects"}
		}
		if !optionalString(command, "label") {
			return &blockProblem{at + ".label", "label must be a string"}
		}
		if p := requiredText(command, "command", at); p != nil {
			return p
		}
		line, _ := command["command"].(string)
		if strings.ContainsAny(line, "\r\n") {
			return &blockProblem{at + ".command", "command must be one line"}
		}
		if utf8.RuneCountInString(line) > MaxInstallCommand {
			return &blockProblem{at + ".command", fmt.Sprintf("command must be at most %d characters", MaxInstallCommand)}
		}
	}
	return nil
}

// sectionComparisonV1 is a table of products by features: one cell per
// column in every row, each yes, no, partial or a short text.
func sectionComparisonV1(b map[string]any) *blockProblem {
	if p := sectionCommonProblem(b); p != nil {
		return p
	}
	if p := requiredText(b, "heading", ""); p != nil {
		return p
	}
	if !optionalString(b, "intro") {
		return &blockProblem{".intro", "intro must be a string"}
	}
	columns, ok := b["columns"].([]any)
	if !ok || len(columns) < MinComparisonColumns || len(columns) > MaxComparisonColumns {
		return &blockProblem{".columns", fmt.Sprintf("columns must be an array of %d to %d", MinComparisonColumns, MaxComparisonColumns)}
	}
	highlighted := false
	for j, raw := range columns {
		at := fmt.Sprintf(".columns[%d]", j)
		column, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "columns must be objects"}
		}
		if p := requiredText(column, "heading", at); p != nil {
			return p
		}
		if raw, present := column["highlighted"]; present {
			on, ok := raw.(bool)
			if !ok {
				return &blockProblem{at + ".highlighted", "highlighted must be a boolean"}
			}
			if on && highlighted {
				return &blockProblem{at + ".highlighted", "only one column may be highlighted"}
			}
			highlighted = highlighted || on
		}
	}
	raw, present := b["rows"]
	if !present {
		return nil
	}
	rows, ok := raw.([]any)
	if !ok || len(rows) > MaxComparisonRows {
		return &blockProblem{".rows", fmt.Sprintf("rows must be an array of at most %d", MaxComparisonRows)}
	}
	for j, raw := range rows {
		at := fmt.Sprintf(".rows[%d]", j)
		row, ok := raw.(map[string]any)
		if !ok {
			return &blockProblem{at, "rows must be objects"}
		}
		if p := requiredText(row, "label", at); p != nil {
			return p
		}
		if !optionalString(row, "note") {
			return &blockProblem{at + ".note", "note must be a string"}
		}
		cells, ok := row["cells"].([]any)
		if !ok || len(cells) != len(columns) {
			return &blockProblem{at + ".cells", fmt.Sprintf("cells must be an array of %d, one per column", len(columns))}
		}
		for k, raw := range cells {
			if p := comparisonCellProblem(raw, fmt.Sprintf("%s.cells[%d]", at, k)); p != nil {
				return p
			}
		}
	}
	return nil
}

func comparisonCellProblem(raw any, at string) *blockProblem {
	cell, ok := raw.(map[string]any)
	if !ok {
		return &blockProblem{at, "cells must be objects"}
	}
	value, ok := cell["value"].(string)
	if !ok || !slices.Contains(comparisonValues, value) {
		return &blockProblem{at + ".value", "value must be one of " + strings.Join(comparisonValues, ", ")}
	}
	if value == "text" {
		if p := requiredText(cell, "text", at); p != nil {
			return p
		}
	} else if !optionalString(cell, "text") {
		return &blockProblem{at + ".text", "text must be a string"}
	}
	if s, _ := cell["text"].(string); utf8.RuneCountInString(s) > MaxComparisonCellText {
		return &blockProblem{at + ".text", fmt.Sprintf("text must be at most %d characters", MaxComparisonCellText)}
	}
	return nil
}

func introAndButtonsProblem(b map[string]any) *blockProblem {
	if !optionalString(b, "intro") {
		return &blockProblem{".intro", "intro must be a string"}
	}
	return optionalButtons(b)
}

func optionalButtons(b map[string]any) *blockProblem {
	raw, present := b["buttons"]
	if !present {
		return nil
	}
	buttons, ok := raw.([]any)
	if !ok || len(buttons) > MaxSectionButtons {
		return &blockProblem{".buttons", fmt.Sprintf("buttons must be an array of at most %d", MaxSectionButtons)}
	}
	for j, raw := range buttons {
		if p := sectionButtonProblem(raw, fmt.Sprintf(".buttons[%d]", j)); p != nil {
			return p
		}
	}
	return nil
}

// optionalShortText checks an optional string of at most limit characters, not
// counting the space around it.
func optionalShortText(obj map[string]any, key, at string, limit int) *blockProblem {
	raw, present := obj[key]
	if !present {
		return nil
	}
	s, ok := raw.(string)
	if !ok {
		return &blockProblem{at + "." + key, key + " must be a string"}
	}
	if utf8.RuneCountInString(strings.TrimSpace(s)) > limit {
		return &blockProblem{at + "." + key, fmt.Sprintf("%s must be at most %d characters", key, limit)}
	}
	return nil
}

// sectionButtonProblem checks a {text, href} button object as the button block does.
func sectionButtonProblem(raw any, at string) *blockProblem {
	button, ok := raw.(map[string]any)
	if !ok {
		return &blockProblem{at, "button must be an object with text and href"}
	}
	if p := buttonBlockV1(button); p != nil {
		return &blockProblem{at + p.path, p.msg}
	}
	return nil
}

func requiredText(obj map[string]any, key, at string) *blockProblem {
	if s, ok := obj[key].(string); !ok || strings.TrimSpace(s) == "" {
		return &blockProblem{at + "." + key, key + " is required"}
	}
	return nil
}

func optionalImage(obj map[string]any, key, at string) *blockProblem {
	raw, present := obj[key]
	if !present {
		return nil
	}
	img, ok := raw.(map[string]any)
	if !ok {
		return &blockProblem{at + "." + key, key + " must be an image object"}
	}
	return imageProblem(img, at+"."+key)
}

func optionalHref(obj map[string]any, at string) *blockProblem {
	raw, present := obj["href"]
	if !present {
		return nil
	}
	if href, ok := raw.(string); !ok || !redirects.ValidTarget(href) {
		return &blockProblem{at + ".href", "href must be a site path or an absolute http(s) URL"}
	}
	return nil
}

func optionalChoice(obj map[string]any, key string, allowed []string, path string) *blockProblem {
	raw, present := obj[key]
	if !present {
		return nil
	}
	if s, ok := raw.(string); !ok || !slices.Contains(allowed, s) {
		return &blockProblem{path, key + " must be one of " + strings.Join(allowed, ", ")}
	}
	return nil
}

// sectionText is the translatable text of a section in reading order, its
// label first, then the fields of its own type only: a field the type does not define is
// ignored, so an unknown field stored for a future shape never counts. It
// holds every field a translator edits, button labels and image alt text
// included, which is a superset of what entry_plain_text indexes for search.
// Each card, FAQ item, logo and comparison row is read whole before the next one.
func sectionText(b map[string]any) string {
	var parts []string
	add := func(v any) {
		if s, ok := v.(string); ok && s != "" {
			parts = append(parts, s)
		}
	}
	alt := func(v any) {
		if img, ok := v.(map[string]any); ok {
			add(img["alt"])
		}
	}
	blocks := func(v any) {
		for _, block := range objects(v) {
			add(blockText(block))
		}
	}
	buttons := func() {
		for _, button := range objects(b["buttons"]) {
			add(button["text"])
		}
	}
	add(b["label"])
	switch b["_type"] {
	case "sectionHero":
		add(b["heading"])
		add(b["subheading"])
		buttons()
		alt(b["image"])
	case "sectionColumns":
		for _, column := range objects(b["columns"]) {
			blocks(column["blocks"])
		}
	case "sectionCards":
		add(b["heading"])
		add(b["intro"])
		for _, c := range objects(b["cards"]) {
			add(c["badge"])
			add(c["title"])
			add(c["text"])
			add(c["linkLabel"])
			alt(c["image"])
		}
		buttons()
	case "sectionCta":
		add(b["heading"])
		add(b["text"])
		if button, ok := b["button"].(map[string]any); ok {
			add(button["text"])
		}
	case "sectionFaq":
		add(b["heading"])
		add(b["intro"])
		for _, item := range objects(b["items"]) {
			add(item["question"])
			add(item["badge"])
			blocks(item["answer"])
		}
		buttons()
	case "sectionQuote":
		add(b["quote"])
		add(b["name"])
		add(b["role"])
		alt(b["photo"])
	case "sectionInstall":
		add(b["heading"])
		add(b["intro"])
		for _, c := range objects(b["commands"]) {
			add(c["label"])
		}
	case "sectionLogos":
		add(b["heading"])
		for _, logo := range objects(b["logos"]) {
			add(logo["alt"])
		}
	case "sectionComparison":
		add(b["heading"])
		add(b["intro"])
		for _, column := range objects(b["columns"]) {
			add(column["heading"])
		}
		for _, row := range objects(b["rows"]) {
			add(row["label"])
			for _, cell := range objects(row["cells"]) {
				if cell["value"] == "text" {
					add(cell["text"])
				}
			}
			add(row["note"])
		}
	}
	return strings.Join(parts, " ")
}

func objects(v any) []map[string]any {
	items, _ := v.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
