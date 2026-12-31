package decision

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestProviderRestrictions(t *testing.T) {
	question := `{"type":"predicate","instructions":"ok?"}`
	for _, sample := range []struct {
		provider string
		limit    int
	}{
		{"vllm", 64}, {"liquid", 128}, {"dynamo", 128}, {"subq", 256},
	} {
		raw := `{"model":"alias","input":"q","questions":[` + strings.Repeat(question+",", sample.limit) + question + `]}`
		request := parsed(t, OpenAI, raw)
		_, err := Convert(request, DecisionCapabilities{Provider: sample.provider, Protocol: SystemOne, MaxQuestions: 9999})
		require.ErrorContains(t, err, "too many questions", sample.provider)
	}
	image := parsed(t, OpenAI, `{"model":"alias","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/img"}]}],"questions":[`+question+`]}`)
	for _, provider := range []string{"fireworks", "dynamo"} {
		_, err := Convert(image, DecisionCapabilities{Provider: provider, Protocol: OpenAI, Media: []string{"image"}})
		require.ErrorContains(t, err, "media")
	}
	choice := parsed(t, SystemOne, `{"model":"x","state":"x","questions":{"route":{"type":"choice","criteria":{"z":"Z","a":"A"}}}}`)
	converted, err := Convert(choice, DecisionCapabilities{Provider: "vllm", Protocol: SystemOne, Model: "mapped"})
	require.NoError(t, err)
	require.Equal(t, `{"z":"Z","a":"A"}`, gjson.GetBytes(converted.Body, "questions.route.criteria").Raw)
}

func TestNativeQuestionFlagsAreCapabilities(t *testing.T) {
	for _, flag := range []string{"multiple", "order"} {
		raw := strings.Replace(requests[SystemOne], `"type":"choice"`, `"type":"choice","`+flag+`":true`, 1)
		request := parsed(t, SystemOne, raw)
		caps := DecisionCapabilities{Provider: "liquid", Protocol: SystemOne, QuestionTypes: []string{"choice", "noul"}}
		_, err := Convert(request, caps)
		require.Error(t, err)
		caps.QuestionTypes = append(caps.QuestionTypes, flag)
		_, err = Convert(request, caps)
		require.NoError(t, err)
		caps.Provider = "typesafe"
		_, err = Convert(request, caps)
		require.Error(t, err)
	}
}

// Fixtures use one synthetic question to isolate each published wire schema.
// The transport unwraps Workers AI's result envelope before decoding.
// The Foundry example omits counters and exercises the missing-usage path.
type providerFixture struct {
	name, model, protocol, usage string
	expected                     *DecisionUsage
	source                       string
}

var providers = []providerFixture{
	{"openai", "gpt-6-luna", OpenAI,
		`{"input_tokens":42,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens":0,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":42}`,
		&DecisionUsage{Input: 42}, "https://developers.openai.com/api/reference/resources/decisions/methods/create"},
	{"typesafe", "jev-latest", SystemOne, `{"input_tokens":120,"output_tokens":12}`,
		&DecisionUsage{Input: 120, Output: 12}, "https://api.typesafe.ai/openapi.json"},
	{"gemini", "gemini-decision-2", Gemini,
		`{"total_input_tokens":98,"total_output_tokens":0,"input_tokens_by_modality":[{"modality":"text","tokens":98}]}`,
		&DecisionUsage{Input: 98}, "https://aistudio.google.com/api-reference/decisions/create-decision"},
	{"vertex", "gemini-decision-2", Gemini,
		`{"total_input_tokens":98,"total_output_tokens":0,"total_tokens":98,"input_tokens_by_modality":[{"modality":"text","tokens":98}]}`,
		&DecisionUsage{Input: 98}, "https://docs.cloud.google.com/gemini/platform/models/capabilities/decisions/developer-guide"},
	{"cloudflare", "clef-2", SystemOne, `{"input_tokens":64,"output_tokens":1}`,
		&DecisionUsage{Input: 64, Output: 1}, "https://developers.cloudflare.com/workers-ai/models/clef-2/schema-output.json"},
	{"inception", "mercury-decide", SystemOne, `{"input_tokens":48,"output_tokens":1}`,
		&DecisionUsage{Input: 48, Output: 1}, "https://docs.inceptionlabs.ai/capabilities/decisions"},
	{"liquid", "deployment-id", SystemOne, `{"input_tokens":912,"output_tokens":0}`,
		&DecisionUsage{Input: 912}, "https://docs.liquid.ai/api/reference/decision-models/make-decisions"},
	{"foundry", "pi-decision-1.1", SystemOne, `{}`, nil, "https://learn.microsoft.com/en-us/azure/foundry/foundry-models/how-to/use-foundry-models-microsoft-decision"},
	{"baseten", "decision-models/baseten-elephant-9b-latest", SystemOne, `{"input_tokens":20,"output_tokens":1}`,
		&DecisionUsage{Input: 20, Output: 1}, "https://docs.baseten.co/inference/model-apis/decision-models"},
	{"subq", "subq-snap-latest", SystemOne, `{"input_tokens":512,"output_tokens":0,"input_tokens_details":{"multimodal_tokens":{"image":256}}}`,
		&DecisionUsage{Input: 512, Image: 256}, "https://docs.subq.ai/endpoints/decisions-api/"},
	{"fireworks", "accounts/local/models/decision", OpenAI,
		`{"input_tokens":212,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens":0,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":212}`,
		&DecisionUsage{Input: 212}, "https://docs.fireworks.ai/api-reference/post-decisions"},
	{"dynamo", "local-model", OpenAI, `{"input_tokens":32,"input_tokens_details":{"cached_tokens":8,"cache_write_tokens":0},"output_tokens":1,"total_tokens":33}`,
		&DecisionUsage{Input: 32, Output: 1, Cached: 8}, "https://docs.nvidia.com/dynamo/dev/reference/api/decisions.md"},
	{"dynamo", "local-model", SystemOne, `{"input_tokens":32,"output_tokens":1}`,
		&DecisionUsage{Input: 32, Output: 1}, "https://docs.nvidia.com/dynamo/dev/reference/api/decisions.md"},
	{"perplexity", "pplx-decider-latest", SystemOne, `{"input_tokens":367,"output_tokens":3}`,
		&DecisionUsage{Input: 367, Output: 3}, "https://docs.perplexity.ai/docs/decisions/decisions"},
	{"openrouter", "typesafe/jev-1.14", SystemOne, `{"input_tokens":475,"output_tokens":74,"cost":0.00001995,"is_byok":false}`,
		&DecisionUsage{Input: 475, Output: 74}, "https://openrouter.ai/docs/guides/features/decisions"},
	{"vllm", "Qwen/Qwen3-0.6B", SystemOne, `{"input_tokens":142,"output_tokens":3}`,
		&DecisionUsage{Input: 142, Output: 3}, "https://docs.vllm.ai/en/v0.35.0/models/structured_decisions_models/"},
}

var fixtureInputs = map[string]string{
	OpenAI:    `{"model":"%s","input":"Outage","questions":[{"type":"predicate","name":"urgent","instructions":"Urgent?"}]}`,
	SystemOne: `{"model":"%s","state":"Outage","questions":{"urgent":{"type":"noul","instructions":"Urgent?"}}}`,
	Gemini:    `{"model":"%s","input":"Outage","questions":{"urgent":{"type":"noul","instructions":"Urgent?"}}}`,
}
var fixtureAnswers = map[string]string{
	OpenAI:    `[{"type":"predicate","name":"urgent","probability":0.95}]`,
	SystemOne: `{"urgent":{"type":"noul","noul":0.95}}`,
	Gemini:    `{"urgent":{"type":"noul","noul":0.95,"confidence":0.95}}`,
}
var errorDocuments = map[string]string{
	OpenAI:    `{"error":{"message":"Invalid question","type":"invalid_request_error"}}`,
	SystemOne: `{"detail":{"error_type":"validation_error","message":"Invalid question"}}`,
	Gemini:    `{"error":{"code":400,"message":"Invalid question","status":"INVALID_ARGUMENT"}}`,
}

func TestProviderContracts(t *testing.T) {
	request := parsed(t, OpenAI, fmt.Sprintf(fixtureInputs[OpenAI], "alias"))
	for _, provider := range providers {
		t.Run(provider.name+"/"+provider.protocol, func(t *testing.T) {
			t.Log(provider.source)
			target := DecisionCapabilities{Protocol: provider.protocol, Model: provider.model, Provider: provider.name}
			conversion, err := Convert(request, target)
			require.NoError(t, err)
			expected := fmt.Sprintf(fixtureInputs[provider.protocol], provider.model)
			if provider.name == "subq" {
				expected = expected[:len(expected)-1] + `,"store":false}`
			}
			require.JSONEq(t, expected, string(conversion.Body))
			raw := []byte(fmt.Sprintf(`{"model":"%s","answers":%s,"usage":%s}`, provider.model, fixtureAnswers[provider.protocol], provider.usage))
			usage, err := ParseUsage(provider.protocol, raw)
			require.NoError(t, err)
			require.Equal(t, provider.expected, usage)
			restored, err := conversion.Restore(raw)
			require.NoError(t, err)
			require.Equal(t, "alias", gjson.GetBytes(restored, "model").Str)
			require.Equal(t, 0.95, gjson.GetBytes(restored, "answers.0.probability").Num)
			require.False(t, gjson.GetBytes(restored, "usage.cost").Exists())
			failure := []byte(errorDocuments[provider.protocol])
			_, err = conversion.Restore(failure)
			require.Error(t, err)
			usage, err = ParseUsage(provider.protocol, failure)
			require.NoError(t, err)
			require.Nil(t, usage)
		})
	}
}

func TestGroundingUsageRequiresPermission(t *testing.T) {
	request := parsed(t, SystemOne, `{"model":"pplx-decider-latest","mode":"web_grounding","state":"Outage","questions":{"urgent":{"type":"noul","instructions":"Urgent?"}}}`)
	caps := DecisionCapabilities{Provider: "perplexity", Protocol: SystemOne}
	_, err := Convert(request, caps)
	require.Error(t, err)
	caps.AllowWeb = true
	conversion, err := Convert(request, caps)
	require.NoError(t, err)
	require.Equal(t, "web_grounding", gjson.GetBytes(conversion.Body, "mode").Str)
	usage, err := ParseUsage(SystemOne, []byte(`{"usage":{"input_tokens":1663,"output_tokens":1,"tool_calls_details":{"search_web":{"invocation":1}}}}`))
	require.NoError(t, err)
	require.Equal(t, &DecisionUsage{Input: 1663, Output: 1, Searches: 1}, usage)
}
