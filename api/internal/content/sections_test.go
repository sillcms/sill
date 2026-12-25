package content

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestSectionSchemas(t *testing.T) {
	img := `{"src":"/media/a.png","alt":"A","width":10,"height":20}`
	text := func(s string) string { return `{"_type":"block","children":[{"_type":"span","text":"` + s + `"}]}` }
	card := `{"title":"T","text":"x","image":` + img + `,"href":"/a/"}`
	cards := func(n int) string { return strings.TrimSuffix(strings.Repeat(card+",", n), ",") }
	column := `{"blocks":[` + text("c") + `]}`
	columns := func(n int) string { return strings.TrimSuffix(strings.Repeat(column+",", n), ",") }
	btn := `{"text":"Go","href":"/go/"}`
	repeat := func(item string, n int) string { return strings.TrimSuffix(strings.Repeat(item+",", n), ",") }
	faqItem := `{"question":"q","answer":[` + text("a") + `]}`
	logo := `{"src":"/media/l.png","alt":"A","width":10,"height":10}`
	tests := []struct {
		name      string
		block     string
		wantPath  string
		wantValid bool
	}{
		// settings and collapsed, shared by every section
		{"all settings", `{"_type":"sectionQuote","quote":"q","collapsed":true,"settings":{"background":"muted","spacing":"large","width":"wide","anchorId":"top-1","hidden":false}}`, "", true},
		{"settings not object", `{"_type":"sectionQuote","quote":"q","settings":[]}`, "body[0].settings", false},
		{"unknown background", `{"_type":"sectionQuote","quote":"q","settings":{"background":"red"}}`, "body[0].settings.background", false},
		{"unknown spacing", `{"_type":"sectionQuote","quote":"q","settings":{"spacing":9}}`, "body[0].settings.spacing", false},
		{"unknown width", `{"_type":"sectionQuote","quote":"q","settings":{"width":"huge"}}`, "body[0].settings.width", false},
		{"anchor with space", `{"_type":"sectionQuote","quote":"q","settings":{"anchorId":"a b"}}`, "body[0].settings.anchorId", false},
		{"anchor too long", `{"_type":"sectionQuote","quote":"q","settings":{"anchorId":"a` + strings.Repeat("b", 64) + `"}}`, "body[0].settings.anchorId", false},
		{"style", `{"_type":"sectionCards","settings":{"style":"tile-grid-2"},"cards":[` + cards(2) + `]}`, "", true},
		{"style at 40", `{"_type":"sectionQuote","quote":"q","settings":{"style":"` + strings.Repeat("a", 40) + `"}}`, "", true},
		{"style too long", `{"_type":"sectionQuote","quote":"q","settings":{"style":"` + strings.Repeat("a", 41) + `"}}`, "body[0].settings.style", false},
		{"style uppercase", `{"_type":"sectionQuote","quote":"q","settings":{"style":"Diagram"}}`, "body[0].settings.style", false},
		{"style empty", `{"_type":"sectionQuote","quote":"q","settings":{"style":""}}`, "body[0].settings.style", false},
		{"style not string", `{"_type":"sectionQuote","quote":"q","settings":{"style":true}}`, "body[0].settings.style", false},
		{"hidden string", `{"_type":"sectionQuote","quote":"q","settings":{"hidden":"yes"}}`, "body[0].settings.hidden", false},
		{"collapsed string", `{"_type":"sectionQuote","quote":"q","collapsed":"no"}`, "body[0].collapsed", false},
		{"label", `{"_type":"sectionCards","label":"Why Sill","cards":[` + cards(2) + `]}`, "", true},
		{"label at limit after trim", `{"_type":"sectionQuote","quote":"q","label":"  ` + strings.Repeat("é", MaxSectionLabel) + `  "}`, "", true},
		{"label too long", `{"_type":"sectionQuote","quote":"q","label":"` + strings.Repeat("a", MaxSectionLabel+1) + `"}`, "body[0].label", false},
		{"label not string", `{"_type":"sectionQuote","quote":"q","label":1}`, "body[0].label", false},

		{"hero", `{"_type":"sectionHero","heading":"Hi","subheading":"s","image":` + img + `,"buttons":[` + btn + `,` + btn + `],"alignment":"center"}`, "", true},
		{"hero no heading", `{"_type":"sectionHero","heading":" "}`, "body[0].heading", false},
		{"hero bad image", `{"_type":"sectionHero","heading":"H","image":{"src":"https://x.test/a.png","alt":"","width":1,"height":1}}`, "body[0].image.src", false},
		{"hero 3 buttons", `{"_type":"sectionHero","heading":"H","buttons":[` + btn + `,` + btn + `,` + btn + `]}`, "body[0].buttons", false},
		{"hero script button", `{"_type":"sectionHero","heading":"H","buttons":[{"text":"x","href":"javascript:x"}]}`, "body[0].buttons[0].href", false},
		{"hero phone button", `{"_type":"sectionHero","heading":"H","buttons":[{"text":"Call us","href":"tel:+15550100"}]}`, "", true},
		{"hero phone button with spaces", `{"_type":"sectionHero","heading":"H","buttons":[{"text":"Call us","href":"tel:+1 555 0100"}]}`, "body[0].buttons[0].href", false},
		{"hero phone number as image", `{"_type":"sectionHero","heading":"H","image":{"src":"tel:+15550100","alt":"","width":1,"height":1}}`, "body[0].image.src", false},
		{"hero alignment", `{"_type":"sectionHero","heading":"H","alignment":"justify"}`, "body[0].alignment", false},
		{"hero unknown version", `{"_type":"sectionHero","schemaVersion":99,"heading":"H","videoLoop":{"src":"/media/v.mp4"}}`, "", true},

		{"columns 2", `{"_type":"sectionColumns","columns":[` + columns(2) + `]}`, "", true},
		{"columns 3 with image", `{"_type":"sectionColumns","columns":[` + columns(2) + `,{"blocks":[{"_type":"image","src":"/media/b.png","alt":"","width":1,"height":1}]}]}`, "", true},
		{"columns empty column", `{"_type":"sectionColumns","columns":[{"blocks":[]},` + column + `]}`, "", true},
		{"columns 1", `{"_type":"sectionColumns","columns":[` + columns(1) + `]}`, "body[0].columns", false},
		{"columns 4", `{"_type":"sectionColumns","columns":[` + columns(4) + `]}`, "body[0].columns", false},
		{"columns no blocks", `{"_type":"sectionColumns","columns":[{},` + column + `]}`, "body[0].columns[0].blocks", false},
		{"columns nested hero", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[{"_type":"sectionHero","heading":"H"}]}]}`, "body[0].columns[1].blocks[0]._type", false},
		{"columns nested columns", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[{"_type":"sectionColumns","columns":[` + columns(2) + `]}]}]}`, "body[0].columns[1].blocks[0]._type", false},
		{"columns bad block", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[{"_type":"image","src":"/x.png"}]}]}`, "body[0].columns[1].blocks[0].src", false},
		{"columns unknown block", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[{"_type":"embedHTML"}]}]}`, "body[0].columns[1].blocks[0]._type", false},
		{"column at block limit", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[` + repeat(text("c"), MaxColumnBlocks) + `]}]}`, "", true},
		{"column over block limit", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[` + repeat(text("c"), MaxColumnBlocks+1) + `]}]}`, "body[0].columns[1].blocks", false},
		{"columns unknown version", `{"_type":"sectionColumns","schemaVersion":99,"gap":"wide","columns":[` + columns(2) + `]}`, "", true},

		{"cards 2", `{"_type":"sectionCards","heading":"h","cards":[` + cards(2) + `]}`, "", true},
		{"cards 6", `{"_type":"sectionCards","cards":[` + cards(6) + `]}`, "", true},
		{"cards 1", `{"_type":"sectionCards","cards":[` + cards(1) + `]}`, "body[0].cards", false},
		{"cards 7", `{"_type":"sectionCards","cards":[` + cards(7) + `]}`, "body[0].cards", false},
		{"card no title", `{"_type":"sectionCards","cards":[` + card + `,{"text":"x"}]}`, "body[0].cards[1].title", false},
		{"card bad href", `{"_type":"sectionCards","cards":[` + card + `,{"title":"t","href":"//evil.test/"}]}`, "body[0].cards[1].href", false},
		{"card bad image", `{"_type":"sectionCards","cards":[` + card + `,{"title":"t","image":"a.png"}]}`, "body[0].cards[1].image", false},
		{"cards phone and mail links", `{"_type":"sectionCards","cards":[{"title":"t","href":"tel:+15550100"},{"title":"t","href":"mailto:ann@example.com"}]}`, "", true},
		{"cards intro, buttons, badge and link label", `{"_type":"sectionCards","intro":"i","buttons":[` + btn + `,` + btn + `],"cards":[{"title":"T","href":"/a/","linkLabel":" ` + strings.Repeat("é", MaxCardLinkLabel) + ` ","badge":" ` + strings.Repeat("é", MaxSectionBadge) + ` "},` + card + `]}`, "", true},
		{"cards intro number", `{"_type":"sectionCards","intro":1,"cards":[` + cards(2) + `]}`, "body[0].intro", false},
		{"cards backslash", `{"_type":"sectionCards","buttons":[{"text":"x","href":"/a\\b/"}],"cards":[{"title":"T","href":"https://example.com/a\\b"},` + card + `]}`, "", true},
		{"cards 3 buttons", `{"_type":"sectionCards","buttons":[` + repeat(btn, 3) + `],"cards":[` + cards(2) + `]}`, "body[0].buttons", false},
		{"cards bad button", `{"_type":"sectionCards","buttons":[{"text":"x","href":"javascript:x"}],"cards":[` + cards(2) + `]}`, "body[0].buttons[0].href", false},
		{"card link label number", `{"_type":"sectionCards","cards":[` + card + `,{"title":"t","linkLabel":1}]}`, "body[0].cards[1].linkLabel", false},
		{"card link label too long", `{"_type":"sectionCards","cards":[` + card + `,{"title":"t","linkLabel":"` + strings.Repeat("x", MaxCardLinkLabel+1) + `"}]}`, "body[0].cards[1].linkLabel", false},
		{"card badge too long", `{"_type":"sectionCards","cards":[` + card + `,{"title":"t","badge":"` + strings.Repeat("x", MaxSectionBadge+1) + `"}]}`, "body[0].cards[1].badge", false},
		{"column item kinds", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[{"_type":"block","listItem":"bullet","itemKind":"check"},{"_type":"block","listItem":"bullet","itemKind":"caveat"}]}]}`, "", true},
		{"column unknown item kind", `{"_type":"sectionColumns","columns":[` + column + `,{"blocks":[{"_type":"block","listItem":"bullet","itemKind":"star"},{"_type":"block","itemKind":7}]}]}`, "", true},
		{"cards unknown version", `{"_type":"sectionCards","schemaVersion":99,"cards":[` + cards(2) + `]}`, "", true},

		{"cta", `{"_type":"sectionCta","heading":"Join","text":"t","button":` + btn + `,"style":"accent"}`, "", true},
		{"cta no button", `{"_type":"sectionCta","heading":"Join"}`, "body[0].button", false},
		{"cta phone button", `{"_type":"sectionCta","heading":"Join","button":{"text":"Call us","href":"tel:+15550100"}}`, "", true},
		{"cta button no text", `{"_type":"sectionCta","heading":"Join","button":{"href":"/a/"}}`, "body[0].button.text", false},
		{"cta style", `{"_type":"sectionCta","heading":"Join","button":` + btn + `,"style":"loud"}`, "body[0].style", false},
		{"cta unknown version", `{"_type":"sectionCta","schemaVersion":99,"heading":"Join","button":` + btn + `}`, "", true},

		{"faq", `{"_type":"sectionFaq","heading":"FAQ","items":[{"question":"Why?","answer":[` + text("Because") + `]}]}`, "", true},
		{"faq empty", `{"_type":"sectionFaq","items":[]}`, "body[0].items", false},
		{"faq no question", `{"_type":"sectionFaq","items":[{"answer":[` + text("a") + `]}]}`, "body[0].items[0].question", false},
		{"faq no answer", `{"_type":"sectionFaq","items":[{"question":"q","answer":[]}]}`, "body[0].items[0].answer", false},
		{"faq image answer", `{"_type":"sectionFaq","items":[{"question":"q","answer":[` + `{"_type":"image","src":"/media/a.png","alt":"","width":1,"height":1}]}]}`, "body[0].items[0].answer[0]", false},
		{"faq bad span", `{"_type":"sectionFaq","items":[{"question":"q","answer":[{"_type":"block","children":[{"text":1}]}]}]}`, "body[0].items[0].answer[0].children[0].text", false},
		{"faq at item limit", `{"_type":"sectionFaq","items":[` + repeat(faqItem, MaxFaqItems) + `]}`, "", true},
		{"faq over item limit", `{"_type":"sectionFaq","items":[` + repeat(faqItem, MaxFaqItems+1) + `]}`, "body[0].items", false},
		{"faq answer at block limit", `{"_type":"sectionFaq","items":[{"question":"q","answer":[` + repeat(text("a"), MaxFaqAnswerBlocks) + `]}]}`, "", true},
		{"faq answer over block limit", `{"_type":"sectionFaq","items":[{"question":"q","answer":[` + repeat(text("a"), MaxFaqAnswerBlocks+1) + `]}]}`, "body[0].items[0].answer", false},
		{"faq intro, buttons and badge", `{"_type":"sectionFaq","intro":"i","buttons":[` + btn + `],"items":[{"question":"q","badge":"New","answer":[` + text("a") + `]}]}`, "", true},
		{"faq intro array", `{"_type":"sectionFaq","intro":[],"items":[` + faqItem + `]}`, "body[0].intro", false},
		{"faq buttons object", `{"_type":"sectionFaq","buttons":{},"items":[` + faqItem + `]}`, "body[0].buttons", false},
		{"faq badge boolean", `{"_type":"sectionFaq","items":[{"question":"q","badge":true,"answer":[` + text("a") + `]}]}`, "body[0].items[0].badge", false},
		{"faq unknown version", `{"_type":"sectionFaq","schemaVersion":99,"items":[{"question":"q","answer":[` + text("a") + `]}]}`, "", true},

		{"quote", `{"_type":"sectionQuote","quote":"Great","name":"Ann","role":"CEO","photo":` + img + `}`, "", true},
		{"quote empty", `{"_type":"sectionQuote","quote":""}`, "body[0].quote", false},
		{"quote role number", `{"_type":"sectionQuote","quote":"q","role":1}`, "body[0].role", false},
		{"quote bad photo", `{"_type":"sectionQuote","quote":"q","photo":{"src":"/media/a.png","alt":"","width":0,"height":1}}`, "body[0].photo.width", false},
		{"quote unknown version", `{"_type":"sectionQuote","schemaVersion":99,"quote":"q"}`, "", true},

		{"logos", `{"_type":"sectionLogos","heading":"Trusted by","logos":[{"src":"/media/l.png","alt":"Acme","width":10,"height":10,"href":"https://acme.test/"}]}`, "", true},
		{"logos empty", `{"_type":"sectionLogos","logos":[]}`, "body[0].logos", false},
		{"logo no alt", `{"_type":"sectionLogos","logos":[{"src":"/media/l.png","width":10,"height":10}]}`, "body[0].logos[0].alt", false},
		{"logo phone link", `{"_type":"sectionLogos","logos":[{"src":"/media/l.png","alt":"A","width":10,"height":10,"href":"tel:+15550100"}]}`, "", true},
		{"logo phone number as image", `{"_type":"sectionLogos","logos":[{"src":"tel:+15550100","alt":"A","width":10,"height":10}]}`, "body[0].logos[0].src", false},
		{"logo bad href", `{"_type":"sectionLogos","logos":[{"src":"/media/l.png","alt":"A","width":10,"height":10,"href":"javascript:x"}]}`, "body[0].logos[0].href", false},
		{"logos at limit", `{"_type":"sectionLogos","logos":[` + repeat(logo, MaxSectionLogos) + `]}`, "", true},
		{"logos over limit", `{"_type":"sectionLogos","logos":[` + repeat(logo, MaxSectionLogos+1) + `]}`, "body[0].logos", false},
		{"logos unknown version", `{"_type":"sectionLogos","schemaVersion":99,"logos":[` + img + `]}`, "", true},

		{"install", `{"_type":"sectionInstall","heading":"Get started","intro":"One step.","commands":[{"label":"Docker","command":"docker compose up"},{"command":"go install ./cmd/sill"}]}`, "", true},
		{"install at limits", `{"_type":"sectionInstall","commands":[` + repeat(`{"command":"`+strings.Repeat("é", MaxInstallCommand)+`"}`, MaxInstallCommands) + `]}`, "", true},
		{"install no commands", `{"_type":"sectionInstall","commands":[]}`, "body[0].commands", false},
		{"install 6 commands", `{"_type":"sectionInstall","commands":[` + repeat(`{"command":"x"}`, MaxInstallCommands+1) + `]}`, "body[0].commands", false},
		{"install 301 characters", `{"_type":"sectionInstall","commands":[{"command":"x"},{"command":"` + strings.Repeat("x", MaxInstallCommand+1) + `"}]}`, "body[0].commands[1].command", false},
		{"install newline", `{"_type":"sectionInstall","commands":[{"command":"a\nb"}]}`, "body[0].commands[0].command", false},
		{"install carriage return", `{"_type":"sectionInstall","commands":[{"command":"a\rb"}]}`, "body[0].commands[0].command", false},
		{"install blank command", `{"_type":"sectionInstall","commands":[{"label":"L","command":" "}]}`, "body[0].commands[0].command", false},
		{"install label number", `{"_type":"sectionInstall","commands":[{"label":1,"command":"x"}]}`, "body[0].commands[0].label", false},
		{"install intro number", `{"_type":"sectionInstall","intro":1,"commands":[{"command":"x"}]}`, "body[0].intro", false},
		{"install unknown version", `{"_type":"sectionInstall","schemaVersion":99,"shell":"bash","commands":[{"command":"x"}]}`, "", true},
		{"comparison", `{"_type":"sectionComparison","heading":"Sill vs others","intro":"i","columns":[{"heading":"Sill","highlighted":true},{"heading":"A"},{"heading":"B","highlighted":false}],"rows":[{"label":"Free","note":"n","cells":[{"value":"yes"},{"value":"no"},{"value":"partial"}]},{"label":"Price","cells":[` + repeat(`{"value":"text","text":"`+strings.Repeat("é", MaxComparisonCellText)+`"}`, 3) + `]}]}`, "", true},
		{"comparison no rows", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[]}`, "", true},
		{"comparison at limits", `{"_type":"sectionComparison","heading":"H","columns":[` + repeat(`{"heading":"C"}`, MaxComparisonColumns) + `],"rows":[` + repeat(`{"label":"L","cells":[`+repeat(`{"value":"yes"}`, MaxComparisonColumns)+`]}`, MaxComparisonRows) + `]}`, "", true},
		{"comparison no heading", `{"_type":"sectionComparison","columns":[{"heading":"A"},{"heading":"B"}]}`, "body[0].heading", false},
		{"comparison 1 column", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"}]}`, "body[0].columns", false},
		{"comparison 7 columns", `{"_type":"sectionComparison","heading":"H","columns":[` + repeat(`{"heading":"C"}`, MaxComparisonColumns+1) + `]}`, "body[0].columns", false},
		{"comparison column no heading", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":""}]}`, "body[0].columns[1].heading", false},
		{"comparison two highlighted", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A","highlighted":true},{"heading":"B","highlighted":true}]}`, "body[0].columns[1].highlighted", false},
		{"comparison 41 rows", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[` + repeat(`{"label":"L","cells":[{"value":"no"},{"value":"no"}]}`, MaxComparisonRows+1) + `]}`, "body[0].rows", false},
		{"comparison row no label", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[{"cells":[{"value":"no"},{"value":"no"}]}]}`, "body[0].rows[0].label", false},
		{"comparison missing cell", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[{"label":"L","cells":[{"value":"no"}]}]}`, "body[0].rows[0].cells", false},
		{"comparison unknown value", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[{"label":"L","cells":[{"value":"no"},{"value":"maybe"}]}]}`, "body[0].rows[0].cells[1].value", false},
		{"comparison text cell blank", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[{"label":"L","cells":[{"value":"text","text":" "},{"value":"no"}]}]}`, "body[0].rows[0].cells[0].text", false},
		{"comparison cell 121 characters", `{"_type":"sectionComparison","heading":"H","columns":[{"heading":"A"},{"heading":"B"}],"rows":[{"label":"L","cells":[{"value":"no"},{"value":"text","text":"` + strings.Repeat("x", MaxComparisonCellText+1) + `"}]}]}`, "body[0].rows[0].cells[1].text", false},
		{"comparison unknown version", `{"_type":"sectionComparison","schemaVersion":99,"heading":"H","sortable":true,"columns":[{"heading":"A"},{"heading":"B"}]}`, "", true},

		// A future section type is unknown, like any other unknown block.
		{"unknown section type", `{"_type":"sectionPricing","plans":[]}`, "body[0]._type", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: json.RawMessage(`[` + tc.block + `]`)}
			err := in.validate()
			if tc.wantValid {
				if err != nil {
					t.Fatalf("error = %v, want valid", err)
				}
				return
			}
			var ve ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("error = %T %v, want ValidationError", err, err)
			}
			var head struct {
				Type string `json:"_type"`
			}
			if err := json.Unmarshal([]byte(tc.block), &head); err != nil {
				t.Fatal(err)
			}
			if ve.Field != "body" || ve.Path != tc.wantPath || ve.BlockType != head.Type {
				t.Fatalf("error field %q path %q type %q, want body %q %q (%s)", ve.Field, ve.Path, ve.BlockType, tc.wantPath, head.Type, ve.Msg)
			}
		})
	}
}

func TestBodyByteLimit(t *testing.T) {
	const head, tail = `[{"_type":"block","children":[],"pad":"`, `"}]`
	body := func(n int) json.RawMessage {
		return json.RawMessage(head + strings.Repeat("x", n-len(head)-len(tail)) + tail)
	}
	input := func(body json.RawMessage) *Input {
		return &Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: body}
	}
	if err := input(body(MaxBodyBytes)).validate(); err != nil {
		t.Fatalf("body of %d bytes: %v, want valid", MaxBodyBytes, err)
	}
	// Spaces PostgreSQL adds to stored JSON do not count.
	spaced := json.RawMessage(strings.ReplaceAll(string(body(MaxBodyBytes)), `,"`, `, "`))
	if err := input(spaced).validate(); err != nil {
		t.Fatalf("body at the limit with spaces between tokens: %v, want valid", err)
	}
	// The size is checked before the JSON is, so neither body is parsed.
	for name, over := range map[string]json.RawMessage{
		"valid": body(MaxBodyBytes + 1), "broken": json.RawMessage(strings.Repeat("[", MaxBodyBytes+1)),
	} {
		var ve ValidationError
		if err := input(over).validate(); !errors.As(err, &ve) || ve.Field != "body" || !strings.Contains(ve.Msg, "2 MiB") {
			t.Fatalf("%s body over the limit: %v, want a body ValidationError naming 2 MiB", name, err)
		}
	}
}

func TestBodyByteLimitCountsNumbersWrittenOut(t *testing.T) {
	for name, number := range map[string]string{
		"many large exponents": strings.Repeat("1e100000,", 30) + "1",
		"small fractions":      strings.Repeat("1e-100000,", 30) + "1",
		"a huge exponent":      "1e99999999999999999999",
	} {
		in := &Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: json.RawMessage(`[{"_type":"block","children":[],"n":[` + number + `]}]`)}
		var ve ValidationError
		if err := in.validate(); !errors.As(err, &ve) || ve.Field != "body" || !strings.Contains(ve.Msg, "2 MiB") {
			t.Errorf("%s: %v, want a body ValidationError naming 2 MiB", name, err)
		}
	}
}

func TestBodyBlockLimit(t *testing.T) {
	block := `{"_type":"divider"}`
	body := func(n int) json.RawMessage {
		return json.RawMessage(`[` + strings.TrimSuffix(strings.Repeat(block+",", n), ",") + `]`)
	}
	at := Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: body(MaxBodyBlocks)}
	if err := at.validate(); err != nil {
		t.Fatalf("body of %d blocks: %v, want valid", MaxBodyBlocks, err)
	}
	over := Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: body(MaxBodyBlocks + 1)}
	var ve ValidationError
	if err := over.validate(); !errors.As(err, &ve) || ve.Field != "body" || !strings.Contains(ve.Msg, fmt.Sprint(MaxBodyBlocks)) {
		t.Fatalf("body of %d blocks: %v, want a body ValidationError naming the limit", MaxBodyBlocks+1, err)
	}
}

// A call to action's single button counts as a block, like a hero's buttons.
func TestBodyNodeLimitCountsCtaButton(t *testing.T) {
	cta := `{"_type":"sectionCta","heading":"Join","button":{"text":"Go","href":"/a/"}}`
	body := func(n int) json.RawMessage {
		return json.RawMessage(`[` + strings.TrimSuffix(strings.Repeat(cta+",", n), ",") + `]`)
	}
	at := Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: body(MaxBodyNodes / 2)}
	if err := at.validate(); err != nil {
		t.Fatalf("%d calls to action: %v, want valid", MaxBodyNodes/2, err)
	}
	over := Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: body(MaxBodyNodes/2 + 1)}
	var ve ValidationError
	if err := over.validate(); !errors.As(err, &ve) || ve.Field != "body" || !strings.Contains(ve.Msg, fmt.Sprint(MaxBodyNodes)) {
		t.Fatalf("%d calls to action: %v, want a body ValidationError naming the limit", MaxBodyNodes/2+1, err)
	}
}

// Blocks inside sections count toward MaxBodyNodes, so a body under the
// top-level limit can still be refused, at the block that passes the total.
func TestBodyNodeLimit(t *testing.T) {
	repeat := func(item string, n int) string { return strings.TrimSuffix(strings.Repeat(item+",", n), ",") }
	column := `{"blocks":[` + repeat(`{"_type":"block","children":[{"_type":"span","text":"c"}]}`, MaxColumnBlocks) + `]}`
	// Each holds 1 + 3*MaxColumnBlocks nodes.
	columns := `{"_type":"sectionColumns","columns":[` + repeat(column, 3) + `]}`
	const sections = 4
	fill := MaxBodyNodes - sections*(1+3*MaxColumnBlocks)
	body := func(dividers int) json.RawMessage {
		return json.RawMessage(`[` + repeat(columns, sections) + `,` + repeat(`{"_type":"divider"}`, dividers) + `]`)
	}
	at := Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: body(fill)}
	if err := at.validate(); err != nil {
		t.Fatalf("body of %d nodes: %v, want valid", MaxBodyNodes, err)
	}
	over := Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: body(fill + 1)}
	var ve ValidationError
	wantPath := fmt.Sprintf("body[%d]", sections+fill)
	if err := over.validate(); !errors.As(err, &ve) || ve.Field != "body" || ve.Path != wantPath || !strings.Contains(ve.Msg, fmt.Sprint(MaxBodyNodes)) {
		t.Fatalf("body of %d nodes: %v (path %q), want a body ValidationError at %s naming the limit", MaxBodyNodes+1, err, ve.Path, wantPath)
	}

	faq := `{"_type":"sectionFaq","items":[` + repeat(`{"question":"q","answer":[`+repeat(`{"_type":"block","children":[{"text":"a"}]}`, MaxFaqAnswerBlocks)+`]}`, MaxFaqItems) + `]}`
	over = Input{Type: "page", Slug: "s", Lang: "en", Title: "T", Body: json.RawMessage(`[` + repeat(faq, 2) + `]`)}
	if err := over.validate(); !errors.As(err, &ve) || ve.Path != "body[1]" || ve.BlockType != "sectionFaq" {
		t.Fatalf("two full FAQ sections: %v (path %q), want a body ValidationError at body[1]", err, ve.Path)
	}
}

// The admin's own test (admin/src/editor/column-blocks.test.tsx) checks that the
// block menu of a column makes exactly these blocks.
func TestColumnAcceptsEveryBlockTheEditorOffers(t *testing.T) {
	raw, err := os.ReadFile("../../../admin/src/pt/fixtures/column-blocks.json")
	if err != nil {
		t.Fatal(err)
	}
	var offered map[string]any
	if err := json.Unmarshal(raw, &offered); err != nil {
		t.Fatal(err)
	}
	if len(offered) == 0 {
		t.Fatal("the fixture holds no blocks")
	}
	for name, block := range offered {
		body := []map[string]any{{"_type": "sectionColumns", "columns": []any{
			map[string]any{"blocks": []any{}},
			map[string]any{"blocks": []any{block}},
			map[string]any{"blocks": []any{}},
		}}}
		if err := validateBody(body); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Every section type counts its own items and none of the fields it keeps
// without defining them.
func TestBlockNodesCountsOnlyTheTypesOwnItems(t *testing.T) {
	all := func() map[string]any {
		two := []any{map[string]any{"blocks": []any{1, 2}, "answer": []any{1, 2, 3}}, map[string]any{}}
		return map[string]any{
			"buttons": two[:1], "cards": two, "logos": []any{1, 2, 3}, "commands": []any{1, 2, 3, 4},
			"rows": []any{1, 2, 3, 4, 5}, "button": map[string]any{}, "columns": two, "items": two,
		}
	}
	for typ, want := range map[string]int{
		"sectionHero": 2, "sectionCards": 4, "sectionCta": 2, "sectionColumns": 3, "sectionFaq": 7,
		"sectionQuote": 1, "sectionLogos": 4, "sectionInstall": 5, "sectionComparison": 6, "block": 1,
	} {
		if got := blockNodes(typ, all()); got != want {
			t.Errorf("blockNodes(%s) = %d, want %d", typ, got, want)
		}
	}
}

func TestIsSection(t *testing.T) {
	for typ, want := range map[string]bool{
		"sectionHero": true, "sectionColumns": true, "sectionCards": true, "sectionCta": true,
		"sectionFaq": true, "sectionQuote": true, "sectionLogos": true, "sectionInstall": true, "sectionComparison": true,
		"block": false, "image": false, "sectionPricing": false, "": false,
	} {
		if got := IsSection(typ); got != want {
			t.Errorf("IsSection(%q) = %v, want %v", typ, got, want)
		}
	}
}

func TestParagraphProgressCountsSections(t *testing.T) {
	var source, translation []any
	if err := json.Unmarshal([]byte(`[
		{"_type":"block","children":[{"text":"Hello"}]},
		{"_type":"sectionCards","cards":[{"title":"One","text":"first"},{"title":"Two"}]},
		{"_type":"sectionFaq","items":[{"question":"Why?","answer":[{"_type":"block","children":[{"text":"Because"}]}]}]},
		{"_type":"divider"}
	]`), &source); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`[
		{"_type":"block","children":[{"text":"Hola"}]},
		{"_type":"sectionCards","cards":[{"title":"Uno","text":"primero"},{"title":"Dos"}]},
		{"_type":"sectionFaq","items":[{"question":"Why?","answer":[{"_type":"block","children":[{"text":"Because"}]}]}]},
		{"_type":"divider"}
	]`), &translation); err != nil {
		t.Fatal(err)
	}
	total, translated := paragraphProgress(source, translation)
	if total != 3 || translated != 2 {
		t.Fatalf("paragraphProgress = %d, %d; want 3, 2 (the untranslated FAQ counts but is not translated)", total, translated)
	}
}

func TestParagraphProgressSeesAltTextButtonsAndIgnoresUnknownFields(t *testing.T) {
	logos := `{"_type":"sectionLogos","logos":[{"src":"/media/a.png","alt":"Acme","width":1,"height":1}]%s}`
	labelled := `{"_type":"sectionQuote","quote":"Q","label":"%s"}`
	hero := `{"_type":"sectionHero","heading":"Hi","buttons":[{"text":"%s","href":"/"}]}`
	for _, tc := range []struct {
		name, source, translation string
		want                      int
	}{
		{"alt text only", fmt.Sprintf(logos, ""), strings.Replace(fmt.Sprintf(logos, ""), "Acme", "Acmé", 1), 1},
		{"button label only", fmt.Sprintf(hero, "Go"), fmt.Sprintf(hero, "Ir"), 1},
		{"section label only", fmt.Sprintf(labelled, "Why"), fmt.Sprintf(labelled, "Por qué"), 1},
		{"unknown field only", fmt.Sprintf(logos, ""), fmt.Sprintf(logos, `,"text":"changed"`), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var source, translation []any
			if err := json.Unmarshal([]byte("["+tc.source+"]"), &source); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte("["+tc.translation+"]"), &translation); err != nil {
				t.Fatal(err)
			}
			if total, got := paragraphProgress(source, translation); total != 1 || got != tc.want {
				t.Errorf("paragraphProgress = %d, %d; want 1, %d", total, got, tc.want)
			}
		})
	}
}

func TestCardsAndFaqSectionText(t *testing.T) {
	for block, want := range map[string]string{
		`{"_type":"sectionCards","heading":"H","intro":"I","cards":[{"badge":"New","title":"T","text":"x","linkLabel":"Read"},{"title":"U"}],"buttons":[{"text":"Go","href":"/"}]}`: "H I New T x Read U Go",
		`{"_type":"sectionFaq","heading":"H","intro":"I","items":[{"question":"Q","badge":"Soon","answer":[{"children":[{"text":"A"}]}]}],"buttons":[{"text":"Go","href":"/"}]}`:    "H I Q Soon A Go",
	} {
		var b map[string]any
		if err := json.Unmarshal([]byte(block), &b); err != nil {
			t.Fatal(err)
		}
		if got := sectionText(b); got != want {
			t.Errorf("sectionText = %q, want %q", got, want)
		}
	}
}

func TestComparisonSectionText(t *testing.T) {
	var b map[string]any
	block := `{"_type":"sectionComparison","heading":"H","intro":"I","columns":[{"heading":"A"},{"heading":"B"}],` +
		`"rows":[{"label":"Price","note":"N","cells":[{"value":"text","text":"Free"},{"value":"yes","text":"ignored"}]},{"label":"Docs","cells":[{"value":"no"},{"value":"partial"}]}]}`
	if err := json.Unmarshal([]byte(block), &b); err != nil {
		t.Fatal(err)
	}
	if got, want := sectionText(b), "H I A B Price Free N Docs"; got != want {
		t.Errorf("sectionText = %q, want %q", got, want)
	}
}
