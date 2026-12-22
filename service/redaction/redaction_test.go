package redaction

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRequestRedaction(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RestorePII = true
	policy, err := Compile(cfg, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	session, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	const email = "alice@example.invalid"
	const secret = "sk-000000000000000000000000"
	input := []byte(`{"unknown":12345678901234567890,"messages":[{"role":"user","content":"` + email + `"},{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"token\":\"` + secret + `\"}"}}]}]}`)
	out, err := session.RewriteJSON(input, Chat)
	if err != nil || !json.Valid(out) || strings.Contains(string(out), email) || strings.Contains(string(out), secret) || !strings.Contains(string(out), "12345678901234567890") {
		t.Fatal("request rewrite failed")
	}
	var obj struct{ Messages []struct{ Content string } }
	if err := json.Unmarshal(out, &obj); err != nil {
		t.Fatal(err)
	}
	token := obj.Messages[0].Content
	restorer := session.NewRestorer()
	if restorer.Push(token[:7], false) != "" || restorer.Push(token[7:], true) != email {
		t.Fatal("stream restoration failed")
	}
	if session.Counts()["api_keys"] != 1 {
		t.Fatal("credential count mismatch")
	}
}

func TestRequestRedactionGeminiScopes(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.SystemPrompt = true
	policy, err := Compile(cfg, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	session, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"contents":[{"parts":[{"text":"customer@example.invalid"}]},{"role":"model","parts":[{"text":"assistant@example.invalid"}]}],"systemInstruction":{"parts":[{"text":"system@example.invalid"}]}}`)
	out, err := session.RewriteJSON(body, Gemini)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "customer@example.invalid") || strings.Contains(string(out), "system@example.invalid") || !strings.Contains(string(out), "assistant@example.invalid") {
		t.Fatal("Gemini text was rewritten outside the selected scopes")
	}
}

func TestRequestRedactionGeminiBatchScopes(t *testing.T) {
	body := []byte(`{"requests":[
		{"role":"tool","contents":[
			{"parts":[{"text":"implicit@example.invalid"}]},
			{"role":"user","parts":[{"text":"explicit@example.invalid"}]},
			{"role":"model","parts":[{"text":"model@example.invalid"},{"functionCall":{"name":"fixture_call","args":{"nested":{"name":"arg@example.invalid"}}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"fixture_call","response":{"nested":{"id":"result@example.invalid"}}}}]}
		],"systemInstruction":{"parts":[{"text":"system@example.invalid"}]}},
		{"request":{"contents":[{"parts":[{"text":"wrapped@example.invalid"}]}],"system_instruction":{"parts":[{"text":"wrapped-system@example.invalid"}]}}}
	]}`)
	for _, test := range []struct {
		name               string
		user, tool, system bool
	}{
		{"user only", true, false, false},
		{"tool only", false, true, false},
		{"system only", false, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Scopes.UserMessages = test.user
			cfg.Scopes.ToolIO = test.tool
			cfg.Scopes.SystemPrompt = test.system
			policy, err := Compile(cfg, 10, false)
			if err != nil {
				t.Fatal(err)
			}
			session, err := policy.NewSession(nil)
			if err != nil {
				t.Fatal(err)
			}
			out, err := session.RewriteJSON(body, Gemini)
			if err != nil {
				t.Fatal(err)
			}
			for fixture, redact := range map[string]bool{
				"implicit": test.user, "explicit": test.user, "wrapped": test.user,
				"model": false, "arg": test.tool, "result": test.tool,
				"system": test.system, "wrapped-system": test.system,
			} {
				if strings.Contains(string(out), `"`+fixture+`@example.invalid"`) == redact {
					t.Errorf("unexpected redaction for fixture %q (want redacted: %v)", fixture, redact)
				}
			}
			if !strings.Contains(string(out), `"name":"fixture_call"`) {
				t.Error("tool name was not preserved")
			}
		})
	}
}

func TestRequestRedactionRefusesEncodedFetchCredential(t *testing.T) {
	policy, err := Compile(DefaultConfig(), 10, true)
	if err != nil {
		t.Fatal(err)
	}
	session, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = session.RewriteJSON([]byte(`{"url":"https://example.invalid/?value=alice%40example.invalid"}`), Fetch)
	if !errors.Is(err, ErrSensitiveURL) {
		t.Fatalf("expected protected target rejection: %v", err)
	}
}

func TestRequestRedactionNeverRestoresOverlappingCustomMatch(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RestorePII = true
	cfg.CustomRules = []CustomRule{{ID: "custom", Label: "TAG", Pattern: `example\.invalid`}}
	policy, err := Compile(cfg, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	session, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	text, err := session.Redact("alice@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "example.invalid") || session.NewRestorer().Push(text, true) != text {
		t.Fatal("custom match was exposed")
	}
}

func TestRequestRedactionRejectsAmbiguousFields(t *testing.T) {
	policy, err := Compile(DefaultConfig(), 10, false)
	if err != nil {
		t.Fatal(err)
	}
	session, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = session.RewriteJSON([]byte(`{"messages":[{"role":"user","content":"first","Content":"second"}]}`), Chat)
	if !errors.Is(err, ErrInvalidDocument) {
		t.Fatalf("expected refusal of ambiguous fields, got %v", err)
	}
	out, err := session.RewriteJSON([]byte(`{"Messages":[{"Role":"user","Content":"sample@example.invalid"}]}`), Chat)
	if err != nil || strings.Contains(string(out), "sample@example.invalid") || !strings.Contains(string(out), "EMAIL_") {
		t.Fatal("case-insensitive fields were not redacted")
	}
}

func TestRequestRedactionInvalidRuleDoesNotEchoPattern(t *testing.T) {
	cfg := DefaultConfig()
	cfg.CustomRules = []CustomRule{{ID: "custom", Label: "TAG", Pattern: `(?<=PRIVATE)`}}
	_, err := Compile(cfg, 10, true)
	var field *FieldError
	if !errors.As(err, &field) || field.Field != "custom_rules.0.pattern" || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatal("unsafe validation error")
	}
}

func TestRequestRedactionDefaultScopesKeepAssistantAndToolDefinitions(t *testing.T) {
	session := mustRedactionSession(t, DefaultConfig())
	body := []byte(`{"model":"fixture","messages":[
		{"role":"system","content":"system@example.invalid"},
		{"role":"user","content":"user@example.invalid"},
		{"role":"assistant","content":"assistant@example.invalid"}
	],"tools":[{"type":"function","function":{"name":"lookup","description":"contact support@example.invalid","parameters":{"type":"object","properties":{"owner":{"type":"string","description":"owner@example.invalid","enum":["admin@example.invalid"]}},"required":["owner"]}}}]}`)
	out, err := session.RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, keep := range []string{"system@example.invalid", "assistant@example.invalid", "support@example.invalid", "owner@example.invalid", "admin@example.invalid"} {
		if !strings.Contains(text, keep) {
			t.Errorf("default scopes must preserve %q", keep)
		}
	}
	if strings.Contains(text, "user@example.invalid") {
		t.Error("user content must stay redacted by default")
	}
	tools := decodeRedactionFixture(t, out)["tools"].([]any)
	function := tools[0].(map[string]any)["function"].(map[string]any)
	if function["name"] != "lookup" || function["description"] != "contact support@example.invalid" {
		t.Error("default scopes must keep the tool definition intact")
	}
}

func TestRequestRedactionAssistantMessagesScope(t *testing.T) {
	body := []byte(`{"messages":[{"role":"assistant","content":"assistant@example.invalid","tool_calls":[{"function":{"name":"lookup","arguments":"{\"owner\":\"call@example.invalid\"}"}}]}]}`)
	cfg := DefaultConfig()
	cfg.Scopes.AssistantMessages = true
	cfg.Scopes.ToolIO = false
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if strings.Contains(text, "assistant@example.invalid") {
		t.Error("assistant content was not redacted")
	}
	if !strings.Contains(text, "call@example.invalid") || !strings.Contains(text, `"name":"lookup"`) {
		t.Error("assistant tool_calls must stay under the tool_io scope")
	}

	cfg = DefaultConfig()
	cfg.Scopes.AssistantMessages = false
	out, err = mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	text = string(out)
	if !strings.Contains(text, "assistant@example.invalid") {
		t.Error("assistant_messages must stay opt-in")
	}
	if strings.Contains(text, "call@example.invalid") {
		t.Error("tool_io must redact arguments regardless of the assistant scope")
	}
}

func TestRequestRedactionToolDefinitionsScope(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	session := mustRedactionSession(t, cfg)
	body := []byte(`{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"support@example.invalid","description":"contact support@example.invalid","parameters":{"type":"object","properties":{"owner@example.invalid":{"type":"string","description":"owner@example.invalid","enum":["admin@example.invalid"]}},"required":["owner@example.invalid"]}}}]}`)
	out, err := session.RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if strings.Contains(text, "contact support@example.invalid") {
		t.Error("tool description was not redacted")
	}
	for _, keep := range []string{`"support@example.invalid"`, `"owner@example.invalid"`, `"admin@example.invalid"`} {
		if !strings.Contains(text, keep) {
			t.Errorf("tool definition identifier must be preserved: %q", keep)
		}
	}
	function := decodeRedactionFixture(t, out)["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)
	if function["name"] != "support@example.invalid" {
		t.Error("tool name was rewritten")
	}
	parameters := function["parameters"].(map[string]any)
	if !reflect.DeepEqual(parameters["required"], []any{"owner@example.invalid"}) {
		t.Error("required list was rewritten")
	}
	property := parameters["properties"].(map[string]any)["owner@example.invalid"].(map[string]any)
	if strings.Contains(property["description"].(string), "owner@example.invalid") || !reflect.DeepEqual(property["enum"], []any{"admin@example.invalid"}) || property["type"] != "string" {
		t.Error("nested parameter description was not redacted while the schema shape changed")
	}
}

func TestRequestRedactionToolDefinitionNestedDescriptions(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	cases := []struct {
		name   string
		format Format
		body   string
		schema func(t *testing.T, document map[string]any) map[string]any
	}{
		{
			name:   "chat parameters",
			format: Chat,
			body:   `{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup","description":"tool@example.invalid","parameters":{"type":"object","properties":{"owner":{"type":"string","description":"owner@example.invalid","enum":["enum@example.invalid"]}},"required":["owner"]}}}]}`,
			schema: func(t *testing.T, document map[string]any) map[string]any {
				return document["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)
			},
		},
		{
			name:   "claude input_schema",
			format: Claude,
			body:   `{"messages":[{"role":"user","content":"hello"}],"tools":[{"name":"lookup","description":"tool@example.invalid","input_schema":{"type":"object","properties":{"owner":{"type":"string","description":"owner@example.invalid","enum":["enum@example.invalid"]}},"required":["owner"]}}]}`,
			schema: func(t *testing.T, document map[string]any) map[string]any {
				return document["tools"].([]any)[0].(map[string]any)
			},
		},
		{
			name:   "gemini parameters",
			format: Gemini,
			body:   `{"contents":[{"parts":[{"text":"hello"}]}],"tools":[{"functionDeclarations":[{"name":"lookup","description":"tool@example.invalid","parameters":{"type":"object","properties":{"owner":{"type":"string","description":"owner@example.invalid","enum":["enum@example.invalid"]}},"required":["owner"]}}]}]}`,
			schema: func(t *testing.T, document map[string]any) map[string]any {
				return document["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			out, err := mustRedactionSession(t, cfg).RewriteJSON([]byte(test.body), test.format)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(out), "tool@example.invalid") {
				t.Error("tool description was not redacted")
			}
			definition := test.schema(t, decodeRedactionFixture(t, out))
			parameters, _ := definition["parameters"].(map[string]any)
			if parameters == nil {
				parameters = definition["input_schema"].(map[string]any)
			}
			property := parameters["properties"].(map[string]any)["owner"].(map[string]any)
			if strings.Contains(property["description"].(string), "owner@example.invalid") {
				t.Error("nested parameter description was not redacted")
			}
			if property["type"] != "string" || !reflect.DeepEqual(property["enum"], []any{"enum@example.invalid"}) {
				t.Error("nested parameter schema was mutated")
			}
			if !reflect.DeepEqual(parameters["required"], []any{"owner"}) {
				t.Error("required list was mutated")
			}
			if definition["name"] != "lookup" {
				t.Error("tool name was mutated")
			}
		})
	}
}

func TestRequestRedactionToolDefinitionKeepsRoleObjects(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	body := []byte(`{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","role":"assistant","function":{"name":"lookup","description":"contact support@example.invalid","parameters":{"type":"object","properties":{"owner":{"type":"string"}}}}}]}`)
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "contact support@example.invalid") {
		t.Error("a role key inside a tool definition must not re-scope the object")
	}
	function := decodeRedactionFixture(t, out)["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)
	if function["name"] != "lookup" {
		t.Error("tool name was rewritten")
	}
}

func TestRequestRedactionToolDefinitionSchemaContainers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	body := []byte(`{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup","description":"tool@example.invalid","parameters":{"type":"object","properties":{
		"contacts":{"type":"array","description":"contact@example.invalid","items":{"type":"object","description":"list@example.invalid","properties":{"mail":{"type":"string","description":"mailbox@example.invalid","enum":["enum@example.invalid"]}},"required":["mail"]}},
		"owner":{"description":"owner@example.invalid","anyOf":[{"type":"string","description":"any@example.invalid"},{"type":"number"}]}
	},"additionalProperties":{"type":"string","description":"extra@example.invalid"},"$defs":{"contact":{"type":"string","description":"defs@example.invalid"}}}}}]}`)
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, leaked := range []string{"contact@example.invalid", "list@example.invalid", "mailbox@example.invalid", "any@example.invalid", "extra@example.invalid", "defs@example.invalid"} {
		if strings.Contains(text, leaked) {
			t.Errorf("schema container description was not redacted: %q", leaked)
		}
	}
	parameters := decodeRedactionFixture(t, out)["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any)
	properties := parameters["properties"].(map[string]any)
	items := properties["contacts"].(map[string]any)["items"].(map[string]any)
	if items["type"] != "object" || !reflect.DeepEqual(items["required"], []any{"mail"}) {
		t.Error("array item schema shape was mutated")
	}
	if !reflect.DeepEqual(items["properties"].(map[string]any)["mail"].(map[string]any)["enum"], []any{"enum@example.invalid"}) {
		t.Error("array item enum was mutated")
	}
	if additional, ok := parameters["additionalProperties"].(map[string]any); !ok || additional["type"] != "string" || strings.Contains(additional["description"].(string), "extra@example.invalid") {
		t.Error("additionalProperties schema was mutated")
	}
}

func TestRequestRedactionToolDefinitionPropertyNameCollision(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	body := []byte(`{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup","description":"tool@example.invalid","parameters":{"type":"object","properties":{
		"properties":{"type":"string","description":"prop@example.invalid","enum":["enum@example.invalid"],"const":"const@example.invalid","default":"def@example.invalid","examples":["ex@example.invalid"],"pattern":"pat@example.invalid","format":"email@example.invalid"},
		"items":{"type":"string","description":"item@example.invalid","enum":["itemenum@example.invalid"],"const":"itemconst@example.invalid","default":"itemdef@example.invalid","examples":["itemex@example.invalid"],"pattern":"itempat@example.invalid","format":"itemformat@example.invalid"}
	}}}}]}`)
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, redacted := range []string{"prop@example.invalid", "item@example.invalid"} {
		if strings.Contains(text, redacted) {
			t.Errorf("property description was not redacted: %q", redacted)
		}
	}
	properties := decodeRedactionFixture(t, out)["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any)["properties"].(map[string]any)
	for name, fixture := range map[string][2]string{
		"properties": {"enum@example.invalid", "const@example.invalid"},
		"items":      {"itemenum@example.invalid", "itemconst@example.invalid"},
	} {
		property := properties[name].(map[string]any)
		if !reflect.DeepEqual(property["enum"], []any{fixture[0]}) {
			t.Errorf("property named %q lost its enum", name)
		}
		if property["const"] != fixture[1] {
			t.Errorf("property named %q lost its const", name)
		}
		if property["type"] != "string" {
			t.Errorf("property named %q lost its type", name)
		}
		for _, keyword := range []string{"default", "examples", "pattern", "format"} {
			value, present := property[keyword]
			if !present || value == nil {
				t.Errorf("property named %q lost keyword %q", name, keyword)
				continue
			}
			if strings.Contains(encodeRedactionFixture(t, value), "EMAIL_") {
				t.Errorf("property named %q had keyword %q rewritten: %v", name, keyword, value)
			}
		}
	}
}

func TestRequestRedactionToolDefinitionKeepsSensitivePropertyNames(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	body := []byte(`{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup","description":"tool@example.invalid","parameters":{"type":"object","properties":{"a@example.invalid":{"type":"string","description":"owner@example.invalid"}}}}}]}`)
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	properties := decodeRedactionFixture(t, out)["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any)["properties"].(map[string]any)
	property, ok := properties["a@example.invalid"].(map[string]any)
	if !ok {
		t.Fatal("a property name carrying PII must stay verbatim: the schema is a shared contract")
	}
	if strings.Contains(property["description"].(string), "owner@example.invalid") {
		t.Error("the description of a PII-named property was not redacted")
	}
}

func TestRequestRedactionLegacyFunctionsArray(t *testing.T) {
	body := []byte(`{"model":"fixture","messages":[{"role":"user","content":"hello"}],"functions":[{"name":"lookup","description":"contact support@example.invalid","parameters":{"type":"object","properties":{"q":{"type":"string","description":"query owner@example.invalid","enum":["admin@example.invalid"]}},"required":["q"]}}]}`)
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if strings.Contains(text, "support@example.invalid") || strings.Contains(text, "owner@example.invalid") {
		t.Error("legacy functions[] descriptions were not redacted")
	}
	definition := decodeRedactionFixture(t, out)["functions"].([]any)[0].(map[string]any)
	if definition["name"] != "lookup" {
		t.Error("legacy function name was rewritten")
	}
	parameters := definition["parameters"].(map[string]any)
	if !reflect.DeepEqual(parameters["required"], []any{"q"}) {
		t.Error("legacy function required list was rewritten")
	}
	property := parameters["properties"].(map[string]any)["q"].(map[string]any)
	if property["type"] != "string" || !reflect.DeepEqual(property["enum"], []any{"admin@example.invalid"}) {
		t.Error("legacy function parameter schema shape was mutated")
	}
	if !strings.Contains(text, "admin@example.invalid") {
		t.Error("legacy function enum value must be preserved")
	}
}

func TestRequestRedactionLegacyFunctionsArrayDefaultKeepsText(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"hello"}],"functions":[{"name":"lookup","description":"contact support@example.invalid","parameters":{"type":"object","properties":{"q":{"type":"string","description":"query owner@example.invalid"}}}}]}`)
	out, err := mustRedactionSession(t, DefaultConfig()).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"support@example.invalid", "owner@example.invalid"} {
		if !strings.Contains(string(out), keep) {
			t.Errorf("default configuration must preserve %q", keep)
		}
	}
}

func TestRequestRedactionLegacyFunctionsKeyOutsideRoot(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"hello","metadata":{"functions":[{"name":"lookup","description":"nested@example.invalid"}]}}]}`)
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "nested@example.invalid") {
		t.Error("a nested functions key is payload, not a tool definition, and must stay verbatim")
	}
}

func TestRequestRedactionToolDefinitionKitchenSink(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	for _, test := range []struct {
		name   string
		format Format
		body   string
		schema func(t *testing.T, document map[string]any) map[string]any
	}{
		{
			name:   "chat parameters",
			format: Chat,
			body:   `{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{` + kitchenSinkTool("parameters") + `}}]}`,
			schema: kitchenSinkChatSchema("parameters"),
		},
		{
			name:   "chat parametersJsonSchema",
			format: Chat,
			body:   `{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{` + kitchenSinkTool("parametersJsonSchema") + `}}]}`,
			schema: kitchenSinkChatSchema("parametersJsonSchema"),
		},
		{
			name:   "chat parameters_json_schema",
			format: Chat,
			body:   `{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{` + kitchenSinkTool("parameters_json_schema") + `}}]}`,
			schema: kitchenSinkChatSchema("parameters_json_schema"),
		},
		{
			name:   "claude input_schema",
			format: Claude,
			body:   `{"messages":[{"role":"user","content":"hello"}],"tools":[{` + kitchenSinkTool("input_schema") + `}]}`,
			schema: func(t *testing.T, document map[string]any) map[string]any {
				return document["tools"].([]any)[0].(map[string]any)["input_schema"].(map[string]any)
			},
		},
		{
			name:   "gemini parameters",
			format: Gemini,
			body:   `{"contents":[{"parts":[{"text":"hello"}]}],"tools":[{"functionDeclarations":[{` + kitchenSinkTool("parameters") + `}]}]}`,
			schema: func(t *testing.T, document map[string]any) map[string]any {
				return document["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)["parameters"].(map[string]any)
			},
		},
		{
			name:   "gemini parametersJsonSchema",
			format: Gemini,
			body:   `{"contents":[{"parts":[{"text":"hello"}]}],"tools":[{"functionDeclarations":[{` + kitchenSinkTool("parametersJsonSchema") + `}]}]}`,
			schema: func(t *testing.T, document map[string]any) map[string]any {
				return document["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)["parametersJsonSchema"].(map[string]any)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, err := mustRedactionSession(t, cfg).RewriteJSON([]byte(test.body), test.format)
			if err != nil {
				t.Fatal(err)
			}
			structure := test.schema(t, decodeRedactionFixture(t, out))
			encoded := encodeRedactionFixture(t, structure)
			for _, marker := range []string{
				"root@example.invalid", "defs@example.invalid",
				"owner@example.invalid", "items@example.invalid", "mailbox@example.invalid",
				"prefix@example.invalid", "contains@example.invalid", "patternprop@example.invalid",
				"additional@example.invalid", "unevaluated@example.invalid", "propertynames@example.invalid",
				"dependent@example.invalid", "if@example.invalid", "then@example.invalid", "else@example.invalid",
				"not@example.invalid", "anyof@example.invalid", "oneof@example.invalid", "allof@example.invalid",
			} {
				if strings.Contains(encoded, marker) {
					t.Errorf("description was not redacted: %q", marker)
				}
			}
			for _, kept := range []string{
				`"title":"tool-title"`, `"$schema":"https://json-schema.org/draft/2020-12/schema"`,
				`"$id":"https://example.invalid/schema.json"`, `"format":"email@example.invalid"`,
				`"pattern":"pat@example.invalid"`, `"enum":["enum@example.invalid"]`,
				`"const":"const@example.invalid"`, `"default":"def@example.invalid"`,
				`"examples":["ex@example.invalid"]`, `"required":["owner"]`, `"contact":`,
				`"collision@example.invalid"`, `"itemscollision@example.invalid"`,
				`"ifcollision@example.invalid"`, `"desccollision@example.invalid"`,
			} {
				if !strings.Contains(encoded, kept) {
					t.Errorf("contract value was rewritten: %q", kept)
				}
			}
			if redacted := strings.Count(encoded, "EMAIL_"); redacted < 19 {
				t.Errorf("expected at least 19 redacted descriptions, got %d", redacted)
			}
		})
	}
}

func kitchenSinkTool(schemaKey string) string {
	return `"name":"lookup","description":"tool@example.invalid","` + schemaKey + `":` + kitchenSinkSchema()
}

func kitchenSinkChatSchema(schemaKey string) func(t *testing.T, document map[string]any) map[string]any {
	return func(t *testing.T, document map[string]any) map[string]any {
		return document["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)[schemaKey].(map[string]any)
	}
}

func kitchenSinkSchema() string {
	return `{
		"type":"object",
		"title":"tool-title",
		"description":"root@example.invalid",
		"$schema":"https://json-schema.org/draft/2020-12/schema",
		"$id":"https://example.invalid/schema.json",
		"$defs":{"contact":{"type":"string","description":"defs@example.invalid"}},
		"properties":{
			"owner":{"type":"string","format":"email@example.invalid","pattern":"pat@example.invalid","description":"owner@example.invalid","enum":["enum@example.invalid"],"const":"const@example.invalid","default":"def@example.invalid","examples":["ex@example.invalid"]},
			"properties":{"type":"string","enum":["collision@example.invalid"],"const":"collisionconst@example.invalid"},
			"items":{"type":"string","enum":["itemscollision@example.invalid"]},
			"if":{"type":"string","const":"ifcollision@example.invalid"},
			"description":{"type":"string","const":"desccollision@example.invalid"}
		},
		"required":["owner"],
		"items":{"type":"object","description":"items@example.invalid","properties":{"mail":{"type":"string","description":"mailbox@example.invalid"}}},
		"prefixItems":[{"type":"string","description":"prefix@example.invalid"}],
		"contains":{"type":"string","description":"contains@example.invalid"},
		"patternProperties":{"^x":{"type":"string","description":"patternprop@example.invalid"}},
		"additionalProperties":{"type":"string","description":"additional@example.invalid"},
		"unevaluatedProperties":{"type":"string","description":"unevaluated@example.invalid"},
		"propertyNames":{"type":"string","description":"propertynames@example.invalid"},
		"dependentSchemas":{"owner":{"type":"object","description":"dependent@example.invalid"}},
		"if":{"type":"object","description":"if@example.invalid"},
		"then":{"type":"object","description":"then@example.invalid"},
		"else":{"type":"object","description":"else@example.invalid"},
		"not":{"type":"object","description":"not@example.invalid"},
		"anyOf":[{"type":"string","description":"anyof@example.invalid"}],
		"oneOf":[{"type":"string","description":"oneof@example.invalid"}],
		"allOf":[{"type":"string","description":"allof@example.invalid"}]
	}`
}

func TestRequestRedactionToolDefinitionProtectedIdentifiers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scopes.ToolDefinitions = true
	body := []byte(`{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{
		"name":"resolve@example.invalid","description":"tool@example.invalid",
		"parameters":{
			"type":"object",
			"description":"root@example.invalid",
			"properties":{
				"a@example.invalid":{"type":"string","description":"owner@example.invalid"},
				"b@example.invalid":{"type":"string"}
			},
			"dependentRequired":{"a@example.invalid":["b@example.invalid"]},
			"dependencies":{"a@example.invalid":["b@example.invalid"]},
			"discriminator":{"propertyName":"kind@example.invalid","mapping":{"a@example.invalid":"#/components/schemas/ref@example.invalid"}},
			"id":"https://schema@example.invalid/s","$anchor":"anchor@example.invalid","$dynamicRef":"dynamic@example.invalid",
			"if":{"type":"object","description":"if@example.invalid"}
		}
	}}],"toolConfig":{"functionCallingConfig":{"allowedFunctionNames":["resolve@example.invalid"],"description":"config@example.invalid"}}}`)
	out, err := mustRedactionSession(t, cfg).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	document := decodeRedactionFixture(t, out)
	parameters := document["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any)
	encoded := encodeRedactionFixture(t, parameters)
	for _, kept := range []string{
		`"dependentRequired":{"a@example.invalid":["b@example.invalid"]}`,
		`"dependencies":{"a@example.invalid":["b@example.invalid"]}`,
		`"discriminator":{"mapping":{"a@example.invalid":"#/components/schemas/ref@example.invalid"},"propertyName":"kind@example.invalid"}`,
		`"id":"https://schema@example.invalid/s"`,
		`"$anchor":"anchor@example.invalid"`,
		`"$dynamicRef":"dynamic@example.invalid"`,
		`"a@example.invalid":{"description"`,
	} {
		if !strings.Contains(encoded, kept) {
			t.Errorf("identifier value was rewritten: %q", kept)
		}
	}
	for _, redacted := range []string{"root@example.invalid", "owner@example.invalid", "if@example.invalid", "tool@example.invalid"} {
		if strings.Contains(encodeRedactionFixture(t, document), redacted) {
			t.Errorf("sibling description was not redacted: %q", redacted)
		}
	}
	callingConfig := document["toolConfig"].(map[string]any)["functionCallingConfig"].(map[string]any)
	if !reflect.DeepEqual(callingConfig["allowedFunctionNames"], []any{"resolve@example.invalid"}) {
		t.Error("Gemini allowedFunctionNames was rewritten")
	}
	if strings.Contains(callingConfig["description"].(string), "config@example.invalid") {
		t.Error("description next to allowedFunctionNames was not redacted")
	}
	if document["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["name"] != "resolve@example.invalid" {
		t.Error("tool name was rewritten")
	}
}

func TestRequestRedactionGeminiAssistantAndToolDefinitions(t *testing.T) {
	body := []byte(`{"contents":[{"role":"model","parts":[{"text":"model@example.invalid"}]}],"tools":[{"functionDeclarations":[{"name":"fixture_call","description":"call support@example.invalid","parameters":{"type":"object","properties":{"owner":{"type":"string","enum":["enum@example.invalid"]}},"required":["owner"]}}]}]}`)
	session := mustRedactionSession(t, DefaultConfig())
	out, err := session.RewriteJSON(body, Gemini)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.Contains(text, "model@example.invalid") || !strings.Contains(text, "support@example.invalid") {
		t.Fatal("default scopes must not redact assistant or tool definitions")
	}

	cfg := DefaultConfig()
	cfg.Scopes.AssistantMessages = true
	cfg.Scopes.ToolDefinitions = true
	out, err = mustRedactionSession(t, cfg).RewriteJSON(body, Gemini)
	if err != nil {
		t.Fatal(err)
	}
	text = string(out)
	if strings.Contains(text, "model@example.invalid") {
		t.Error("Gemini model text was not redacted")
	}
	if strings.Contains(text, "call support@example.invalid") {
		t.Error("Gemini function declaration description was not redacted")
	}
	declaration := decodeRedactionFixture(t, out)["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)
	if declaration["name"] != "fixture_call" {
		t.Error("Gemini function declaration name was rewritten")
	}
	parameters := declaration["parameters"].(map[string]any)
	if !reflect.DeepEqual(parameters["required"], []any{"owner"}) {
		t.Error("Gemini required list was rewritten")
	}
	if property := parameters["properties"].(map[string]any)["owner"].(map[string]any); property["type"] != "string" || !reflect.DeepEqual(property["enum"], []any{"enum@example.invalid"}) {
		t.Error("Gemini parameter property was rewritten")
	}
}

func TestRequestRedactionRequiresAnyScope(t *testing.T) {
	tests := []struct {
		name    string
		scopes  Scopes
		wantErr bool
	}{
		{name: "user_messages_alone", scopes: Scopes{UserMessages: true}},
		{name: "tool_io_alone", scopes: Scopes{ToolIO: true}},
		{name: "system_prompt_alone", scopes: Scopes{SystemPrompt: true}},
		{name: "assistant_messages_alone", scopes: Scopes{AssistantMessages: true}},
		{name: "tool_definitions_alone", scopes: Scopes{ToolDefinitions: true}},
		{name: "no_scopes", scopes: Scopes{}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Scopes = test.scopes
			_, err := Compile(cfg, 10, false)
			if !test.wantErr {
				if err != nil {
					t.Fatalf("%s alone must be a valid scope: %v", test.name, err)
				}
				return
			}
			var field *FieldError
			if !errors.As(err, &field) || field.Field != "scopes" || field.MessageKey != "redaction.scope_required" {
				t.Fatalf("empty scopes must be rejected: %v", err)
			}
		})
	}
}

func TestRequestRedactionLargeToolConversation(t *testing.T) {
	const email = "tool@example.invalid"
	messages := make([]map[string]any, 0, 40)
	for index := 0; index < 40; index++ {
		content := strings.Repeat("x", 30<<10)
		if index == 0 {
			content = email + " " + content
		}
		messages = append(messages, map[string]any{"role": "tool", "content": content})
	}
	body, err := json.Marshal(map[string]any{"model": "fixture", "messages": messages})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= 256<<10 || len(body) >= MaxBodyBytes {
		t.Fatalf("fixture body = %d bytes, want 256 KiB < body < 8 MiB", len(body))
	}
	out, err := mustRedactionSession(t, DefaultConfig()).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), email) || !strings.Contains(string(out), "EMAIL_") {
		t.Fatal("large tool conversation was not redacted")
	}
}

func TestRequestRedactionLargeSingleElement(t *testing.T) {
	const email = "single@example.invalid"
	body, err := json.Marshal(map[string]any{"model": "fixture", "messages": []map[string]any{
		{"role": "user", "content": email + " " + strings.Repeat("x", 300<<10)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := mustRedactionSession(t, DefaultConfig()).RewriteJSON(body, Chat)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), email) || !strings.Contains(string(out), "EMAIL_") {
		t.Fatal("large single element was not redacted")
	}
}

func TestRequestRedactionRejectsOversizedBody(t *testing.T) {
	_, err := mustRedactionSession(t, DefaultConfig()).RewriteJSON(make([]byte, MaxBodyBytes+1), Chat)
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("expected oversized body rejection, got %v", err)
	}
}

func mustRedactionSession(t *testing.T, cfg Config) *Session {
	t.Helper()
	policy, err := Compile(cfg, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	session, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func encodeRedactionFixture(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func decodeRedactionFixture(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatal(err)
	}
	return document
}

func TestRequestRedactionDropsSafeguardsOnlyWhenBodyChanges(t *testing.T) {
	cfg := DefaultConfig()
	policy, err := Compile(cfg, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	safeguards := `,"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"v":1}}]`
	changed := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"alice@example.invalid"}]` + safeguards + `}`)
	session, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := session.RewriteJSON(changed, Claude)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "safeguards") || strings.Contains(string(out), "alice@example.invalid") {
		t.Fatalf("rewritten Claude body kept the stale safeguards member: %s", out)
	}
	// A body the policy does not touch keeps every member. The text below
	// matches no built-in rule, so the session must return it unchanged. An
	// address would be rewritten by the email rule, which would make this
	// assertion pass for the wrong reason.
	unchanged := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"no secret here"}]` + safeguards + `}`)
	unchangedSession, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := unchangedSession.RewriteJSON(unchanged, Claude)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(kept), "safeguards") {
		var document map[string]any
		_ = json.Unmarshal(kept, &document)
		t.Fatalf("a body the redaction did not change lost its safeguards member: %v", document)
	}
	chat := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"alice@example.invalid"}],"safeguards":[]}`)
	chatSession, err := policy.NewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	chatOut, err := chatSession.RewriteJSON(chat, Chat)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(chatOut), "safeguards") {
		t.Fatalf("only the Claude format drops safeguards: %s", chatOut)
	}
}
