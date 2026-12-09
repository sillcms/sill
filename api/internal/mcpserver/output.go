package mcpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"

	"gocms/api/internal/menus"
)

// toolOutput is every tool's structured result. The text content carries the
// same JSON, so clients without structuredContent support read the same shape.
type toolOutput[T any] struct {
	Data T `json:"data"`
}

type deletedOutput struct {
	Deleted bool `json:"deleted"`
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
