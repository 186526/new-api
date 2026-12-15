package relayconvert

// responses_decode_digest_test.go pins the observable result of converting a
// large Responses request on the three request routes that read input items.
// The fixtures carry additional_tools, a namespace tool, hosted-tool history
// and every compaction item shape, so a change to the decoding path that
// alters item order, index numbering, schema bytes or diagnostics moves the
// digest. Run with -update-decode-digest to record a new baseline.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	oairesponses "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/oai_responses"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
)

var updateDecodeDigest = flag.Bool("update-decode-digest", false, "record testdata/responses_decode digests")

const responsesDecodeDigestPath = "testdata/responses_decode/digests.json"

const responsesDecodeSummary = "目标：修复登录超时。已改 relay/login.go:42。"

type responsesDecodeFixtureSpec struct {
	size            int
	toolCount       int
	exchanges       int
	namespaceTool   bool
	additionalTools bool
	hostedHistory   bool
	compactionItems int
}

var responsesDecodeFixtures = []struct {
	name string
	spec responsesDecodeFixtureSpec
}{
	{
		name: "1KiB",
		spec: responsesDecodeFixtureSpec{size: 1024, toolCount: 1, exchanges: 1, compactionItems: 1},
	},
	{
		name: "128KiB",
		spec: responsesDecodeFixtureSpec{
			size: 128 * 1024, toolCount: 4, exchanges: 4,
			namespaceTool: true, additionalTools: true, hostedHistory: true, compactionItems: 4,
		},
	},
	{
		name: "1MiB",
		spec: responsesDecodeFixtureSpec{
			size: 1024 * 1024, toolCount: 4, exchanges: 4,
			namespaceTool: true, additionalTools: true, hostedHistory: true, compactionItems: 4,
		},
	},
}

func responsesDecodeTool(i int) string {
	return fmt.Sprintf(`{"type":"function","name":"shell_%d","description":"Run a shell command","strict":false,`+
		`"parameters":{"type":"object","properties":{"command":{"type":"string"},"cwd":{"type":"string"}},`+
		`"required":["command"],"additionalProperties":false}}`, i)
}

func responsesDecodeCompactionItem(id, encrypted string) string {
	return fmt.Sprintf(`{"type":"compaction","id":%q,"encrypted_content":%q}`, id, encrypted)
}

// renderResponsesDecodeFixture writes the request with a padding text of
// padLen bytes, so a fixture can be sized to the byte exactly.
func renderResponsesDecodeFixture(spec responsesDecodeFixtureSpec, padLen int) []byte {
	var items []string
	if spec.compactionItems > 0 {
		// One blob this relay wrote reaches the converter as a user message, the
		// same blob again is dropped as a duplicate, and an upstream blob is
		// forwarded unchanged. A blob this relay wrote but cannot open is not
		// built here on purpose: it aborts the request instead of being dropped,
		// which a conversion fixture has no answer for. That refusal is covered by
		// TestExpandResponsesInputRefusesUnreadableBlob in the dto package.
		items = append(items, responsesDecodeCompactionItem("cmp_1", dto.EncodeCompactionContent(responsesDecodeSummary)))
	}
	if spec.compactionItems > 1 {
		items = append(items,
			responsesDecodeCompactionItem("cmp_2", "gAAAAABpM0Yj-upstream"),
			responsesDecodeCompactionItem("cmp_4", dto.EncodeCompactionContent(responsesDecodeSummary)),
		)
	}
	items = append(items, `{"type":"message","role":"user","content":[{"type":"input_text","text":"继续修复登录超时"}]}`)
	for i := 0; i < spec.exchanges; i++ {
		items = append(items,
			fmt.Sprintf(`{"type":"function_call","call_id":"call_%d","name":"shell_%d","arguments":"{\"command\":\"go test ./relay/...\"}"}`, i, i),
			fmt.Sprintf(`{"type":"function_call_output","call_id":"call_%d","output":"ok"}`, i),
		)
	}
	if spec.hostedHistory {
		// The hosted-tool item sits after the additional_tools item so the
		// documented index rule matters: history indexes are positions in the
		// array left after additional_tools items are removed.
		items = append(items, `{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"relaykit decode"},"results":[{"title":"a","url":"https://example.com/a"}]}`)
		items = append(items, `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"搜索完成"}]}`)
		items = append(items, `{"type":"mcp_call","id":"mcp_1","name":"repo_status","server_label":"repo","arguments":"{}","output":"clean","status":"completed"}`)
	}
	if spec.additionalTools {
		items = append(items, `{"type":"additional_tools","tools":[{"type":"function","name":"extra_check","description":"Additional check","parameters":{"type":"object","properties":{}}}]}`)
	}
	if spec.hostedHistory {
		items = append(items, `{"type":"file_search_call","id":"fs_1","status":"completed","queries":["q"],"results":null}`)
	}
	var tools []string
	for i := 0; i < spec.toolCount; i++ {
		tools = append(tools, responsesDecodeTool(i))
	}
	if spec.namespaceTool {
		tools = append(tools, `{"type":"namespace","name":"repo","description":"Repository tools","tools":[`+
			`{"type":"function","name":"status","description":"Show status","parameters":{"type":"object","properties":{}}},`+
			`{"type":"function","name":"diff","description":"Show diff","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}]}`)
	}
	items = append(items, fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_text","text":%q}]}`, strings.Repeat("x", padLen)))
	return []byte(`{"model":"gpt-5-codex","stream":true,"max_output_tokens":4096,"instructions":"You are Codex.",` +
		`"input":[` + strings.Join(items, ",") + `],"tools":[` + strings.Join(tools, ",") + `]}`)
}

func buildResponsesDecodeFixture(spec responsesDecodeFixtureSpec) ([]byte, error) {
	baseLen := len(renderResponsesDecodeFixture(spec, 0))
	if baseLen >= spec.size {
		return nil, fmt.Errorf("fixture content already exceeds %d bytes", spec.size)
	}
	raw := renderResponsesDecodeFixture(spec, spec.size-baseLen)
	if len(raw) != spec.size {
		return nil, fmt.Errorf("fixture is %d bytes, want %d", len(raw), spec.size)
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("fixture is not valid JSON")
	}
	return raw, nil
}

func responsesDecodeFixture(t *testing.T, spec responsesDecodeFixtureSpec) []byte {
	t.Helper()
	raw, err := buildResponsesDecodeFixture(spec)
	require.NoError(t, err)
	return raw
}

func parseResponsesDecodeRequest(t *testing.T, raw []byte) *dto.OpenAIResponsesRequest {
	t.Helper()
	request := &dto.OpenAIResponsesRequest{}
	require.NoError(t, json.Unmarshal(raw, request))
	return request
}

var responsesDecodeTargets = []types.RelayFormat{
	types.RelayFormatOpenAI,
	types.RelayFormatClaude,
	types.RelayFormatGemini,
}

func responsesDecodeDigest(t *testing.T, result *RequestResult) string {
	t.Helper()
	steps := make([]types.RelayFormat, 0, len(result.Steps))
	for _, step := range result.Steps {
		steps = append(steps, step.To)
	}
	encoded, err := json.Marshal(struct {
		Value       any
		Converter   string
		Quality     RequestConverterQuality
		Steps       []types.RelayFormat
		Diagnostics []types.ConversionDiagnostic
	}{
		Value:       result.Value,
		Converter:   result.Converter,
		Quality:     result.Quality,
		Steps:       steps,
		Diagnostics: result.Diagnostics,
	})
	require.NoError(t, err)
	sum := sha256.Sum256(normalizeVolatile(encoded))
	return hex.EncodeToString(sum[:])
}

func TestResponsesRequestDecodeDigest(t *testing.T) {
	recorded := make(map[string]string)
	for _, fixture := range responsesDecodeFixtures {
		raw := responsesDecodeFixture(t, fixture.spec)
		for _, target := range responsesDecodeTargets {
			name := fixture.name + "/" + string(target)
			t.Run(name, func(t *testing.T) {
				request := parseResponsesDecodeRequest(t, raw)
				result, err := ConvertRequest(nil, goldenInfo(), target, request)
				require.NoError(t, err)
				recorded[name] = responsesDecodeDigest(t, result)
			})
		}
	}

	if *updateDecodeDigest {
		require.NoError(t, os.MkdirAll(filepath.Dir(responsesDecodeDigestPath), 0o755))
		encoded, err := json.MarshalIndent(recorded, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(responsesDecodeDigestPath, append(encoded, '\n'), 0o644))
		return
	}

	stored, err := os.ReadFile(responsesDecodeDigestPath)
	require.NoError(t, err, "digest file missing, run: cd relaykit && GOWORK=off go test ./relayconvert -run TestResponsesRequestDecodeDigest -update-decode-digest")
	var want map[string]string
	require.NoError(t, json.Unmarshal(stored, &want))

	names := make([]string, 0, len(recorded))
	for name := range recorded {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		require.Equal(t, want[name], recorded[name], "converted output or diagnostics moved for %s", name)
	}
	require.Len(t, want, len(recorded), "digest file lists a fixture this test no longer converts")
}

func BenchmarkResponsesRequestToChat(b *testing.B) {
	parsed := make(map[string]*dto.OpenAIResponsesRequest, len(responsesDecodeFixtures))
	sizes := make(map[string]int, len(responsesDecodeFixtures))
	for _, fixture := range responsesDecodeFixtures {
		raw, err := buildResponsesDecodeFixture(fixture.spec)
		require.NoError(b, err)
		request := &dto.OpenAIResponsesRequest{}
		require.NoError(b, json.Unmarshal(raw, request))
		parsed[fixture.name] = request
		sizes[fixture.name] = len(raw)
	}
	for _, fixture := range responsesDecodeFixtures {
		source := parsed[fixture.name]
		b.Run(fixture.name, func(b *testing.B) {
			b.SetBytes(int64(sizes[fixture.name]))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				request := *source
				if _, err := ConvertRequest(nil, goldenInfo(), types.RelayFormatOpenAI, &request); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkResponsesRequestChatConversionOnly covers the converter the registry
// calls after tool extraction, called directly so the tool extraction step is
// outside the measurement. The request still carries its Tools member, so the
// tool conversion of this target format runs too.
func BenchmarkResponsesRequestChatConversionOnly(b *testing.B) {
	parsed := make(map[string]*dto.OpenAIResponsesRequest, len(responsesDecodeFixtures))
	sizes := make(map[string]int, len(responsesDecodeFixtures))
	for _, fixture := range responsesDecodeFixtures {
		raw, err := buildResponsesDecodeFixture(fixture.spec)
		require.NoError(b, err)
		request := &dto.OpenAIResponsesRequest{}
		require.NoError(b, json.Unmarshal(raw, request))
		parsed[fixture.name] = request
		sizes[fixture.name] = len(raw)
	}
	for _, fixture := range responsesDecodeFixtures {
		source := parsed[fixture.name]
		b.Run(fixture.name, func(b *testing.B) {
			b.SetBytes(int64(sizes[fixture.name]))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				request := *source
				if _, err := oairesponses.ResponsesRequestToChatCompletionsRequest(context.Background(), &request); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
