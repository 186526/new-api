package cachebreak

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func marked() json.RawMessage {
	return json.RawMessage(`{"type":"ephemeral"}`)
}

func textBlock(text string, cacheControl json.RawMessage) dto.ClaudeMediaMessage {
	return dto.ClaudeMediaMessage{Type: "text", Text: &text, CacheControl: cacheControl}
}

func buildTools(request *dto.ClaudeRequest, cacheControls ...json.RawMessage) {
	tools := make([]any, len(cacheControls))
	for index, cacheControl := range cacheControls {
		tools[index] = map[string]any{
			"name":          []string{"tool_a", "tool_b", "tool_c", "tool_d"}[index],
			"input_schema":  map[string]any{"type": "object"},
			"cache_control": cacheControl,
		}
	}
	request.Tools = tools
}

func setSystemMarker(request *dto.ClaudeRequest, index int, value json.RawMessage) {
	blocks := request.ParseSystem()
	blocks[index].CacheControl = value
	request.System = blocks
}

func setMessageMarker(request *dto.ClaudeRequest, messageIndex int, blockIndex int, value json.RawMessage) {
	blocks, _ := request.Messages[messageIndex].ParseContent()
	blocks[blockIndex].CacheControl = value
	request.Messages[messageIndex].Content = blocks
}

func messageMarker(request *dto.ClaudeRequest, messageIndex int, blockIndex int) json.RawMessage {
	encoded, _ := json.Marshal(request.Messages[messageIndex].Content)
	var blocks []map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &blocks)
	return blocks[blockIndex]["cache_control"]
}

func toolMarker(request *dto.ClaudeRequest, index int) json.RawMessage {
	encoded, _ := json.Marshal(request.Tools)
	var tools []json.RawMessage
	_ = json.Unmarshal(encoded, &tools)
	var members map[string]json.RawMessage
	_ = json.Unmarshal(tools[index], &members)
	return members["cache_control"]
}

func sampleRequest() *dto.ClaudeRequest {
	return &dto.ClaudeRequest{
		Model: "claude-sonnet-4-5",
		System: []dto.ClaudeMediaMessage{
			textBlock("first system block", nil),
			textBlock("second system block", nil),
		},
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: []dto.ClaudeMediaMessage{textBlock("hello", nil)}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{textBlock("hi", nil)}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{textBlock("again", nil), textBlock("more", nil)}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{textBlock("newest", nil)}},
			{Role: "user", Content: "plain string turn"},
		},
		Tools: []dto.Tool{
			{Name: "first", InputSchema: json.RawMessage(`{"type":"object"}`)},
			{Name: "second", InputSchema: json.RawMessage(`{"type":"object"}`)},
		},
	}
}

func TestBreaksOfOrderAndNull(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(request *dto.ClaudeRequest)
		want    []string
	}{
		{
			name:    "nothing marked",
			prepare: func(request *dto.ClaudeRequest) {},
			want:    []string{},
		},
		{
			name: "system first then messages then tools",
			prepare: func(request *dto.ClaudeRequest) {
				setSystemMarker(request, 0, marked())
				setMessageMarker(request, 2, 1, marked())
				buildTools(request, nil, marked())
			},
			want: []string{"system[0]", "messages[2].content[1]", "tools[1]"},
		},
		{
			name: "null cache_control counts as unset",
			prepare: func(request *dto.ClaudeRequest) {
				setSystemMarker(request, 1, marked())
				setMessageMarker(request, 0, 0, json.RawMessage(`null`))
				buildTools(request, json.RawMessage(" null "), nil)
			},
			want: []string{"system[1]"},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := sampleRequest()
			testCase.prepare(request)
			assert.Equal(t, testCase.want, BreaksOf(request))
			assert.Equal(t, len(testCase.want), Count(request))
		})
	}
}

func TestStampKeepsExistingMarker(t *testing.T) {
	cases := []struct {
		name      string
		existing  json.RawMessage
		unchanged bool
	}{
		{name: "empty block gains the marker"},
		{name: "existing marker is not overwritten", existing: json.RawMessage(`{"type":"ephemeral","ttl":"1h"}`), unchanged: true},
		{name: "null marker is replaced", existing: json.RawMessage(`null`)},
		{name: "custom marker is kept", existing: json.RawMessage(`{"type":"persistent"}`), unchanged: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			block := &dto.ClaudeMediaMessage{Type: "text", CacheControl: testCase.existing}
			before := append(json.RawMessage(nil), testCase.existing...)
			require.NoError(t, StampText(block))
			if testCase.unchanged {
				assert.Equal(t, before, block.CacheControl)
				return
			}
			assert.JSONEq(t, `{"type":"ephemeral"}`, string(block.CacheControl))
		})
	}
	t.Run("nil block reports an error", func(t *testing.T) {
		assert.Error(t, Stamp(nil))
	})
}

func TestTrimKeepsFirstBreakpoints(t *testing.T) {
	request := &dto.ClaudeRequest{
		Model: "claude-sonnet-4-5",
		System: []dto.ClaudeMediaMessage{
			textBlock("one", marked()),
			textBlock("two", marked()),
		},
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: []dto.ClaudeMediaMessage{textBlock("three", marked())}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{textBlock("four", marked())}},
		},
	}
	buildTools(request, nil, marked())

	removed := Trim(request, 2)
	assert.Equal(t, []string{"messages[0].content[0]", "messages[1].content[0]", "tools[1]"}, removed)
	assert.Equal(t, []string{"system[0]", "system[1]"}, BreaksOf(request))
	assert.Nil(t, messageMarker(request, 0, 0))
	assert.Nil(t, toolMarker(request, 1))
	assert.JSONEq(t, `{"type":"ephemeral"}`, string(request.ParseSystem()[0].CacheControl))
	assert.JSONEq(t, `{"type":"ephemeral"}`, string(request.ParseSystem()[1].CacheControl))
}

func TestTrimDefaultLimit(t *testing.T) {
	request := sampleRequest()
	setSystemMarker(request, 0, marked())
	setSystemMarker(request, 1, marked())
	for index := range request.Messages[:4] {
		setMessageMarker(request, index, 0, marked())
	}
	require.Equal(t, 6, Count(request))
	removed := Trim(request, 0)
	assert.Equal(t, []string{"messages[2].content[0]", "messages[3].content[0]"}, removed)
	assert.Equal(t, DefaultLimit, Count(request))
	assert.JSONEq(t, `{"type":"ephemeral"}`, string(messageMarker(request, 0, 0)))
}

func TestInjectSkipsShortPrefix(t *testing.T) {
	request := sampleRequest()
	assert.Empty(t, Inject(request, 1023, 0, 0))
	assert.Empty(t, BreaksOf(request))

	assert.Empty(t, Inject(request, 500, 600, 0))
	assert.Empty(t, BreaksOf(request))
}

func TestInjectOrder(t *testing.T) {
	request := sampleRequest()
	injected := Inject(request, 4096, 0, 0)
	assert.Equal(t, []string{"system[1]", "tools[1]", "messages[1].content[0]"}, injected)
	assert.Equal(t, []string{"system[1]", "messages[1].content[0]", "tools[1]"}, BreaksOf(request))

	assert.JSONEq(t, `{"type":"ephemeral"}`, string(request.ParseSystem()[1].CacheControl))
	assert.JSONEq(t, `{"type":"ephemeral"}`, string(toolMarker(request, 1)))
	assert.JSONEq(t, `{"type":"ephemeral"}`, string(messageMarker(request, 1, 0)))
}

func TestInjectNeverMarksNewestAssistantTurn(t *testing.T) {
	request := sampleRequest()
	request.Tools = nil
	injected := Inject(request, 4096, 0, 0)
	assert.Equal(t, []string{"system[1]", "messages[1].content[0]"}, injected)

	assert.Nil(t, messageMarker(request, 3, 0))
	assert.NotContains(t, BreaksOf(request), "messages[3].content[0]")
}

func TestInjectRespectsLimitWithClientBreakpoints(t *testing.T) {
	request := sampleRequest()
	setSystemMarker(request, 0, marked())
	setSystemMarker(request, 1, marked())
	for index := range request.Messages[:2] {
		setMessageMarker(request, index, 0, marked())
	}
	require.Equal(t, 4, Count(request))

	injected := Inject(request, 4096, 0, 0)
	assert.Empty(t, injected)
	assert.Equal(t, 4, Count(request))
	assert.Equal(t, []string{"system[0]", "system[1]", "messages[0].content[0]", "messages[1].content[0]"}, BreaksOf(request))
}

func TestInjectReportsNothingWhenClientFillLimit(t *testing.T) {
	request := &dto.ClaudeRequest{
		Model: "claude-sonnet-4-5",
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: []dto.ClaudeMediaMessage{textBlock("one", marked()), textBlock("two", marked())}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{textBlock("three", marked())}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{textBlock("four", marked()), textBlock("five", marked())}},
		},
	}
	before := BreaksOf(request)
	injected := Inject(request, 4096, 0, 0)
	assert.Empty(t, injected)
	assert.Equal(t, before[:DefaultLimit], BreaksOf(request))
}

func TestInjectKeepsStringFields(t *testing.T) {
	request := &dto.ClaudeRequest{
		Model:  "claude-sonnet-4-5",
		System: "you are helpful",
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi"},
			{Role: "user", Content: "again"},
		},
	}
	Inject(request, 4096, 0, 0)
	encoded, err := json.Marshal(request)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"claude-sonnet-4-5","system":"you are helpful","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"again"}]}`, string(encoded))
}

func TestSaveLeavesAnUneditedRequest(t *testing.T) {
	request := sampleRequest()
	encoded, err := json.Marshal(request)
	require.NoError(t, err)
	document := loadDocument(request)
	document.save()
	after, err := json.Marshal(request)
	require.NoError(t, err)
	assert.Equal(t, string(encoded), string(after))
}
