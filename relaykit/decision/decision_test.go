package decision

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

var requests = map[string]string{
	OpenAI:    `{"model":"alias","input":"order","questions":[{"type":"predicate","instructions":"urgent?","name":"urgent"},{"type":"choice","name":"team","instructions":"route","choices":[{"value":"sales","description":"orders"},{"value":"support","description":"defects"}]}]}`,
	SystemOne: `{"model":"alias","state":"order","questions":{"urgent":{"type":"noul","instructions":"urgent?"},"team":{"type":"choice","instructions":"route","criteria":{"sales":"orders","support":"defects"}}}}`,
	Gemini:    `{"model":"alias","input":"order","questions":{"urgent":{"type":"noul","instructions":"urgent?"},"team":{"type":"choice","instructions":"route","criteria":{"sales":"orders","support":"defects"}}}}`,
}
var responses = map[string]string{
	OpenAI:    `{"model":"upstream","answers":[{"type":"predicate","name":"urgent","probability":0.2},{"type":"choice","name":"team","choice":"sales","confidence":0.7,"probabilities":[{"value":"support","probability":0.2},{"value":"sales","probability":0.8}]}],"usage":{"input_tokens":11,"output_tokens":2}}`,
	SystemOne: `{"model":"upstream","answers":{"team":{"type":"choice","choice":"sales","confidence":0.7,"probabilities":{"support":0.2,"sales":0.8}},"urgent":{"type":"noul","noul":0.2}},"usage":{"input_tokens":11,"output_tokens":2,"cost":33},"opencode":{"account":"hidden"}}`,
	Gemini:    `{"model":"upstream","answers":{"team":{"type":"choice","choice":"sales","confidence":0.8,"probabilities":{"support":0.2,"sales":0.8}},"urgent":{"type":"noul","noul":0.2,"confidence":0.8}},"usage":{"total_input_tokens":11,"total_output_tokens":2,"input_tokens_by_modality":[{"modality":"text","tokens":11}]}}`,
}

func parsed(t *testing.T, protocol, raw string) *DecisionRequest {
	t.Helper()
	request, err := Parse(protocol, []byte(raw))
	require.NoError(t, err)
	return request
}

func TestProtocolMatrix(t *testing.T) {
	for source, raw := range requests {
		for target, response := range responses {
			t.Run(source+"/"+target, func(t *testing.T) {
				request := parsed(t, source, raw)
				require.Len(t, request.Questions[1].Choices, 2)
				conversion, err := Convert(request, DecisionCapabilities{Protocol: target, Model: "upstream"})
				require.NoError(t, err)
				require.JSONEq(t, strings.Replace(requests[target], "alias", "upstream", 1), string(conversion.Body))
				require.Empty(t, conversion.Diagnostics)
				rendered, err := conversion.Restore([]byte(response))
				require.NoError(t, err)
				body := gjson.ParseBytes(rendered)
				require.Equal(t, "alias", body.Get("model").Str)
				require.False(t, body.Get("opencode").Exists())
				require.False(t, body.Get("usage.cost").Exists())
				if source == OpenAI {
					require.Equal(t, "sales", body.Get("answers.1.choice").Str)
					require.Equal(t, 0.2, body.Get("answers.0.probability").Float())
				} else {
					require.Equal(t, "sales", body.Get("answers.team.choice").Str)
					require.Equal(t, 0.2, body.Get("answers.urgent.noul").Float())
					if source == Gemini {
						require.Equal(t, 0.8, body.Get("answers.urgent.confidence").Float())
						require.Equal(t, 0.8, body.Get("answers.team.confidence").Float())
					}
				}
				usage, err := ParseUsage(source, rendered)
				require.NoError(t, err)
				require.Equal(t, &DecisionUsage{Input: 11, Output: 2}, usage)
			})
		}
	}
}

func TestDuplicateNamesAndBooleanValues(t *testing.T) {
	raw := `{"model":"alias","input":"item","questions":[{"type":"predicate","name":"x","instructions":"one"},{"type":"predicate","name":"x","instructions":"two"},{"type":"choice","instructions":"three","choices":[{"value":true},{"value":"no"}]},{"type":"predicate","name":"","instructions":"four"}]}`
	request := parsed(t, OpenAI, raw)
	conversion, err := Convert(request, DecisionCapabilities{Protocol: SystemOne})
	require.NoError(t, err)
	values := object{}
	for index, name := range conversion.Names {
		values[name] = object{"type": "noul", "noul": float64(index) / 10}
	}
	values[conversion.Names[2]] = object{"type": "choice", "choice": "true", "confidence": 0.95, "probabilities": object{"true": 0.97, "no": 0.03}}
	require.Len(t, values, 4)
	response, err := json.Marshal(object{"answers": values})
	require.NoError(t, err)
	out, err := conversion.Restore(response)
	require.NoError(t, err)
	answers := gjson.GetBytes(out, "answers").Array()
	require.Equal(t, "x", answers[1].Get("name").Str)
	require.Equal(t, 0.1, answers[1].Get("probability").Float())
	require.Equal(t, gjson.True, answers[2].Get("choice").Type)
	require.Equal(t, gjson.Null, answers[2].Get("name").Type)
	require.Equal(t, gjson.String, answers[3].Get("name").Type)
	conflict := parsed(t, OpenAI, strings.Replace(raw, `"no"`, `"true"`, 1))
	_, err = Convert(conflict, DecisionCapabilities{Protocol: SystemOne})
	require.ErrorContains(t, err, "collide")
}

func TestScoreAndRefusal(t *testing.T) {
	request := parsed(t, SystemOne, `{"model":"alias","state":"ok","questions":{"impact":{"type":"score","instructions":"severity","criteria":["low","high"]}}}`)
	conversion, err := Convert(request, DecisionCapabilities{Protocol: OpenAI})
	require.NoError(t, err)
	out, err := conversion.Restore([]byte(`{"answers":[{"type":"score","name":"impact","score":0.75,"confidence":0.64,"probabilities":[{"value":1,"label":"high","probability":0.75},{"value":0,"label":"low","probability":0.25}]}]}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"alias","answers":{"impact":{"type":"score","score":0.75,"legend":{"0":"low","1":"high"},"confidence":0.64,"probabilities":{"0":0.25,"1":0.75}}}}`, string(out))
	_, err = conversion.Restore([]byte(`{"answers":[{"type":"refusal","name":"impact"}]}`))
	require.ErrorIs(t, err, ErrRefusal)
	_, err = conversion.Restore([]byte(`{"answers":[{"type":"score","name":"impact","score":0.75,"probabilities":[]}]}`))
	require.Error(t, err)
}

func TestLossPoliciesAndExtensions(t *testing.T) {
	raw := strings.Replace(requests[OpenAI], `"input":"order"`, `"metadata":{"note":"secret"},"input":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"}]`, 1)
	request := parsed(t, OpenAI, raw)
	native, err := Convert(request, DecisionCapabilities{Protocol: OpenAI})
	require.NoError(t, err)
	require.JSONEq(t, raw, string(native.Body))
	for _, grants := range [][]string{nil, {"omit_optional_metadata"}} {
		_, err = Convert(request, DecisionCapabilities{Protocol: SystemOne, Loss: grants})
		var loss *types.ConversionLossError
		require.ErrorAs(t, err, &loss)
	}
	converted, err := Convert(request, DecisionCapabilities{Protocol: SystemOne, Loss: []string{"flatten_messages", "omit_optional_metadata"}})
	require.NoError(t, err)
	require.Len(t, converted.Diagnostics, 2)
	require.NotContains(t, string(converted.Body), "secret")
	require.Contains(t, gjson.GetBytes(converted.Body, "state").Str, "assistant")
	require.JSONEq(t, raw, string(request.Raw))
}

func TestProtocolLimits(t *testing.T) {
	for _, sample := range []string{
		`{"model":"x","input":"x","questions":[]}`,
		`{"model":"x","input":"x","questions":[{"type":"choice","instructions":"?","choices":[{"value":"foo"},{"value":"foo"}]}]}`,
		`{"model":"x","input":"x","questions":[{"type":"score","instructions":"?","levels":[{"label":"x"}]}]}`,
		`{"model":"x","input":"x","questions":[{"type":"box","instructions":"?"}]}`,
		`{"model":"x","model":"other","input":"x","questions":[{"type":"predicate","instructions":"?"}]}`,
	} {
		_, err := Parse(OpenAI, []byte(sample))
		require.Error(t, err, sample)
	}
	request := parsed(t, SystemOne, `{"model":"x","state":"x","questions":{"q":{"type":"box","instructions":"find"}}}`)
	_, err := Convert(request, DecisionCapabilities{Protocol: OpenAI, Loss: []string{"flatten_messages", "omit_optional_metadata"}})
	require.Error(t, err)
	_, err = Convert(request, DecisionCapabilities{Protocol: SystemOne, QuestionTypes: []string{"noul", "choice", "score"}})
	require.Error(t, err)
}

func TestUsage(t *testing.T) {
	for _, total := range []string{"-1", "2.5", "2147483648", "null", "1e400"} {
		_, err := ParseUsage(OpenAI, []byte(fmt.Sprintf(`{"usage":{"input_tokens":%s}}`, total)))
		require.Error(t, err, total)
	}
	usage, err := ParseUsage(OpenAI, []byte(`{"usage":{"input_tokens":5,"output_tokens":2,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":1},"output_tokens_details":{"reasoning_tokens":1}}}`))
	require.NoError(t, err)
	require.Equal(t, &DecisionUsage{Input: 5, Output: 2, Cached: 2, CacheWrite: 1, Reasoning: 1}, usage)
	_, err = ParseUsage(OpenAI, []byte(`{"usage":{"input_tokens":5,"input_tokens_details":{"cached_tokens":4,"cache_write_tokens":2}}}`))
	require.Error(t, err)
	usage, err = ParseUsage(Gemini, []byte(`{"usage":{"total_input_tokens":28,"input_tokens_by_modality":[{"modality":"text","tokens":8},{"modality":"image","tokens":20}]}}`))
	require.NoError(t, err)
	require.Equal(t, &DecisionUsage{Input: 28, Image: 20}, usage)
	usage, err = ParseUsage(SystemOne, []byte(`{"answers":{}}`))
	require.NoError(t, err)
	require.Nil(t, usage)
}

func TestCacheWritesByTTL(t *testing.T) {
	const wire = `{"usage":{"input_tokens":12000,"output_tokens":0,"total_tokens":12000,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000,"cache_write_tokens_details":%s}}}`
	usage, err := ParseUsage(OpenAI, []byte(fmt.Sprintf(wire, `{"ttl_30m_tokens":3000,"ttl_12h_tokens":4000}`)))
	require.NoError(t, err)
	require.Equal(t, &DecisionUsage{Input: 12000, Cached: 4000, CacheWrite: 7000, CacheWrite12h: 4000}, usage)
	for _, details := range []string{
		`{"ttl_30m_tokens":3000,"ttl_12h_tokens":5000}`,
		`{"ttl_30m_tokens":2000,"ttl_12h_tokens":4000}`,
		`{"ttl_30m_tokens":7001,"ttl_12h_tokens":-1}`,
		`{"ttl_12h_tokens":7000,"ttl_12h_tokens":0}`,
		`{"ttl_30m_tokens":"7000"}`,
	} {
		_, err := ParseUsage(OpenAI, []byte(fmt.Sprintf(wire, details)))
		require.ErrorIs(t, err, errUsage)
	}
	_, err = ParseUsage(OpenAI, []byte(`{"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":1}}`))
	require.ErrorIs(t, err, errUsage)
}

func TestNativeMalformedAnswers(t *testing.T) {
	for _, protocol := range []string{OpenAI, Gemini} {
		request := parsed(t, protocol, fmt.Sprintf(fixtureInputs[protocol], "alias"))
		converted, err := Convert(request, DecisionCapabilities{Protocol: protocol})
		require.NoError(t, err)
		body := strings.Replace(fixtureAnswers[protocol], "0.95", "1.5", 1)
		_, err = converted.Restore([]byte(`{"answers":` + body + `}`))
		require.Error(t, err)
	}
}
