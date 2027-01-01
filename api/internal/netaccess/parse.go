package netaccess

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const MaxDocumentBytes = 256 * 1024

type networkPosition struct {
	name       string
	line       int
	fieldLines map[string]int
}

// ParseRule reads one JSON or YAML network access document. YAML 1.2 contains
// JSON, so both forms pass through the same node tree and the same limits.
func ParseRule(data []byte, trusted []netip.Prefix) (Rule, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return Rule{}, documentError(1, "empty network access document")
	}
	if len(data) > MaxDocumentBytes {
		return Rule{}, documentError(1, "network access document is larger than 256 KiB")
	}
	// The YAML parser reads UTF-16 too, which the checks below can't.
	if !utf8.Valid(data) {
		return Rule{}, documentError(1, "the document must be UTF-8 text")
	}
	if err := refuseHiddenLineBreaks(data); err != nil {
		return Rule{}, err
	}
	if json.Valid(data) {
		data = yamlEscapes(data)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return Rule{}, documentError(1, "empty network access document")
		}
		return Rule{}, syntaxError(err)
	}
	var second yaml.Node
	if err := decoder.Decode(&second); !errors.Is(err, io.EOF) {
		if err != nil {
			return Rule{}, syntaxError(err)
		}
		return Rule{}, documentError(second.Line, "exactly one document is allowed")
	}
	if err := refuseYAMLReferences(&document); err != nil {
		return Rule{}, err
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return Rule{}, documentError(document.Line, "the document must be a mapping")
	}
	root := document.Content[0]
	entries, err := mappingEntries(root, "")
	if err != nil {
		return Rule{}, err
	}
	var versionNode, modeNode, networksNode, gatewayNode *yaml.Node
	gatewayLine := 0
	for _, entry := range entries {
		switch entry.key.Value {
		case "version":
			versionNode = entry.value
		case "mode":
			modeNode = entry.value
		case "networks":
			networksNode = entry.value
		case "gateway":
			gatewayNode = entry.value
			gatewayLine = entry.key.Line
		default:
			return Rule{}, documentError(entry.key.Line, "unknown key %q", shorten(entry.key.Value))
		}
	}
	if versionNode == nil {
		return Rule{}, documentError(root.Line, "version 1 is required")
	}
	if versionNode.Kind != yaml.ScalarNode || versionNode.Tag != "!!int" {
		return Rule{}, documentError(versionNode.Line, "version must be a number")
	}
	version, err := strconv.Atoi(versionNode.Value)
	if err != nil {
		return Rule{}, documentError(versionNode.Line, "version must be a number")
	}
	if version != 1 {
		return Rule{}, documentError(versionNode.Line, "version must be 1")
	}
	if modeNode == nil {
		return Rule{}, documentError(root.Line, "mode is required")
	}
	if modeNode.Kind != yaml.ScalarNode || modeNode.Tag != "!!str" && modeNode.Tag != "!!bool" {
		return Rule{}, documentError(modeNode.Line, "mode must be text")
	}
	if modeNode.Value == "true" || modeNode.Value == "false" {
		return Rule{}, documentError(modeNode.Line, "mode must be off, watch or on; true and false are not modes")
	}
	mode := modeNode.Value
	var inputs []NetworkInput
	positions := make([]networkPosition, 0)
	if networksNode != nil {
		if networksNode.Kind != yaml.SequenceNode {
			return Rule{}, documentError(networksNode.Line, "networks must be a list")
		}
		inputs = make([]NetworkInput, 0, len(networksNode.Content))
		for i, node := range networksNode.Content {
			position := networkPosition{name: networkDisplayName(node), line: node.Line, fieldLines: map[string]int{}}
			if node.Kind != yaml.MappingNode {
				return Rule{}, documentError(node.Line, "networks[%d]: the network must be a mapping", i)
			}
			in := NetworkInput{ID: fmt.Sprintf("configured-%d", i), Use: "all"}
			seen := map[string]bool{}
			for pair := 0; pair+1 < len(node.Content); pair += 2 {
				key, value := node.Content[pair], node.Content[pair+1]
				if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
					return Rule{}, documentError(key.Line, "networks[%d]: keys must be text", i)
				}
				if seen[key.Value] {
					return Rule{}, documentError(key.Line, "%sduplicate key %q", networkPrefix(i, position.name), shorten(key.Value))
				}
				seen[key.Value] = true
				position.fieldLines[key.Value] = value.Line
				switch key.Value {
				case "name":
					if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
						return Rule{}, documentError(value.Line, "networks[%d]: name must be text", i)
					}
					in.Name = value.Value
					position.name = value.Value
				case "range":
					if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
						return Rule{}, documentError(value.Line, "%srange must be text", networkPrefix(i, position.name))
					}
					in.Range = value.Value
				case "use":
					if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
						return Rule{}, documentError(value.Line, "%suse must be text", networkPrefix(i, position.name))
					}
					in.Use = value.Value
				default:
					return Rule{}, documentError(key.Line, "%sunknown key %q", networkPrefix(i, position.name), shorten(key.Value))
				}
			}
			if in.Name == "" {
				return Rule{}, documentError(node.Line, "networks[%d]: name is required", i)
			}
			if in.Range == "" {
				return Rule{}, documentError(node.Line, "%srange is required", networkPrefix(i, position.name))
			}
			inputs = append(inputs, in)
			positions = append(positions, position)
		}
	}
	gateway := Gateway{Mode: "off"}
	if gatewayNode != nil {
		gateway, err = parseGatewayDocument(gatewayNode, gatewayLine)
		if err != nil {
			return Rule{}, err
		}
	}
	var rule Rule
	rule, err = Validate(mode, inputs, trusted)
	if err != nil {
		return Rule{}, validateDocumentError(err, modeNode, networksNode, positions)
	}
	rule.Gateway = gateway
	for i := range rule.Networks {
		network := &rule.Networks[i]
		network.ID = network.Range.String() + "/" + network.Use
	}
	return rule, nil
}

func parseGatewayDocument(node *yaml.Node, mappingLine int) (Gateway, error) {
	if node.Kind != yaml.MappingNode {
		return Gateway{}, documentError(node.Line, "gateway must be a mapping")
	}
	entries, err := mappingEntries(node, "")
	if err != nil {
		return Gateway{}, err
	}
	var modeNode *yaml.Node
	fieldLines := map[string]int{}
	var in Gateway
	for _, entry := range entries {
		fieldLines[entry.key.Value] = entry.value.Line
		text := func() (string, error) {
			if entry.value.Kind != yaml.ScalarNode || entry.value.Tag != "!!str" {
				return "", documentError(entry.value.Line, "gateway %s must be text", entry.key.Value)
			}
			return entry.value.Value, nil
		}
		switch entry.key.Value {
		case "mode":
			modeNode = entry.value
			if entry.value.Kind != yaml.ScalarNode || entry.value.Tag != "!!str" && entry.value.Tag != "!!bool" {
				return Gateway{}, documentError(entry.value.Line, "gateway mode must be text")
			}
			if entry.value.Value == "true" || entry.value.Value == "false" {
				return Gateway{}, documentError(entry.value.Line, "gateway mode must be off, watch or on; true and false are not modes")
			}
			in.Mode = entry.value.Value
		case "provider":
			value, err := text()
			if err != nil {
				return Gateway{}, err
			}
			in.Provider = value
		case "team_domain":
			value, err := text()
			if err != nil {
				return Gateway{}, err
			}
			in.TeamDomain = value
		case "audience":
			value, err := text()
			if err != nil {
				return Gateway{}, err
			}
			in.Audience = value
		default:
			return Gateway{}, documentError(entry.key.Line, "unknown key %q", shorten(entry.key.Value))
		}
	}
	if modeNode == nil {
		return Gateway{}, documentError(mappingLine, "gateway mode is required")
	}
	gateway, err := ValidateGateway(in)
	if err != nil {
		var validation ValidationError
		if !errors.As(err, &validation) {
			return Gateway{}, err
		}
		line := mappingLine
		switch validation.Field {
		case "gateway.mode":
			line = modeNode.Line
		case "gateway.provider", "gateway.team_domain", "gateway.audience":
			field := strings.TrimPrefix(validation.Field, "gateway.")
			if fieldLine := fieldLines[field]; fieldLine != 0 {
				line = fieldLine
			}
		}
		return Gateway{}, documentError(line, "%s", validation.Msg)
	}
	return gateway, nil
}

// syntaxError hides the text after an unknown alias's star, which the library
// repeats: it could be a secret when the setting names a wrong file.
func syntaxError(err error) error {
	if strings.Contains(err.Error(), "unknown anchor") {
		return errors.New("aliases are not allowed")
	}
	return err
}

// refuseHiddenLineBreaks refuses the characters that end a line for the YAML
// parser but not in many editors: a network could hide behind one in a comment.
func refuseHiddenLineBreaks(document []byte) error {
	line := 1
	for i, char := range string(document) {
		switch char {
		case '\n':
			line++
		case '\r':
			if i+1 < len(document) && document[i+1] == '\n' {
				continue
			}
			return documentError(line, "only LF or CRLF may end a line")
		case '\u0085', '\u2028', '\u2029':
			return documentError(line, "only LF or CRLF may end a line")
		}
	}
	return nil
}

// yamlEscapes rewrites the two JSON escapes the YAML parser refuses: a pair such
// as \ud83d\ude80 becomes the character it stands for, and \/ a plain slash.
func yamlEscapes(document []byte) []byte {
	out := make([]byte, 0, len(document))
	for i := 0; i < len(document); {
		if document[i] != '\\' {
			out = append(out, document[i])
			i++
			continue
		}
		if joined := utf16.DecodeRune(unicodeEscape(document[i:]), unicodeEscape(document[min(i+6, len(document)):])); joined != utf8.RuneError {
			out = utf8.AppendRune(out, joined)
			i += 12
			continue
		}
		if document[i+1] == '/' {
			out = append(out, '/')
			i += 2
			continue
		}
		// The escaped character goes along, so a second backslash starts nothing.
		out = append(out, document[i], document[i+1])
		i += 2
	}
	return out
}

// unicodeEscape reads a \uXXXX escape at the start of b.
func unicodeEscape(b []byte) rune {
	if len(b) < 6 || b[0] != '\\' || b[1] != 'u' {
		return utf8.RuneError
	}
	code, err := strconv.ParseUint(string(b[2:6]), 16, 16)
	if err != nil {
		return utf8.RuneError
	}
	return rune(code)
}

type mappingEntry struct {
	key, value *yaml.Node
}

func mappingEntries(node *yaml.Node, prefix string) ([]mappingEntry, error) {
	entries := make([]mappingEntry, 0, len(node.Content)/2)
	seen := map[string]bool{}
	for pair := 0; pair+1 < len(node.Content); pair += 2 {
		key, value := node.Content[pair], node.Content[pair+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return nil, documentError(key.Line, "keys must be text")
		}
		if seen[key.Value] {
			return nil, documentError(key.Line, "%sduplicate key %q", prefix, shorten(key.Value))
		}
		seen[key.Value] = true
		entries = append(entries, mappingEntry{key: key, value: value})
	}
	return entries, nil
}

func refuseYAMLReferences(document *yaml.Node) error {
	prefixes := networkPrefixes(document)
	for _, refusal := range []struct {
		match   func(*yaml.Node) bool
		message string
	}{
		{func(n *yaml.Node) bool { return n.Kind == yaml.AliasNode }, "aliases are not allowed"},
		{func(n *yaml.Node) bool { return n.Tag == "!!merge" }, "merge keys are not allowed"},
		{func(n *yaml.Node) bool { return n.Anchor != "" }, "anchors are not allowed"},
		{func(n *yaml.Node) bool { return n.Style&yaml.TaggedStyle != 0 }, "tags are not allowed"},
	} {
		var walk func(*yaml.Node, string) error
		walk = func(n *yaml.Node, prefix string) error {
			if own, ok := prefixes[n]; ok {
				prefix = own
			}
			if refusal.match(n) {
				return documentError(n.Line, "%s%s", prefix, refusal.message)
			}
			for _, child := range n.Content {
				if err := walk(child, prefix); err != nil {
					return err
				}
			}
			return nil
		}
		if err := walk(document, ""); err != nil {
			return err
		}
	}
	return nil
}

// networkPrefixes names the networks of a document that isn't checked yet.
func networkPrefixes(document *yaml.Node) map[*yaml.Node]string {
	prefixes := map[*yaml.Node]string{}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return prefixes
	}
	root := document.Content[0]
	for pair := 0; pair+1 < len(root.Content); pair += 2 {
		if root.Content[pair].Value != "networks" || root.Content[pair+1].Kind != yaml.SequenceNode {
			continue
		}
		for i, network := range root.Content[pair+1].Content {
			prefixes[network] = networkPrefix(i, networkDisplayName(network))
		}
	}
	return prefixes
}

func networkDisplayName(node *yaml.Node) string {
	if node.Kind != yaml.MappingNode {
		return ""
	}
	for pair := 0; pair+1 < len(node.Content); pair += 2 {
		key, value := node.Content[pair], node.Content[pair+1]
		if key.Value == "name" && value.Kind == yaml.ScalarNode && value.Tag == "!!str" {
			return value.Value
		}
	}
	return ""
}

func networkPrefix(index int, name string) string {
	if name == "" {
		return fmt.Sprintf("networks[%d]: ", index)
	}
	return fmt.Sprintf("networks[%d] %q: ", index, shorten(name))
}

// shorten keeps a wrong file's text out of the startup log.
func shorten(text string) string {
	const limit = 40
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func validateDocumentError(err error, modeNode, networksNode *yaml.Node, positions []networkPosition) error {
	var validation ValidationError
	if !errors.As(err, &validation) {
		return err
	}
	if validation.Field == "mode" {
		return documentError(modeNode.Line, "%s", validation.Msg)
	}
	if validation.Field == "networks" {
		return documentError(networksNode.Line, "%s", validation.Msg)
	}
	parts := strings.Split(validation.Field, ".")
	if len(parts) < 2 || parts[0] != "networks" {
		return err
	}
	index, indexErr := strconv.Atoi(parts[1])
	if indexErr != nil || index < 0 || index >= len(positions) {
		return err
	}
	position := positions[index]
	line := position.line
	if len(parts) == 3 {
		if fieldLine := position.fieldLines[parts[2]]; fieldLine != 0 {
			line = fieldLine
		}
	}
	return documentError(line, "%s%s", networkPrefix(index, position.name), validation.Msg)
}

func documentError(line int, format string, args ...any) error {
	if line <= 0 {
		line = 1
	}
	return fmt.Errorf("line %d: %s", line, fmt.Sprintf(format, args...))
}
