package mcpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/menus"
)

// toolOutput is every tool's structured result. The text content carries the
// same JSON, so clients without structuredContent support read the same shape.
type toolOutput[T any] struct {
	Data T `json:"data"`
}

type deletedOutput struct {
	Deleted bool `json:"deleted"`
	// The audit record names what was deleted without putting either field in
	// the tool's answer.
	objectID   string
	objectName string
}

// menuItemDef has menus.Item's fields under another type name, so the
// schema generator describes it once instead of hitting the Children cycle.
type menuItemDef menus.Item

const menuItemRef = "#/$defs/menu_item"

var outputTypeSchemas = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[uuid.UUID]():       {Type: "string", Format: "uuid"},
	reflect.TypeFor[json.RawMessage](): {},
	reflect.TypeFor[menus.Item]():      {Ref: menuItemRef},
}

// outputSchema describes toolOutput[T]. It panics on a type the generator
// cannot describe, which only a code change can cause.
func outputSchema[T any]() *jsonschema.Schema {
	opts := &jsonschema.ForOptions{TypeSchemas: outputTypeSchemas}
	s, err := jsonschema.For[toolOutput[T]](opts)
	if err != nil {
		panic(fmt.Errorf("MCP output schema: %w", err))
	}
	raw, err := json.Marshal(s)
	if err != nil {
		panic(fmt.Errorf("MCP output schema: %w", err))
	}
	if bytes.Contains(raw, []byte(menuItemRef)) {
		item, err := jsonschema.For[menuItemDef](opts)
		if err != nil {
			panic(fmt.Errorf("MCP output schema: %w", err))
		}
		s.Defs = map[string]*jsonschema.Schema{"menu_item": item}
	}
	return s
}

// outputSchemaFor describes one tool's output. list_entries needs descriptions
// the shared entry type cannot carry, because only that list limits texts.
func outputSchemaFor[Out any](name string) *jsonschema.Schema {
	schema := outputSchema[Out]()
	if name == "list_entries" {
		describeListEntryTextLimit(schema)
		return schema
	}
	var out Out
	if _, ok := any(out).(content.Entry); ok {
		requireEntryBody(schema)
	}
	return schema
}

// requireEntryBody marks body required in a single-entry output. list_entries
// is the only output whose Entry type can leave a body out.
func requireEntryBody(schema *jsonschema.Schema) {
	data := schema.Properties["data"]
	if data == nil || data.Properties["body"] == nil {
		panic("MCP entry output schema has no body")
	}
	if slices.Contains(data.Required, "body") {
		return
	}
	at := slices.Index(data.Required, "title")
	if at < 0 {
		data.Required = append(data.Required, "body")
		return
	}
	data.Required = slices.Insert(data.Required, at+1, "body")
}

func describeListEntryTextLimit(schema *jsonschema.Schema) {
	data := schema.Properties["data"]
	if data == nil || data.Items == nil {
		panic("MCP list_entries output schema has no entry items")
	}
	entry := data.Items
	if body := entry.Properties["body"]; body != nil {
		body.Description = "Portable Text blocks. list_entries leaves body out when body_omitted is true."
	}
	if fields := entry.Properties["fields"]; fields != nil {
		fields.Description = "Custom field values by key. list_entries leaves fields out when body_omitted is true."
	}
	omitted := entry.Properties["body_omitted"]
	if omitted == nil {
		panic("MCP list_entries output schema has no body_omitted")
	}
	omitted.Description = "True when the entries up to this one pass the list's 1 MiB total of bodies, seo objects, excerpts and custom fields in list order. Body and custom fields are left out; seo and excerpt stay, and get_entry returns the full entry."
}
