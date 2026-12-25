package content

import (
	"encoding/json"
	"fmt"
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
		out = append(out, objectLinks(block, at, typ)...)
		linkObject := func(v any, path string) {
			if object, ok := v.(map[string]any); ok {
				out = append(out, objectLinks(object, path, typ)...)
			}
		}
		linkObjects := func(v any, path string) {
			items, _ := v.([]any)
			for j, item := range items {
				linkObject(item, fmt.Sprintf("%s[%d]", path, j))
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
					linkObject(item, fmt.Sprintf("%s.columns[%d].blocks[%d]", at, j, k))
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
					linkObject(answer, fmt.Sprintf("%s.items[%d].answer[%d]", at, j, k))
				}
			}
			linkObjects(block["buttons"], at+".buttons")
		case "sectionCards":
			linkObjects(block["cards"], at+".cards")
			linkObjects(block["buttons"], at+".buttons")
		case "sectionHero":
			linkObjects(block["buttons"], at+".buttons")
		case "sectionCta":
			linkObject(block["button"], at+".button")
		case "sectionLogos":
			linkObjects(block["logos"], at+".logos")
		}
	}
	return out
}

// objectLinks is the links entry_body_links reads in one block-like object:
// the link marks a text uses, or the object's own href.
func objectLinks(object map[string]any, at, blockType string) []bodyLink {
	if typ, _ := object["_type"].(string); typ != "block" {
		if href, ok := object["href"].(string); ok {
			return []bodyLink{{href: href, path: at + ".href", blockType: blockType}}
		}
		return nil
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
	var out []bodyLink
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

// longStoredURLs is the over-limit addresses of t's URL fields that versions
// already hold. Broken stored JSON simply cannot grandfather a link.
func (s *Store) longStoredURLs(t model.TypeDef, versions ...version) map[string]bool {
	out := map[string]bool{}
	for _, v := range versions {
		if len(v.fields) == 0 {
			continue
		}
		carried, err := s.carryFields(v.typ, t.Key, v.fields)
		if err != nil {
			continue
		}
		values, err := model.ParseValues(carried)
		if err != nil {
			continue
		}
		for _, f := range t.Fields {
			if f.Kind != model.KindURL {
				continue
			}
			var href string
			if raw, ok := values[f.Key]; ok && json.Unmarshal(raw, &href) == nil && utf8.RuneCountInString(href) > MaxLinkHref {
				out[href] = true
			}
		}
	}
	return out
}

func checkFieldLinkLengths(t model.TypeDef, merged model.Values, kept map[string]bool) error {
	for _, f := range t.Fields {
		if f.Kind != model.KindURL {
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
		if utf8.RuneCountInString(href) > MaxLinkHref && !kept[href] {
			return refuseField(f, linkHrefLengthError())
		}
	}
	return nil
}
