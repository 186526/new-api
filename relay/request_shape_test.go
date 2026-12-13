package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

func TestClassifyRequestShape(t *testing.T) {
	tests := []struct {
		name    string
		facts   RequestShapeFacts
		plan    RequestShapePlan
		reasons []RequestShapeReason
	}{
		{
			name:  "an empty fact set starts from the cheapest plan",
			facts: RequestShapeFacts{},
			plan:  RequestShapeLocalRewrite,
		},
		{
			name:    "model name alone allows a local rewrite",
			facts:   RequestShapeFacts{ModelRewritten: true},
			plan:    RequestShapeLocalRewrite,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonModelRewritten},
		},
		{
			name:    "disabled members alone allow a local rewrite",
			facts:   RequestShapeFacts{DisabledFields: true},
			plan:    RequestShapeLocalRewrite,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonDisabledFields},
		},
		{
			name:    "model name and disabled members together stay local",
			facts:   RequestShapeFacts{ModelRewritten: true, DisabledFields: true},
			plan:    RequestShapeLocalRewrite,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonModelRewritten, relaycommon.ShapeReasonDisabledFields},
		},
		{
			name:    "a bridge forces full conversion",
			facts:   RequestShapeFacts{Bridged: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonProtocolBridge},
		},
		{
			name:    "a cross-protocol chain forces full conversion",
			facts:   RequestShapeFacts{CrossProtocol: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonCrossProtocol},
		},
		{
			name:    "a reasoning intent forces full conversion",
			facts:   RequestShapeFacts{ReasoningIntent: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonReasoningIntent},
		},
		{
			name:    "a parameter override forces full conversion",
			facts:   RequestShapeFacts{ParamOverride: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonParamOverride},
		},
		{
			name:    "an adaptor finalizer forces full conversion",
			facts:   RequestShapeFacts{Finalizer: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonAdaptorFinalizer},
		},
		{
			name:    "preprocessing forces full conversion",
			facts:   RequestShapeFacts{Preprocessed: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonPreprocessed},
		},
		{
			name:    "a server-search round forces full conversion",
			facts:   RequestShapeFacts{ServerSearch: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonServerSearch},
		},
		{
			name:    "stream_options rewriting forces full conversion",
			facts:   RequestShapeFacts{StreamOptions: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonStreamOptions},
		},
		{
			name:    "an inserted system prompt forces full conversion",
			facts:   RequestShapeFacts{SystemPrompt: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonSystemPrompt},
		},
		{
			name:    "converter bytes force full conversion",
			facts:   RequestShapeFacts{AdaptorBytes: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonAdaptorBytes},
		},
		{
			name:  "pass-through wins over every other fact",
			facts: RequestShapeFacts{PassThrough: true, ModelRewritten: true, DisabledFields: true, Bridged: true},
			plan:  RequestShapeFullConversion,
			reasons: []RequestShapeReason{
				relaycommon.ShapeReasonPassThrough,
			},
		},
		{
			name:    "serialization alone stays a local rewrite",
			facts:   RequestShapeFacts{Serialized: true},
			plan:    RequestShapeLocalRewrite,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonSerialized},
		},
		{
			name:    "serialization beside a model rewrite stays local",
			facts:   RequestShapeFacts{Serialized: true, ModelRewritten: true},
			plan:    RequestShapeLocalRewrite,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonModelRewritten, relaycommon.ShapeReasonSerialized},
		},
		{
			name:    "serialization beside a bridge stays a full conversion",
			facts:   RequestShapeFacts{Serialized: true, Bridged: true},
			plan:    RequestShapeFullConversion,
			reasons: []RequestShapeReason{relaycommon.ShapeReasonProtocolBridge, relaycommon.ShapeReasonSerialized},
		},
		{
			name:  "a local rewrite does not add reasons for facts that are absent",
			facts: RequestShapeFacts{ModelRewritten: true, Preprocessed: false, ParamOverride: false},
			plan:  RequestShapeLocalRewrite,
			reasons: []RequestShapeReason{
				relaycommon.ShapeReasonModelRewritten,
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decision := ClassifyRequestShape(test.facts)
			if decision.Plan != test.plan {
				t.Fatalf("plan = %s, want %s (reasons %v)", decision.Plan, test.plan, decision.ReasonList())
			}
			if got := decision.ReasonList(); !sameReasons(got, test.reasons) {
				t.Fatalf("reasons = %v, want %v", got, test.reasons)
			}
		})
	}
}

func sameReasons(got, want []RequestShapeReason) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

// TestClassifyRequestShapeSerializedNeverCheaperThanLocalRewrite sweeps the
// facts it enumerates and pins a one-sided bound on the plan they produce.
// Plans run from the most general to the cheapest, so a value above
// RequestShapeLocalRewrite names a plan cheaper than a local rewrite, and a
// serialized lane builds the body it sends itself, so it must never classify
// below a local rewrite. The bound is one-sided: it catches a plan that is too
// cheap and says nothing about one that is too expensive, which the lane table
// in TestClassifyRequestShape catches. The reflection guard below compares the
// set of bool fields the struct declares against the field pointers the slice
// writes, so a fact added without a matching entry, a duplicate swapped in for
// it, or a fact whose type is not bool fails here. The guard proves the
// enumeration is exact; it does not prove the classifier's logic is right.
func TestClassifyRequestShapeSerializedNeverCheaperThanLocalRewrite(t *testing.T) {
	var facts RequestShapeFacts
	// Serialized stays set in every case; the rest are swept.
	fields := []*bool{
		&facts.PassThrough,
		&facts.Bridged,
		&facts.CrossProtocol,
		&facts.ModelRewritten,
		&facts.ReasoningIntent,
		&facts.ParamOverride,
		&facts.DisabledFields,
		&facts.Finalizer,
		&facts.Preprocessed,
		&facts.ServerSearch,
		&facts.StreamOptions,
		&facts.SystemPrompt,
		&facts.AdaptorBytes,
	}
	// Serialized is the one fact outside the slice, so the slice must name
	// exactly the struct's other bool fields. The guard builds that set from the
	// struct and requires the slice to write it, so a fact declared with another
	// type, added without a matching entry, or swapped for a duplicate fails.
	value := reflect.ValueOf(&facts).Elem()
	structType := value.Type()
	expected := make(map[uintptr]bool, structType.NumField()-1)
	for index := 0; index < structType.NumField(); index++ {
		field := structType.Field(index)
		if field.Type.Kind() != reflect.Bool {
			t.Fatalf("RequestShapeFacts field %s has type %s, the sweep can only express bools", field.Name, field.Type)
		}
		if field.Name == "Serialized" {
			continue
		}
		expected[value.Field(index).Addr().Pointer()] = true
	}
	if len(expected) != len(fields) {
		t.Fatalf("RequestShapeFacts holds %d bool fields besides Serialized, the sweep covers %d", len(expected), len(fields))
	}
	covered := make(map[uintptr]bool, len(fields))
	for _, field := range fields {
		pointer := reflect.ValueOf(field).Pointer()
		if !expected[pointer] {
			t.Fatalf("the sweep names a pointer that is not a non-Serialized bool field of RequestShapeFacts")
		}
		covered[pointer] = true
	}
	if len(covered) != len(expected) {
		t.Fatalf("the sweep names %d entries but covers %d distinct fields", len(fields), len(covered))
	}
	for bits := 0; bits < 1<<len(fields); bits++ {
		facts.Serialized = true
		for index, field := range fields {
			*field = bits&(1<<index) != 0
		}
		decision := ClassifyRequestShape(facts)
		if decision.Plan > RequestShapeLocalRewrite {
			t.Fatalf("facts %+v classified as %s, cheaper than a local rewrite", facts, decision.Plan)
		}
		// Pass-through returns before the serialization fact is recorded; it
		// is the one case where a serialized attempt carries no such reason.
		if !facts.PassThrough && !decision.Has(relaycommon.ShapeReasonSerialized) {
			t.Fatalf("facts %+v lost the serialization reason", facts)
		}
	}
}

func TestResponsesRequestHasDisabledField(t *testing.T) {
	streamOptions := func(includeObfuscation bool) *dto.StreamOptions {
		return &dto.StreamOptions{IncludeObfuscation: includeObfuscation}
	}
	tests := []struct {
		name     string
		request  *dto.OpenAIResponsesRequest
		settings dto.ChannelOtherSettings
		want     bool
	}{
		{
			name:    "a request with no filtered member",
			request: &dto.OpenAIResponsesRequest{Model: "gpt-4o"},
		},
		{
			name:    "service_tier is removed unless allowed",
			request: &dto.OpenAIResponsesRequest{ServiceTier: "auto"},
			want:    true,
		},
		{
			name:     "service_tier is kept when allowed",
			request:  &dto.OpenAIResponsesRequest{ServiceTier: "auto"},
			settings: dto.ChannelOtherSettings{AllowServiceTier: true},
		},
		{
			name:    "store is removed when disabled",
			request: &dto.OpenAIResponsesRequest{Store: []byte("true")},
			settings: dto.ChannelOtherSettings{
				DisableStore: true,
			},
			want: true,
		},
		{
			name:    "store is kept by default",
			request: &dto.OpenAIResponsesRequest{Store: []byte("true")},
		},
		{
			name:    "safety_identifier is removed unless allowed",
			request: &dto.OpenAIResponsesRequest{SafetyIdentifier: []byte(`"user-1"`)},
			want:    true,
		},
		{
			name:     "safety_identifier is kept when allowed",
			request:  &dto.OpenAIResponsesRequest{SafetyIdentifier: []byte(`"user-1"`)},
			settings: dto.ChannelOtherSettings{AllowSafetyIdentifier: true},
		},
		{
			name:    "include_obfuscation is removed unless allowed",
			request: &dto.OpenAIResponsesRequest{StreamOptions: streamOptions(true)},
			want:    true,
		},
		{
			name:     "include_obfuscation is kept when allowed",
			request:  &dto.OpenAIResponsesRequest{StreamOptions: streamOptions(true)},
			settings: dto.ChannelOtherSettings{AllowIncludeObfuscation: true},
		},
		{
			name:    "an explicit false include_obfuscation is not a filtered member",
			request: &dto.OpenAIResponsesRequest{StreamOptions: streamOptions(false)},
		},
		{
			name:    "every filter at once",
			request: &dto.OpenAIResponsesRequest{ServiceTier: "auto", Store: []byte("false"), SafetyIdentifier: []byte(`"x"`), StreamOptions: streamOptions(true)},
			want:    true,
		},
		{
			name:    "a nil request carries nothing",
			request: nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := responsesRequestHasDisabledField(test.request, test.settings); got != test.want {
				t.Fatalf("responsesRequestHasDisabledField = %t, want %t", got, test.want)
			}
		})
	}
}

// preparedResponsesBody prepares one Responses attempt and returns the exact
// bytes it would send plus the shape recorded on the relay info.
func preparedResponsesBody(t *testing.T, body []byte) ([]byte, relaycommon.RequestShape) {
	t.Helper()
	c, req, info := newShapeContext(t, body)
	_, replay, closer, apiErr := PrepareResponsesRequest(c, info, req)
	if apiErr != nil {
		t.Fatalf("prepare: %v", apiErr)
	}
	t.Cleanup(func() {
		_ = closer.Close()
		common.CleanupBodyStorage(c)
	})
	out, err := io.ReadAll(replay)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return out, info.RequestShape
}

// planeResponsesBody is a request whose model is mapped by nothing, whose
// channel filters nothing and whose adaptor returns the typed request: the
// cheapest shape the Responses path can take.
func planeResponsesBody() []byte {
	return []byte(`{"model":"gpt-4o","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"stream":true}`)
}

func TestPrepareResponsesRequestRecordsShapeAndKeepsBytes(t *testing.T) {
	out, shape := preparedResponsesBody(t, planeResponsesBody())
	if shape.Plan != RequestShapeLocalRewrite {
		t.Fatalf("plan = %s (reasons %v), want %s", shape.Plan, shape.ReasonList(), RequestShapeLocalRewrite)
	}
	if !shape.Has(relaycommon.ShapeReasonSerialized) || len(shape.ReasonList()) != 1 {
		t.Fatalf("reasons = %v, want only a serialization", shape.ReasonList())
	}
	// The OpenAI adaptor returns the typed request unchanged, so the body is a
	// re-serialization of the same document. Pin it whole: step 2 changes how
	// the body is built and must keep these bytes.
	const want = `{"model":"gpt-4o","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"stream":true}`
	if string(out) != want {
		t.Fatalf("body = %s, want %s", out, want)
	}
}

func TestPrepareResponsesRequestFacts(t *testing.T) {
	t.Run("a model mapping rewrites only the model name", func(t *testing.T) {
		c, req, info := newShapeContext(t, planeResponsesBody())
		common.SetContextKey(c, "model_mapping", `{"gpt-4o":"gpt-4o-mini"}`)
		_, replay, closer, apiErr := PrepareResponsesRequest(c, info, req)
		if apiErr != nil {
			t.Fatalf("prepare: %v", apiErr)
		}
		defer closer.Close()
		defer common.CleanupBodyStorage(c)
		out, err := io.ReadAll(replay)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if info.RequestShape.Plan != RequestShapeLocalRewrite {
			t.Fatalf("plan = %s, want %s", info.RequestShape.Plan, RequestShapeLocalRewrite)
		}
		if !info.RequestShape.Has(relaycommon.ShapeReasonModelRewritten) {
			t.Fatalf("reasons = %v, want a model rewrite", info.RequestShape.ReasonList())
		}
		const want = `{"model":"gpt-4o-mini","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"stream":true}`
		if string(out) != want {
			t.Fatalf("body = %s, want %s", out, want)
		}
	})

	t.Run("a disabled member makes the shape a local rewrite", func(t *testing.T) {
		body := []byte(`{"model":"gpt-4o","service_tier":"auto","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
		out, shape := preparedResponsesBody(t, body)
		if shape.Plan != RequestShapeLocalRewrite || !shape.Has(relaycommon.ShapeReasonDisabledFields) {
			t.Fatalf("shape = %s %v, want a local rewrite for disabled members", shape.Plan, shape.ReasonList())
		}
		if got := string(out); got == string(body) {
			t.Fatalf("body still carries service_tier: %s", got)
		}
	})

	t.Run("a channel parameter override forces full conversion", func(t *testing.T) {
		c, req, info := newShapeContext(t, planeResponsesBody())
		common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"temperature": 0.2})
		_, _, closer, apiErr := PrepareResponsesRequest(c, info, req)
		if apiErr != nil {
			t.Fatalf("prepare: %v", apiErr)
		}
		defer closer.Close()
		defer common.CleanupBodyStorage(c)
		if info.RequestShape.Plan != RequestShapeFullConversion || !info.RequestShape.Has(relaycommon.ShapeReasonParamOverride) {
			t.Fatalf("shape = %s %v, want a parameter override", info.RequestShape.Plan, info.RequestShape.ReasonList())
		}
	})
}

func TestPrepareResponsesRequestRetryIsolation(t *testing.T) {
	c, req, info := newShapeContext(t, planeResponsesBody())
	original := *req

	first, err := io.ReadAll(mustPrepare(t, c, info, req))
	if err != nil {
		t.Fatalf("read first body: %v", err)
	}
	second, err := io.ReadAll(mustPrepare(t, c, info, req))
	if err != nil {
		t.Fatalf("read second body: %v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("a retry sent different bytes:\nfirst  = %s\nsecond = %s", first, second)
	}
	if req.Model != original.Model {
		t.Fatalf("the handler request model changed from %q to %q", original.Model, req.Model)
	}
	if len(req.Input) != len(original.Input) || string(req.Input) != string(original.Input) {
		t.Fatalf("the handler request input changed across attempts")
	}
}

func mustPrepare(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest) io.Reader {
	t.Helper()
	_, replay, closer, apiErr := PrepareResponsesRequest(c, info, req)
	if apiErr != nil {
		t.Fatalf("prepare: %v", apiErr)
	}
	t.Cleanup(func() { _ = closer.Close() })
	return replay
}

func TestPrepareResponsesRequestLargeBodyHash(t *testing.T) {
	body := responsesShapeBody(1 << 20)
	out, shape := preparedResponsesBody(t, body)
	if shape.Plan != RequestShapeLocalRewrite || !shape.Has(relaycommon.ShapeReasonSerialized) {
		t.Fatalf("shape = %s %v, want a serialized local rewrite", shape.Plan, shape.ReasonList())
	}
	sum := sha256.Sum256(out)
	// The adaptor returns the typed request, which serializes to the same
	// document; the digest pins the multimegabyte re-serialization so the
	// shortcut's byte identity stays proven for a body this size.
	const want = "b9da221050aae0e96bb7474bdf181314d46a370704380cf0af32532d4e78bf30"
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("body digest = %s, want %s", got, want)
	}
}

// chatShapeContext is the context and relay info a Chat Completions request
// reaches TextHelper with on an OpenAI channel.
func chatShapeContext(t *testing.T, body []byte, settings dto.ChannelSettings) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.openai.com")
	var request dto.GeneralOpenAIRequest
	if err := common.Unmarshal(body, &request); err != nil {
		t.Fatalf("unmarshal chat request: %v", err)
	}
	info := relaycommon.GenRelayInfoOpenAI(c, &request)
	info.InitChannelMeta(c)
	info.ChannelMeta.ChannelSetting = settings
	return c, info
}

// A plain Chat request that nothing rewrites is still serialized into the body
// it sends, so it is recorded as a local rewrite whose only reason is the
// serialization, and the body it builds is the client's own document. The
// adapter is the real OpenAI one, so the check covers the adaptor's own fast
// path.
func TestTextRoundBodyRecordsShape(t *testing.T) {
	const body = `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stream":false}`
	t.Run("a serialized request is a local rewrite", func(t *testing.T) {
		c, info := chatShapeContext(t, []byte(body), dto.ChannelSettings{})
		round := textRound{adaptor: GetAdaptor(info.ApiType)}
		reader, closer, apiErr := round.body(c, info, info.Request.(*dto.GeneralOpenAIRequest))
		if apiErr != nil {
			t.Fatalf("body: %v", apiErr)
		}
		defer closer.Close()
		sent, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if info.RequestShape.Plan != RequestShapeLocalRewrite {
			t.Fatalf("plan = %s (reasons %v), want %s", info.RequestShape.Plan, info.RequestShape.ReasonList(), RequestShapeLocalRewrite)
		}
		if !info.RequestShape.Has(relaycommon.ShapeReasonSerialized) {
			t.Fatalf("reasons = %v, want a serialization", info.RequestShape.ReasonList())
		}
		// Key order follows the DTO, not the client, so only the document is
		// pinned here; the plan says the round rewrites nothing else.
		const want = `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stream":false}`
		if string(sent) != want {
			t.Fatalf("body = %s, want %s", sent, want)
		}
	})

	t.Run("dropping stream_options is a rewrite of its own", func(t *testing.T) {
		// A non-streaming request loses stream_options in TextHelper before the
		// round builds the body, which no other fact covers. Drive the real
		// resolution so the fact comes from the code the handler runs.
		c, info := chatShapeContext(t, []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stream":false,"stream_options":{"include_usage":true}}`), dto.ChannelSettings{})
		request := info.Request.(*dto.GeneralOpenAIRequest)
		includeUsage, streamOptionsRewritten := resolveStreamOptions(request, info)
		if !streamOptionsRewritten || !includeUsage {
			t.Fatalf("resolveStreamOptions = (%t, %t), want (true, true)", includeUsage, streamOptionsRewritten)
		}
		round := textRound{adaptor: GetAdaptor(info.ApiType), streamOptionsRewritten: streamOptionsRewritten}
		reader, closer, apiErr := round.body(c, info, request)
		if apiErr != nil {
			t.Fatalf("body: %v", apiErr)
		}
		defer closer.Close()
		if _, err := io.ReadAll(reader); err != nil {
			t.Fatalf("read body: %v", err)
		}
		if !info.RequestShape.Has(relaycommon.ShapeReasonStreamOptions) {
			t.Fatalf("reasons = %v, want a stream_options rewrite", info.RequestShape.ReasonList())
		}
		if info.RequestShape.Plan != RequestShapeFullConversion {
			t.Fatalf("plan = %s, want %s", info.RequestShape.Plan, RequestShapeFullConversion)
		}
	})

	t.Run("an inserted system prompt is a rewrite of its own", func(t *testing.T) {
		c, info := chatShapeContext(t, []byte(body), dto.ChannelSettings{SystemPrompt: "be brief"})
		round := textRound{adaptor: GetAdaptor(info.ApiType)}
		reader, closer, apiErr := round.body(c, info, info.Request.(*dto.GeneralOpenAIRequest))
		if apiErr != nil {
			t.Fatalf("body: %v", apiErr)
		}
		defer closer.Close()
		sent, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if !info.RequestShape.Has(relaycommon.ShapeReasonSystemPrompt) {
			t.Fatalf("reasons = %v, want a system prompt insertion", info.RequestShape.ReasonList())
		}
		if !strings.Contains(string(sent), "be brief") {
			t.Fatalf("body does not carry the inserted system prompt: %s", sent)
		}
	})

	t.Run("a disabled member is recorded on the chat path too", func(t *testing.T) {
		c, info := chatShapeContext(t, []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"service_tier":"auto"}`), dto.ChannelSettings{})
		round := textRound{adaptor: GetAdaptor(info.ApiType)}
		reader, closer, apiErr := round.body(c, info, info.Request.(*dto.GeneralOpenAIRequest))
		if apiErr != nil {
			t.Fatalf("body: %v", apiErr)
		}
		defer closer.Close()
		sent, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if !info.RequestShape.Has(relaycommon.ShapeReasonDisabledFields) {
			t.Fatalf("reasons = %v, want a disabled member", info.RequestShape.ReasonList())
		}
		if strings.Contains(string(sent), "service_tier") {
			t.Fatalf("body still carries service_tier: %s", sent)
		}
	})
}

func TestChatRequestHasDisabledField(t *testing.T) {
	tests := []struct {
		name     string
		request  string
		settings dto.ChannelOtherSettings
		want     bool
	}{
		{name: "a plain request", request: `{"model":"gpt-4o"}`},
		{name: "service_tier is removed unless allowed", request: `{"service_tier":"auto"}`, want: true},
		{name: "service_tier is kept when allowed", request: `{"service_tier":"auto"}`, settings: dto.ChannelOtherSettings{AllowServiceTier: true}},
		{name: "store is kept by default", request: `{"store":true}`},
		{name: "store is removed when disabled", request: `{"store":true}`, settings: dto.ChannelOtherSettings{DisableStore: true}, want: true},
		{name: "safety_identifier is removed unless allowed", request: `{"safety_identifier":"u1"}`, want: true},
		{name: "include_obfuscation is removed unless allowed", request: `{"stream_options":{"include_obfuscation":true}}`, want: true},
		{name: "include_obfuscation is kept when allowed", request: `{"stream_options":{"include_obfuscation":true}}`, settings: dto.ChannelOtherSettings{AllowIncludeObfuscation: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var request dto.GeneralOpenAIRequest
			if err := common.Unmarshal([]byte(test.request), &request); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if got := chatRequestHasDisabledField(&request, test.settings); got != test.want {
				t.Fatalf("chatRequestHasDisabledField = %t, want %t", got, test.want)
			}
		})
	}
}

// TestResolveStreamOptions covers the three outcomes TextHelper can take on
// the optional member, driving the same function the handler calls.
func TestResolveStreamOptions(t *testing.T) {
	previous := constant.ForceStreamOption
	t.Cleanup(func() { constant.ForceStreamOption = previous })

	stream := true
	includeUsageOn := func() *dto.GeneralOpenAIRequest {
		return &dto.GeneralOpenAIRequest{Stream: &stream, StreamOptions: &dto.StreamOptions{IncludeUsage: true}}
	}
	infoWith := func(support bool) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{SupportStreamOptions: support}}
	}

	t.Run("a channel that rejects stream_options loses them", func(t *testing.T) {
		request := includeUsageOn()
		includeUsage, rewritten := resolveStreamOptions(request, infoWith(false))
		if request.StreamOptions != nil {
			t.Fatalf("stream_options = %+v, want nil", request.StreamOptions)
		}
		if includeUsage != true || rewritten != true {
			t.Fatalf("resolveStreamOptions = (%t, %t), want (true, true)", includeUsage, rewritten)
		}
	})

	t.Run("the configured default inserts stream_options", func(t *testing.T) {
		constant.ForceStreamOption = true
		request := &dto.GeneralOpenAIRequest{Stream: &stream}
		includeUsage, rewritten := resolveStreamOptions(request, infoWith(true))
		if request.StreamOptions == nil || !request.StreamOptions.IncludeUsage {
			t.Fatalf("stream_options = %+v, want include_usage", request.StreamOptions)
		}
		if includeUsage != true || rewritten != true {
			t.Fatalf("resolveStreamOptions = (%t, %t), want (true, true)", includeUsage, rewritten)
		}
	})

	t.Run("an allowed member the default agrees with is not a rewrite", func(t *testing.T) {
		constant.ForceStreamOption = false
		request := includeUsageOn()
		includeUsage, rewritten := resolveStreamOptions(request, infoWith(true))
		if request.StreamOptions == nil || !request.StreamOptions.IncludeUsage {
			t.Fatalf("stream_options = %+v, want the client's value", request.StreamOptions)
		}
		if includeUsage != true || rewritten != false {
			t.Fatalf("resolveStreamOptions = (%t, %t), want (true, false)", includeUsage, rewritten)
		}
	})

	// The forced default rebuilds stream_options as {include_usage:true}, so a
	// client-only include_obfuscation is dropped. The rewrite must be noticed:
	// nothing else in the facts records it.
	t.Run("the forced default dropping another member is a rewrite", func(t *testing.T) {
		constant.ForceStreamOption = true
		request := &dto.GeneralOpenAIRequest{Stream: &stream, StreamOptions: &dto.StreamOptions{IncludeUsage: true, IncludeObfuscation: true}}
		includeUsage, rewritten := resolveStreamOptions(request, infoWith(true))
		if !includeUsage || !rewritten {
			t.Fatalf("resolveStreamOptions = (%t, %t), want (true, true)", includeUsage, rewritten)
		}
		if request.StreamOptions == nil || request.StreamOptions.IncludeObfuscation {
			t.Fatalf("stream_options = %+v, want include_obfuscation dropped", request.StreamOptions)
		}
	})
}

// TestSameStreamOptions pins each member the comparator notices, so a
// resolver that stops comparing one of them fails here rather than silently
// recording no rewrite.
func TestSameStreamOptions(t *testing.T) {
	tests := []struct {
		name  string
		left  *dto.StreamOptions
		right *dto.StreamOptions
		want  bool
	}{
		{name: "both absent", want: true},
		{name: "one absent", left: &dto.StreamOptions{}, want: false},
		{name: "equal values", left: &dto.StreamOptions{IncludeUsage: true, IncludeObfuscation: true}, right: &dto.StreamOptions{IncludeUsage: true, IncludeObfuscation: true}, want: true},
		{name: "include_usage differs", left: &dto.StreamOptions{IncludeUsage: true}, right: &dto.StreamOptions{}, want: false},
		{name: "include_obfuscation differs", left: &dto.StreamOptions{IncludeObfuscation: true}, right: &dto.StreamOptions{}, want: false},
		{name: "reasoning_summary_delivery differs", left: &dto.StreamOptions{ReasoningSummaryDelivery: []byte(`"detailed"`)}, right: &dto.StreamOptions{}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := sameStreamOptions(test.left, test.right); got != test.want {
				t.Fatalf("sameStreamOptions = %t, want %t", got, test.want)
			}
		})
	}
}
