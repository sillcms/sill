package content

import (
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"

	"gocms/api/internal/model"
)

func linkHrefLengthError() string {
	return fmt.Sprintf("link href must be at most %d characters", MaxLinkHref)
}

type bodyLink struct {
	href, path, blockType string
}

// checkBodyLinkLengths refuses a link over MaxLinkHref that the body did not
// already have. stored holds the live and draft bodies the save starts from.
func checkBodyLinkLengths(body json.RawMessage, stored ...json.RawMessage) error {
	kept := map[string]bool{}
	for _, old := range stored {
		for _, link := range bodyLinks(old) {
			if utf8.RuneCountInString(link.href) > MaxLinkHref {
				kept[link.href] = true
			}
		}
	}
	for _, link := range bodyLinks(body) {
		if utf8.RuneCountInString(link.href) > MaxLinkHref && !kept[link.href] {
			problem := link.path + ": " + linkHrefLengthError()
			return ValidationError{Msg: problem, Field: "body", Path: link.path, BlockType: link.blockType}
		}
	}
	return nil
}

func bodyLinks(body json.RawMessage) []bodyLink {
	var blocks []map[string]any
	if err := json.Unmarshal(body, &blocks); err != nil {
		return nil
	}
	var out []bodyLink
	for i, block := range blocks {
		at := fmt.Sprintf("body[%d]", i)
		typ, _ := block["_type"].(string)
		out = append(out, objectLinks(block, at, typ, false)...)
		linkObject := func(v any, path string, hrefForAnyType bool) {
			if object, ok := v.(map[string]any); ok {
				out = append(out, objectLinks(object, path, typ, hrefForAnyType)...)
			}
		}
		linkObjects := func(v any, path string, hrefForAnyType bool) {
			items, _ := v.([]any)
			for j, item := range items {
				linkObject(item, fmt.Sprintf("%s[%d]", path, j), hrefForAnyType)
			}
		}
		switch typ {
		case "sectionColumns":
			columns, _ := block["columns"].([]any)
			for j, column := range columns {
				object, ok := column.(map[string]any)
				if !ok {
					continue
				}
				nested, _ := object["blocks"].([]any)
				for k, item := range nested {
					linkObject(item, fmt.Sprintf("%s.columns[%d].blocks[%d]", at, j, k), false)
				}
			}
		case "sectionFaq":
			items, _ := block["items"].([]any)
			for j, item := range items {
				object, ok := item.(map[string]any)
				if !ok {
					continue
				}
				answers, _ := object["answer"].([]any)
				for k, answer := range answers {
					linkObject(answer, fmt.Sprintf("%s.items[%d].answer[%d]", at, j, k), false)
				}
			}
			linkObjects(block["buttons"], at+".buttons", true)
		case "sectionCards":
			linkObjects(block["cards"], at+".cards", true)
			linkObjects(block["buttons"], at+".buttons", true)
		case "sectionHero":
			linkObjects(block["buttons"], at+".buttons", true)
		case "sectionCta":
			linkObject(block["button"], at+".button", true)
		case "sectionLogos":
			linkObjects(block["logos"], at+".logos", true)
		}
	}
	return out
}

// objectLinks is the links entry_body_links reads in one block-like object:
// the link marks a text uses, or the object's own href. hrefForAnyType matches
// the section objects whose type entry_body_links drops before reading href.
func objectLinks(object map[string]any, at, blockType string, hrefForAnyType bool) []bodyLink {
	var out []bodyLink
	typ, _ := object["_type"].(string)
	if href, ok := object["href"].(string); ok && (hrefForAnyType || typ != "block") {
		out = append(out, bodyLink{href: href, path: at + ".href", blockType: blockType})
	}
	if typ != "block" {
		return out
	}
	type markDef struct {
		key, href, at string
	}
	var defs []markDef
	marks, _ := object["markDefs"].([]any)
	for i, raw := range marks {
		def, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		key, _ := def["_key"].(string)
		href, _ := def["href"].(string)
		typ, _ := def["_type"].(string)
		if key != "" && typ == "link" {
			defs = append(defs, markDef{key: key, href: href, at: fmt.Sprintf("%s.markDefs[%d].href", at, i)})
		}
	}
	used := map[string]bool{}
	children, _ := object["children"].([]any)
	for _, raw := range children {
		child, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for _, mark := range stringsOf(child["marks"]) {
			used[mark] = true
		}
	}
	for _, def := range defs {
		if used[def.key] {
			out = append(out, bodyLink{href: def.href, path: def.at, blockType: blockType})
		}
	}
	return out
}

func stringsOf(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// longStoredURLs is the over-limit addresses of t's URL fields that the entry
// itself already holds, by field. A translation source's addresses count only
// for a field every translation shares, and only when the entry follows it. Broken stored JSON simply cannot
// grandfather a link.
func (s *Store) longStoredURLs(t model.TypeDef, own []version, translations ...version) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	collect := func(v version, sharedOnly bool) {
		if len(v.fields) == 0 {
			return
		}
		carried, err := s.carryFields(v.typ, t.Key, v.fields)
		if err != nil {
			return
		}
		values, err := model.ParseValues(carried)
		if err != nil {
			return
		}
		visible := t.Visible(values)
		was, _ := s.model.Type(v.typ)
		for _, f := range t.Fields {
			if f.Kind != model.KindURL || sharedOnly && f.Translatable {
				continue
			}
			// Another type can hold any text under this key.
			if slices.ContainsFunc(was.Fields, func(old model.FieldDef) bool { return old.Key == f.Key && old.Kind != model.KindURL }) {
				continue
			}
			var href string
			if raw, ok := visible[f.Key]; ok && json.Unmarshal(raw, &href) == nil && utf8.RuneCountInString(href) > MaxLinkHref {
				if out[f.Key] == nil {
					out[f.Key] = map[string]bool{}
				}
				out[f.Key][href] = true
			}
		}
	}
	for _, v := range own {
		collect(v, false)
	}
	for _, v := range translations {
		collect(v, true)
	}
	return out
}

func checkFieldLinkLengths(t model.TypeDef, merged model.Values, kept map[string]map[string]bool, checkAdminOnly bool) error {
	for _, f := range t.Fields {
		if f.Kind != model.KindURL || f.AdminOnly && !checkAdminOnly {
			continue
		}
		raw, ok := merged[f.Key]
		if !ok || string(raw) == "null" {
			continue
		}
		var href string
		if err := json.Unmarshal(raw, &href); err != nil {
			continue
		}
		if utf8.RuneCountInString(href) > MaxLinkHref && !kept[f.Key][href] {
			return refuseField(f, linkHrefLengthError())
		}
	}
	return nil
}
