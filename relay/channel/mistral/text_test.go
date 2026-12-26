package mistral

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

// clientBodyForTest stores the body as the relay handler does, so a conversion
// reads exactly what the client sent.
func clientBodyForTest(t *testing.T, body string) *gin.Context {
	t.Helper()
	storage, err := common.CreateBodyStorage([]byte(body))
	if err != nil {
		t.Fatalf("create body storage: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set(common.KeyBodyStorage, storage)
	return c
}

// channelTestContextForTest builds the context the channel test in
// controller/channel-test.go builds: a gin test context whose request carries
// no body at all, so the storage the relay records for it holds nothing.
func channelTestContextForTest(t *testing.T) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

// The channel test never writes a request body, yet the relay still records a
// storage for the request. This pins that shape, so a test below that reads an
// empty body keeps testing what the channel test produces.
func TestChannelTestRequestStoresAnEmptyBody(t *testing.T) {
	c := channelTestContextForTest(t)

	storage, err := common.GetBodyStorage(c)
	if err != nil {
		t.Fatalf("get body storage: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	if size := storage.Size(); size != 0 {
		t.Fatalf("stored body size = %d, want 0", size)
	}
}

// conversionForTest runs the conversion on the client body. The typed request
// is left empty: the conversion reads the body, not its fields.
func conversionForTest(t *testing.T, body string) []byte {
	t.Helper()
	encoded, err := requestOpenAI2Mistral(clientBodyForTest(t, body), &dto.GeneralOpenAIRequest{}, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	return encoded
}

func decodedForTest(t *testing.T, encoded []byte) (map[string]json.RawMessage, []map[string]json.RawMessage) {
	t.Helper()
	var body map[string]json.RawMessage
	if err := common.Unmarshal(encoded, &body); err != nil {
		t.Fatalf("unmarshal converted request %s: %v", encoded, err)
	}
	var messages []map[string]json.RawMessage
	if err := common.Unmarshal(body["messages"], &messages); err != nil {
		t.Fatalf("unmarshal converted messages %s: %v", body["messages"], err)
	}
	return body, messages
}

func TestRequestOpenAI2MistralMapsDeveloperRoleToSystem(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"developer","content":"answer briefly"},{"role":"user","content":"hello"}]}`)

	_, messages := decodedForTest(t, encoded)

	wantRoles := []string{"system", "user"}
	if len(messages) != len(wantRoles) {
		t.Fatalf("got %d messages, want %d", len(messages), len(wantRoles))
	}
	for i, want := range wantRoles {
		if got := jsonString(messages[i]["role"]); got != want {
			t.Errorf("message %d role = %q, want %q", i, got, want)
		}
	}
	if got := jsonString(messages[0]["content"]); got != "answer briefly" {
		t.Errorf("developer message text = %q, want %q", got, "answer briefly")
	}
}

func TestRequestOpenAI2MistralKeepsSupportedRoles(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"system","content":"system"},{"role":"user","content":"user"},{"role":"assistant","content":"assistant"},{"role":"tool","content":"tool","tool_call_id":"abc123456"}]}`)

	_, messages := decodedForTest(t, encoded)

	wantRoles := []string{"system", "user", "assistant", "tool"}
	for i, want := range wantRoles {
		if got := jsonString(messages[i]["role"]); got != want {
			t.Errorf("message %d role = %q, want %q", i, got, want)
		}
	}
}

// Mistral rejects a tool result whose content is not a string with 422
// "Input should be a valid string", which is what an empty result becomes when
// it stays an array of content parts.
func TestRequestOpenAI2MistralKeepsToolContentAsString(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[
		{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"bash","arguments":"{}"}}]},
		{"role":"tool","content":"","tool_call_id":"call_1"},
		{"role":"tool","content":"ok","tool_call_id":"call_1"},
		{"role":"tool","content":[],"tool_call_id":"call_1"}
	]}`)

	_, messages := decodedForTest(t, encoded)

	for index := 1; index < len(messages); index++ {
		var text string
		if err := common.Unmarshal(messages[index]["content"], &text); err != nil {
			t.Errorf("message %d content = %s, want a string", index, messages[index]["content"])
		}
	}
	if got := jsonString(messages[2]["content"]); got != "ok" {
		t.Errorf("tool result content = %q, want %q", got, "ok")
	}
	if messages[1]["content"] == nil || messages[3]["content"] == nil {
		t.Errorf("empty tool result content must stay a string, got %s and %s", messages[1]["content"], messages[3]["content"])
	}
	if string(messages[0]["content"]) != "null" {
		t.Errorf("empty assistant content with tool calls = %s, want null", messages[0]["content"])
	}
}

func TestRequestOpenAI2MistralKeepsTextToolResultAsString(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"tool","content":[{"type":"text","text":"line one"}],"tool_call_id":"abc123456"}]}`)

	_, messages := decodedForTest(t, encoded)

	if got := jsonString(messages[0]["content"]); got != "line one" {
		t.Errorf("tool result content = %q, want %q", got, "line one")
	}
}

// The upstream prompt cache is keyed on the request body, so a rewritten tool
// call id must read the same on every call.
func TestRequestOpenAI2MistralRewritesAnInvalidToolCallIdDeterministically(t *testing.T) {
	body := `{"model":"m","messages":[
		{"role":"assistant","content":null,"tool_calls":[{"id":"functions.bash:0","type":"function","function":{"name":"bash","arguments":"{}"}}]},
		{"role":"tool","content":"ok","tool_call_id":"functions.bash:0"}
	]}`

	first := conversionForTest(t, body)
	second := conversionForTest(t, body)
	if !bytes.Equal(first, second) {
		t.Fatalf("two conversions of one body differ:\n%s\n%s", first, second)
	}

	_, messages := decodedForTest(t, first)
	var calls []map[string]json.RawMessage
	if err := common.Unmarshal(messages[0]["tool_calls"], &calls); err != nil {
		t.Fatalf("unmarshal tool calls: %v", err)
	}
	callId := jsonString(calls[0]["id"])
	if !regexp.MustCompile(`^[a-zA-Z0-9]{9}$`).MatchString(callId) {
		t.Errorf("tool call id = %q, want nine alphanumerics", callId)
	}
	if got := jsonString(messages[1]["tool_call_id"]); got != callId {
		t.Errorf("tool_call_id = %q, want the rewritten tool call id %q", got, callId)
	}
}

// The Playground writes the relay group into the body it sends to
// /pg/chat/completions. The distributor reads and consumes it before the adaptor
// runs, so it is no longer needed by the time the request is forwarded, and
// Mistral rejects the whole request with 422 "Extra inputs are not permitted" on
// a member it does not declare.
func TestRequestOpenAI2MistralDropsThePlaygroundGroup(t *testing.T) {
	body := `{"model":"m","group":"deepseek","messages":[{"role":"user","content":"hi"}],"temperature":0.2}`

	encoded := conversionForTest(t, body)

	converted, _ := decodedForTest(t, encoded)
	if _, ok := converted["group"]; ok {
		t.Errorf("converted body still carries group: %s", encoded)
	}
	if _, ok := converted["temperature"]; !ok {
		t.Errorf("converted body dropped temperature: %s", encoded)
	}
}

// The OpenAI "store" member has no Mistral meaning, and a channel that does not
// set disable_store forwards it as the client wrote it. Mistral answers the whole
// request with 422 "Extra inputs are not permitted" on it.
func TestRequestOpenAI2MistralDropsStore(t *testing.T) {
	body := `{"model":"m","store":true,"messages":[{"role":"user","content":"hi"}],"temperature":0.2}`

	encoded := conversionForTest(t, body)

	converted, _ := decodedForTest(t, encoded)
	if _, ok := converted["store"]; ok {
		t.Errorf("converted body still carries store: %s", encoded)
	}
	if _, ok := converted["temperature"]; !ok {
		t.Errorf("converted body dropped temperature: %s", encoded)
	}
}

// The OpenAI end-user identifier is a top-level member Mistral does not declare,
// and a request carrying it is answered with 422 `user: Extra inputs are not
// permitted` before the messages are even read. Only the top level is dropped:
// the "name" member inside a message is a different member, pinned by
// TestRequestOpenAI2MistralDropsTheMessageName.
func TestRequestOpenAI2MistralDropsTheTopLevelUser(t *testing.T) {
	body := `{"model":"m","user":"homeassistant","messages":[
		{"role":"user","content":"hi","name":"homeassistant"}
	],"temperature":0.2,"prompt_cache_key":"a1b2c3"}`

	encoded := conversionForTest(t, body)

	converted, _ := decodedForTest(t, encoded)
	if _, ok := converted["user"]; ok {
		t.Errorf("converted body still carries user: %s", encoded)
	}
	for _, member := range []string{"temperature", "prompt_cache_key", "model"} {
		if _, ok := converted[member]; !ok {
			t.Errorf("converted body dropped %s: %s", member, encoded)
		}
	}
}

// A bridged request is rebuilt from the typed request, so the end-user
// identifier reaches the same body and is dropped there too.
func TestRequestTypedOpenAI2MistralDropsTheTopLevelUser(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Model:    "deepseek-v4-1-flash-1017",
		User:     json.RawMessage(`"homeassistant"`),
		Messages: []dto.Message{{Role: "user", Content: "hi"}},
	}

	encoded, err := requestTypedOpenAI2Mistral(request, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert a typed request: %v", err)
	}

	converted, _ := decodedForTest(t, encoded)
	if _, ok := converted["user"]; ok {
		t.Errorf("converted body still carries user: %s", encoded)
	}
	if _, ok := converted["messages"]; !ok {
		t.Errorf("converted body dropped messages: %s", encoded)
	}
}

// A bridged Responses request is rebuilt from the typed request, and that body is
// rewritten by the same function, so a "store" member the bridge carried is
// dropped there as well. "group" has no typed field at all: it only ever comes
// from the stored client body.
func TestRequestTypedOpenAI2MistralDropsStore(t *testing.T) {
	maxTokens := uint(16)
	request := &dto.GeneralOpenAIRequest{
		Model:     "deepseek-v4-1-flash-1017",
		MaxTokens: &maxTokens,
		Store:     json.RawMessage(`true`),
		Messages:  []dto.Message{{Role: "user", Content: "hi"}},
	}

	encoded, err := requestTypedOpenAI2Mistral(request, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert a typed request: %v", err)
	}

	converted, _ := decodedForTest(t, encoded)
	if _, ok := converted["store"]; ok {
		t.Errorf("converted body still carries store: %s", encoded)
	}
	if _, ok := converted["max_tokens"]; !ok {
		t.Errorf("converted body dropped max_tokens: %s", encoded)
	}
}

// A client field the request struct does not declare, and the value of every
// member the conversion does not rewrite, must reach Mistral as the client sent
// it. JSON objects are read as maps, so the order is not compared here.
func TestRequestOpenAI2MistralForwardsTopLevelMembersUntouched(t *testing.T) {
	body := `{"model":"m","prompt_cache_key":"a1b2c3","messages":[{"role":"user","content":"hi"}],"random_seed":42,"temperature":0.2,"top_k":5,"metadata":{"trace":"abc"},"chat_template_kwargs":{"thinking":true},"max_tokens":16}`

	encoded := conversionForTest(t, body)

	var sent, converted map[string]json.RawMessage
	if err := common.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatalf("unmarshal client body: %v", err)
	}
	if err := common.Unmarshal(encoded, &converted); err != nil {
		t.Fatalf("unmarshal converted body: %v", err)
	}
	if len(converted) != len(sent) {
		t.Fatalf("converted body has %d members, want the client's %d: %s", len(converted), len(sent), encoded)
	}
	for name, want := range sent {
		if name == "messages" {
			continue
		}
		if got, ok := converted[name]; !ok {
			t.Errorf("member %q is missing from the converted body", name)
		} else if !bytes.Equal(got, want) {
			t.Errorf("member %q = %s, want %s", name, got, want)
		}
	}
	for name := range converted {
		if _, ok := sent[name]; !ok {
			t.Errorf("the converted body has a member the client did not send: %q", name)
		}
	}
}

// The relay layer resolves the channel model mapping before the adaptor runs,
// so the request carries the upstream name while the stored body still carries
// the name the client asked for. The body that reaches Mistral must name the
// upstream model, or the upstream rejects it as an unknown model.
func TestRequestOpenAI2MistralSendsTheMappedModel(t *testing.T) {
	c := clientBodyForTest(t, `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	request := &dto.GeneralOpenAIRequest{Model: "deepseek-v4-1-flash-1017"}

	encoded, err := requestOpenAI2Mistral(c, request, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	body, _ := decodedForTest(t, encoded)
	if got := jsonString(body["model"]); got != "deepseek-v4-1-flash-1017" {
		t.Errorf("model = %q, want the mapped upstream model %q", got, "deepseek-v4-1-flash-1017")
	}
}

// A channel test builds its context without a request body, so the stored body
// is empty. The conversion must read the request the caller parsed instead of
// parsing the empty body, which fails with "unexpected end of JSON input" and
// leaves the channel test reporting an unrelated conversion error.
func TestRequestOpenAI2MistralFallsBackToTheParsedRequestWhenTheStoredBodyIsEmpty(t *testing.T) {
	maxTokens := uint(16)
	request := &dto.GeneralOpenAIRequest{
		Model:     "deepseek-v4-1-flash-1017",
		MaxTokens: &maxTokens,
		Messages:  []dto.Message{{Role: "user", Content: "hi"}},
	}

	encoded, err := requestOpenAI2Mistral(channelTestContextForTest(t), request, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert a request whose stored body is empty: %v", err)
	}

	marshalled, err := common.Marshal(request)
	if err != nil {
		t.Fatalf("marshal the parsed request: %v", err)
	}
	want := conversionForTest(t, string(marshalled))
	if !bytes.Equal(encoded, want) {
		t.Errorf("converted body = %s, want the conversion of the parsed request %s", encoded, want)
	}
}

// A request with neither a stored body nor a parsed one is refused by name. An
// empty body must not surface as a JSON parse failure, and a nil request must
// not read as success.
func TestRequestOpenAI2MistralRefusesWithoutAStoredBodyOrAParsedRequest(t *testing.T) {
	_, err := requestOpenAI2Mistral(channelTestContextForTest(t), nil, bodyLedgerUnchanged)

	if err == nil {
		t.Fatalf("convert a request with neither a stored body nor a parsed request: error = nil, want an explicit refusal")
	}
	if strings.Contains(err.Error(), "unexpected end of JSON input") {
		t.Errorf("error = %q, want a refusal that names the missing request rather than a JSON parse failure", err)
	}
	if !strings.Contains(err.Error(), "neither stored nor parsed") {
		t.Errorf("error = %q, want it to name the missing request body", err)
	}
}

// A stored body is what the client sent, so it is forwarded as it stands and
// the parsed request does not replace it: the upstream prompt cache is keyed on
// the request body, and a rebuilt body misses the cache on every call.
func TestRequestOpenAI2MistralForwardsAStoredBodyInsteadOfTheParsedRequest(t *testing.T) {
	body := `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"temperature":0.25,"prompt_cache_key":"a1b2c3"}`
	temperature := 0.9
	request := &dto.GeneralOpenAIRequest{
		Model:       "deepseek-v4-1-flash-1017",
		Temperature: &temperature,
		Messages:    []dto.Message{{Role: "user", Content: "rebuilt"}},
	}

	encoded, err := requestOpenAI2Mistral(clientBodyForTest(t, body), request, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert a request with a stored body: %v", err)
	}

	converted, messages := decodedForTest(t, encoded)
	if got := string(converted["temperature"]); got != "0.25" {
		t.Errorf("temperature = %s, want the client's 0.25", got)
	}
	if got := string(converted["prompt_cache_key"]); got != `"a1b2c3"` {
		t.Errorf("prompt_cache_key = %s, want the client's %q", got, "a1b2c3")
	}
	if got := jsonString(messages[0]["content"]); got != "hi" {
		t.Errorf("message content = %q, want the client's %q", got, "hi")
	}
}

func TestRequestOpenAI2MistralDropsReasoningContent(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"assistant","content":"hi","reasoning_content":"why"}]}`)
	if strings.Contains(string(encoded), "reasoning_content") {
		t.Errorf("converted body still carries reasoning_content: %s", encoded)
	}
}

// Mistral's documentation lists the message-level "name" member on the system,
// user and assistant messages, but its gateway validator does not declare it, so
// a request carrying it is answered with 422 "Extra inputs are not permitted" at
// messages.N.name and the whole call fails. The member is the client's own, and
// nothing else may change: the upstream prompt cache is keyed on the body, so
// every member the conversion does not drop must reach it as the client wrote it.
func TestRequestOpenAI2MistralDropsTheMessageName(t *testing.T) {
	body := `{"model":"m","messages":[
		{"role":"system","content":"be brief","name":"homeassistant"},
		{"role":"user","content":"hi","name":"homeassistant"},
		{"role":"assistant","content":"hello","name":"assistant"}
	]}`

	encoded := conversionForTest(t, body)

	var sentBody map[string]json.RawMessage
	if err := common.Unmarshal([]byte(body), &sentBody); err != nil {
		t.Fatalf("unmarshal client body: %v", err)
	}
	var sent []map[string]json.RawMessage
	if err := common.Unmarshal(sentBody["messages"], &sent); err != nil {
		t.Fatalf("unmarshal client messages: %v", err)
	}
	_, messages := decodedForTest(t, encoded)
	if len(messages) != len(sent) {
		t.Fatalf("converted body has %d messages, want the client's %d: %s", len(messages), len(sent), encoded)
	}
	for index := range messages {
		if _, ok := sent[index]["name"]; !ok {
			t.Fatalf("client message %d carries no name, so this test proves nothing", index)
		}
		if _, ok := messages[index]["name"]; ok {
			t.Errorf("converted message %d still carries name: %s", index, encoded)
		}
		for member, want := range sent[index] {
			if member == "name" {
				continue
			}
			got, ok := messages[index][member]
			if !ok {
				t.Errorf("converted message %d lost the %q member: %s", index, member, encoded)
			} else if !bytes.Equal(got, want) {
				t.Errorf("converted message %d member %q = %s, want the client's %s", index, member, got, want)
			}
		}
		if len(messages[index]) != len(sent[index])-1 {
			t.Errorf("converted message %d has %d members, want the client's %d less name: %s", index, len(messages[index]), len(sent[index]), encoded)
		}
	}
}

// The drop of the message-level "name" must not reach the members that carry a
// tool name: tool_calls[].function.name is the function the assistant called and
// the top-level tools[].function.name is the one the request offers, and Mistral
// refuses a tool call or a declaration whose name is missing.
func TestRequestOpenAI2MistralKeepsTheToolNames(t *testing.T) {
	body := `{"model":"m","messages":[
		{"role":"user","content":"list the files"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"bash","arguments":"{}"}}]},
		{"role":"tool","content":"ok","tool_call_id":"call_1"}
	],"tools":[{"type":"function","function":{"name":"bash","description":"run a command","parameters":{"type":"object"}}}]}`

	encoded := conversionForTest(t, body)

	converted, messages := decodedForTest(t, encoded)
	var calls []map[string]json.RawMessage
	if err := common.Unmarshal(messages[1]["tool_calls"], &calls); err != nil {
		t.Fatalf("unmarshal tool calls: %v", err)
	}
	var callFunction map[string]json.RawMessage
	if err := common.Unmarshal(calls[0]["function"], &callFunction); err != nil {
		t.Fatalf("unmarshal the called function: %v", err)
	}
	if got := jsonString(callFunction["name"]); got != "bash" {
		t.Errorf("tool_calls[0].function.name = %q, want %q", got, "bash")
	}
	if _, ok := messages[0]["name"]; ok {
		t.Errorf("converted message 0 carries a name the client did not send: %s", encoded)
	}
	var tools []map[string]json.RawMessage
	if err := common.Unmarshal(converted["tools"], &tools); err != nil {
		t.Fatalf("unmarshal the tools array: %v", err)
	}
	var declaredFunction map[string]json.RawMessage
	if err := common.Unmarshal(tools[0]["function"], &declaredFunction); err != nil {
		t.Fatalf("unmarshal the declared function: %v", err)
	}
	if got := jsonString(declaredFunction["name"]); got != "bash" {
		t.Errorf("tools[0].function.name = %q, want %q", got, "bash")
	}
}

// decodedMetadataOfTest is the metadata member of a converted body, with whether
// the member is there at all.
func decodedMetadataOfTest(t *testing.T, encoded []byte) (map[string]string, bool) {
	t.Helper()
	body, _ := decodedForTest(t, encoded)
	raw, ok := body["metadata"]
	if !ok {
		return nil, false
	}
	var metadata map[string]string
	if err := common.Unmarshal(raw, &metadata); err != nil {
		t.Fatalf("metadata %s is not a JSON object of strings: %v", raw, err)
	}
	return metadata, true
}

func TestMistralBodyDropsAnInvalidEntrypointFromTheOriginalBody(t *testing.T) {
	ctx := clientBodyForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":{"agent_entrypoint":"bad","trace":"keep"}}`)
	encoded, err := requestOpenAI2Mistral(ctx, &dto.GeneralOpenAIRequest{Model: "m"}, bodyLedgerAPI)
	if err != nil {
		t.Fatal(err)
	}
	metadata := requestMetadata(t, encoded)
	if metadata["agent_entrypoint"] != nil || metadata["trace"] != "keep" {
		t.Errorf("metadata = %v, want only trace", metadata)
	}
}

// Mistral answers 422 to the whole request as soon as one metadata value is not
// a non-empty string, so every value the client sends is rewritten into the form
// the upstream accepts.
func TestRequestOpenAI2MistralCleansTheClientMetadata(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],
		"metadata":{"n":42,"b":true,"o":{"k":"v"},"empty":"","gone":null}}`)

	metadata, ok := decodedMetadataOfTest(t, encoded)
	if !ok {
		t.Fatal("metadata member is missing, want the cleaned client metadata")
	}
	want := map[string]string{"n": "42", "b": "true", "o": `{"k":"v"}`}
	if len(metadata) != len(want) {
		t.Fatalf("metadata = %v, want %v", metadata, want)
	}
	for key, value := range want {
		if metadata[key] != value {
			t.Errorf("metadata[%q] = %q, want %q", key, metadata[key], value)
		}
	}
	for _, key := range []string{"empty", "gone"} {
		if _, ok := metadata[key]; ok {
			t.Errorf("metadata = %v, want the %q member dropped", metadata, key)
		}
	}
}

// A metadata member that holds nothing Mistral accepts is removed rather than
// sent as an empty object, and the member is absent when the client sent none.
func TestRequestOpenAI2MistralDropsAMetadataThatCleansToNothing(t *testing.T) {
	for name, metadata := range map[string]string{
		"null":          `"metadata":null,`,
		"empty object":  `"metadata":{},`,
		"nothing legal": `"metadata":{"a":null,"b":""},`,
		"absent":        ``,
	} {
		t.Run(name, func(t *testing.T) {
			encoded := conversionForTest(t, `{"model":"m",`+metadata+`"messages":[{"role":"user","content":"hi"}]}`)
			if _, ok := decodedMetadataOfTest(t, encoded); ok {
				t.Errorf("converted body %s still carries a metadata member", encoded)
			}
		})
	}
}

// The takeover does not depend on whether the body already carries a metadata
// member: the client's copy is cleaned and the members the conversion was handed
// are written over it. Before the takeover, a body with any metadata skipped the
// parsed request, so the allowance tag never reached the upstream.
func TestRequestOpenAI2MistralTakesOverAMetadataTheBodyAlreadyCarries(t *testing.T) {
	c := clientBodyForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":{"trace":5}}`)
	request := &dto.GeneralOpenAIRequest{
		Metadata: json.RawMessage(`{"call_source":"vibe_code","call_type":"main_call"}`),
	}

	encoded, err := requestOpenAI2Mistral(c, request, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	metadata, ok := decodedMetadataOfTest(t, encoded)
	if !ok {
		t.Fatal("metadata member is missing, want the cleaned client metadata plus the tags")
	}
	want := map[string]string{
		"trace":       "5",
		"call_source": "vibe_code",
		"call_type":   "main_call",
	}
	if len(metadata) != len(want) {
		t.Fatalf("metadata = %v, want %v", metadata, want)
	}
	for key, value := range want {
		if metadata[key] != value {
			t.Errorf("metadata[%q] = %q, want %q", key, metadata[key], value)
		}
	}
}

// A member the conversion was handed wins over the body's copy of it, so the tag
// survives a body that carries a stale one.
func TestRequestOpenAI2MistralWritesTheParsedRequestMetadataOverTheBody(t *testing.T) {
	c := clientBodyForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":{"call_source":"api"}}`)
	request := &dto.GeneralOpenAIRequest{Metadata: json.RawMessage(`{"call_source":"vibe_code"}`)}

	encoded, err := requestOpenAI2Mistral(c, request, bodyLedgerUnchanged)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	metadata, _ := decodedMetadataOfTest(t, encoded)
	if got := metadata["call_source"]; got != "vibe_code" {
		t.Errorf("call_source = %q, want the conversion's %q", got, "vibe_code")
	}
}

// A body read without a parsed request, as a retry of the stored bytes is,
// still has its own dirty metadata cleaned.
func TestRequestOpenAI2MistralCleansTheMetadataWithoutAParsedRequest(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":{"n":1.5}}`)

	metadata, ok := decodedMetadataOfTest(t, encoded)
	if !ok {
		t.Fatal("metadata member is missing, want the cleaned client metadata")
	}
	if got := metadata["n"]; got != "1.5" {
		t.Errorf("n = %q, want %q", got, "1.5")
	}
}

// assertMetadataIsAcceptedByUpstream applies the rule measured on
// api.mistral.ai to a converted body: every metadata value must be a non-empty
// string, and a single value of another type rejects the whole request with 422
// "Input should be a valid string". The tag does not rescue such a request.
func assertMetadataIsAcceptedByUpstream(t *testing.T, encoded []byte) {
	t.Helper()
	body, _ := decodedForTest(t, encoded)
	raw, ok := body["metadata"]
	if !ok {
		return
	}
	var metadata map[string]json.RawMessage
	if err := common.Unmarshal(raw, &metadata); err != nil {
		t.Fatalf("metadata %s is not an object, which the upstream rejects with 422", raw)
	}
	for key, value := range metadata {
		var text string
		if err := common.Unmarshal(value, &text); err != nil || text == "" {
			t.Errorf("metadata[%q] = %s, which the upstream rejects with 422 %q", key, value, "Input should be a valid string")
		}
	}
}

// The request picture is metadata only. Two conversions of the same
// conversation under different session identities must keep the messages
// member byte-identical, so the upstream prompt cache still sees the same
// prompt prefix.
func TestVibeProfileDoesNotChangeTheMessages(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"first"},{"role":"assistant","content":"answer"},{"role":"user","content":"second"}]}`
	convert := func(tokenID int) (messages []byte, metadata map[string]string) {
		c := profileContextForTest(t, body)
		info := &relaycommon.RelayInfo{TokenId: tokenID, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mstrl_profile_key"}}
		request := &dto.GeneralOpenAIRequest{Model: "m"}
		attributed, err := attributedRequest(c, request, info, bodyLedgerVibe)
		if err != nil {
			t.Fatalf("attributedRequest() error: %v", err)
		}
		encoded, err := requestOpenAI2Mistral(c, attributed, bodyLedgerVibe)
		if err != nil {
			t.Fatalf("requestOpenAI2Mistral() error: %v", err)
		}
		members, _ := decodedForTest(t, encoded)
		decoded, ok := decodedMetadataOfTest(t, encoded)
		if !ok {
			t.Fatal("converted body carries no metadata")
		}
		return members["messages"], decoded
	}

	firstMessages, firstMetadata := convert(1)
	secondMessages, secondMetadata := convert(2)

	if !bytes.Equal(firstMessages, secondMessages) {
		t.Errorf("messages changed with the session identity:\n%s\n%s", firstMessages, secondMessages)
	}
	if firstMetadata["session_id"] == secondMetadata["session_id"] {
		t.Error("session_id did not differ between the two callers; the profile was not applied")
	}
}

// A client that always sends OpenAI Chat extensions must still reach Mistral:
// the two members with a Mistral spelling are renamed, and the rest are dropped
// instead of answered with 422.
func TestRequestOpenAI2MistralKeepsOnlyMembersMistralDeclares(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],
		"max_completion_tokens":64,"seed":7,"stream_options":{"include_usage":true},
		"reasoning":{"effort":"low"},"verbosity":"low","logit_bias":{"1":1},
		"modalities":["text"],"audio":{"format":"wav"},"web_search_options":{}}`)

	body, _ := decodedForTest(t, encoded)
	for _, dropped := range []string{"max_completion_tokens", "seed", "stream_options", "reasoning", "verbosity", "logit_bias", "modalities", "audio", "web_search_options"} {
		if _, exists := body[dropped]; exists {
			t.Errorf("body still carries %q, which Mistral answers with 422", dropped)
		}
	}
	assert.Equal(t, "64", string(body["max_tokens"]))
	assert.Equal(t, "7", string(body["random_seed"]))
}

// An explicit Mistral spelling wins over the OpenAI alias.
func TestRequestOpenAI2MistralKeepsAnExplicitMistralSpelling(t *testing.T) {
	encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":64,"max_tokens":128,"seed":7,"random_seed":9}`)
	body, _ := decodedForTest(t, encoded)
	assert.Equal(t, "128", string(body["max_tokens"]))
	assert.Equal(t, "9", string(body["random_seed"]))
}

func TestRequestOpenAI2MistralForwardsOnlyStringMetadataValues(t *testing.T) {
	for name, metadata := range map[string]string{
		"number":         `{"n":42}`,
		"boolean":        `{"b":false}`,
		"object":         `{"o":{"n":1}}`,
		"array":          `{"a":[1,"two"]}`,
		"empty string":   `{"e":""}`,
		"null":           `{"z":null}`,
		"all at once":    `{"n":1,"b":true,"o":{},"a":[],"e":"","z":null}`,
		"with a tag":     `{"call_source":"api","n":1}`,
		"nested objects": `{"o":{"inner":{"deep":true}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			encoded := conversionForTest(t, `{"model":"m","messages":[{"role":"user","content":"hi"}],"metadata":`+metadata+`}`)
			assertMetadataIsAcceptedByUpstream(t, encoded)
		})
	}
}
