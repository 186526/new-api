package middleware

import (
	"bytes"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// routeBenchBody builds a chat-completions body of exactly size bytes: one
// realistic shape with a long user text, which is what a relay entry sees.
func routeBenchBody(size int) []byte {
	prefix := `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":[{"type":"input_text","text":"`
	suffix := `"}]}]}`
	filler := size - len(prefix) - len(suffix)
	if filler < 0 {
		filler = 0
	}
	return []byte(prefix + strings.Repeat("x", filler) + suffix)
}

// routeBenchRunner builds a request whose body reader is the raw payload, as
// gin hands it over. The engine and the context are reused and only the body
// reader is rebuilt per iteration, so the measurement belongs to the code
// under test rather than to httptest request construction.
func routeBenchRunner(b *testing.B, body []byte) func() *gin.Context {
	b.Helper()
	base := &http.Request{
		Method:        http.MethodPost,
		URL:           &url.URL{Path: "/v1/chat/completions"},
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		ContentLength: int64(len(body)),
	}
	c, _ := gin.CreateTestContext(nil)
	return func() *gin.Context {
		request := *base
		request.Body = io.NopCloser(bytes.NewReader(body))
		c.Keys = nil
		c.Request = &request
		return c
	}
}

// legacyGetModelFromJSONBody is the three-pass implementation the entry used
// before route_json.go: validate the whole payload, count top-level "model"
// keys with its own scan, then extract both fields through gjson. It is kept
// here as the oracle for the differential test.
func legacyGetModelFromJSONBody(requestBody []byte) (ModelRequest, error) {
	if !gjson.ValidBytes(requestBody) {
		return ModelRequest{}, fmt.Errorf("invalid JSON request body")
	}
	if legacyCountTopLevelJSONKey(requestBody, "model") > 1 {
		return ModelRequest{}, fmt.Errorf("model must be provided once")
	}
	values := gjson.GetManyBytes(requestBody, "model", "group")
	model, err := legacyJSONStringValue(values[0], "model")
	if err != nil {
		return ModelRequest{}, err
	}
	group, err := legacyJSONStringValue(values[1], "group")
	if err != nil {
		return ModelRequest{}, err
	}
	return ModelRequest{Model: model, Group: group}, nil
}

func legacyCountTopLevelJSONKey(data []byte, target string) int {
	depth := 0
	inString := false
	escaped := false
	stringStart := 0
	expectingKey := false
	count := 0
	for index, current := range data {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if current == '\\' {
				escaped = true
				continue
			}
			if current != '"' {
				continue
			}
			inString = false
			if depth == 1 && expectingKey {
				key := string(data[stringStart:index])
				var decodedKey string
				if common.Unmarshal(data[stringStart-1:index+1], &decodedKey) == nil {
					key = decodedKey
				}
				cursor := index + 1
				for cursor < len(data) && (data[cursor] == ' ' || data[cursor] == '\t' || data[cursor] == '\r' || data[cursor] == '\n') {
					cursor++
				}
				if cursor < len(data) && data[cursor] == ':' && key == target {
					count++
				}
				expectingKey = false
			}
			continue
		}
		switch current {
		case '"':
			inString = true
			stringStart = index + 1
		case '{':
			depth++
			if depth == 1 {
				expectingKey = true
			}
		case '}':
			depth--
		case ',':
			if depth == 1 {
				expectingKey = true
			}
		}
	}
	return count
}

func legacyJSONStringValue(result gjson.Result, field string) (string, error) {
	if !result.Exists() || result.Type == gjson.Null {
		return "", nil
	}
	if result.Type != gjson.String {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	return result.String(), nil
}

// routeJSONCorpus is the hand-written part of the differential corpus: every
// shape the entry has to keep answering the same way.
var routeJSONCorpus = []string{
	`{"model":"a"}`,
	`[{"model":"a"}]`,
	`[{"model":"a"},{"model":"b"}]`,
	`{"a":{"model":"x"}}`,
	`{"model":"a","group":"g","model":"b"}`,
	`{"model":"a","model":null}`,
	`{"model":null,"model":"a"}`,
	`{"model":null}`,
	`{"model":123}`,
	`{"model":true}`,
	`{"model":false}`,
	`{"model":{}}`,
	`{"model":[]}`,
	`{"model":["x"]}`,
	`{"model":{"model":"x"}}`,
	`{"\u006dodel":"a"}`,
	`{"mod\u0065l":"a"}`,
	`{"model\u0000":"a"}`,
	`{"group":"g1","group":"g2"}`,
	`{"group":null,"model":"a"}`,
	`{"group":123,"model":"a"}`,
	`{"group":["x"],"model":"a"}`,
	`{"model":"a\u4f60"}`,
	`{"model":"a\ud800"}`,
	`{"model":"a\uD83D\uDE00"}`,
	`{"model":"\u0000"}`,
	`"scalar"`,
	`123`,
	`-0`,
	`1e999`,
	`true`,
	`false`,
	`null`,
	`[]`,
	`{}`,
	` {} `,
	`{"model":"a"} `,
	`{"model":"a"}x`,
	`{"model":"a"}{"model":"b"}`,
	`{"model":"a"}]`,
	`]`,
	`{"model":01}`,
	`{"model":-}`,
	`{"model":1.}`,
	`{"model":1e}`,
	`{"model":1e999}`,
	`{"model":0.5e+3}`,
	`{"model":"a",}`,
	`{"model":"a",,}`,
	`{,"model":"a"}`,
	`{"model" "a"}`,
	`{"model":"a\u12"}`,
	`{"model":"a\uZZZZ"}`,
	`{"model":"a` + "\x01" + `"}`,
	"{\"model\":\"a\v\"}",
	`{"model":"a"` + "\xff" + `"}`,
	`{"model":"a"}` + "\x00",
	`{"model":"a"` + "\u00a0",
	`/*comment*/{"model":"a"}`,
	`{"model":"a"}//x`,
	`{"model":NaN}`,
	`{"model":Infinity}`,
	`{'model':'a'}`,
	`{model:"a"}`,
	`{"model":"a","group":"g"}`,
	`{"group":"g","model":"a"}`,
	` [ {"model":"a"} , {"group":"g"} ] `,
	`[{"model":"a"},{"model":"b"},{"model":"c"}]`,
	`[[{"model":"a"}]]`,
	`[{"a":{"model":"x"}}]`,
	`{"x":1,"model":"a","y":[1,2,{"z":null}]}`,
	`{"model":"a","n":-1.5e-10}`,
	`{"model":"a","s":"\"quote\" \/ slash \\ back \b\f\n\r\t"}`,
	`{"model":"a","nested":{"model":"b","group":"c"}}`,
	`{"model":"a","list":[{"model":"b"},{"group":"c"}]}`,
	`{"model":"` + strings.Repeat("m", 1<<16) + `","model":"` + strings.Repeat("n", 1<<16) + `"}`,
	`{"model":"` + strings.Repeat("m", 1<<16) + `"}x`,
	`{"model":"` + strings.Repeat("m", 1<<16) + `"`,
	`{"` + strings.Repeat(`\u0061`, 1<<14) + `":"x"}`,
	`{"model":"a","` + strings.Repeat(`\u0061`, 1<<14) + `":"x"}`,
	`{"model":"a","group":"` + strings.Repeat("g", 1<<16) + `","group":"` + strings.Repeat("h", 1<<16) + `"}`,
	`{"group":"` + strings.Repeat("g", 1<<16) + `","model":123}`,
}

// routeJSONMutatedCorpus derives further inputs by deleting, duplicating and
// replacing bytes of the hand-written ones, so truncations and stray
// characters are covered without hand-writing each case.
func routeJSONMutatedCorpus() []string {
	seeds := []string{
		`{"model":"a","group":"g"}`,
		`{"model":"a","messages":[{"role":"user","content":"hi"}]}`,
		`[{"model":"a"},{"group":"g"}]`,
		`{"model":"a\ud800"} `,
	}
	var out []string
	for _, seed := range seeds {
		out = append(out, seed[:len(seed)/2], seed[:len(seed)-1], seed[:1], seed+seed)
		for index := 0; index < len(seed); index++ {
			out = append(out, seed[:index]+seed[index+1:])
			out = append(out, seed[:index]+" "+seed[index:])
		}
	}
	return out
}

func routeJSONOutcome(request ModelRequest, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("model=%q group=%q", request.Model, request.Group)
}

func TestScanRouteJSONMatchesLegacyBodyParse(t *testing.T) {
	bodies := append(append([]string{}, routeJSONCorpus...), routeJSONMutatedCorpus()...)
	for _, body := range bodies {
		legacy, legacyErr := legacyGetModelFromJSONBody([]byte(body))
		next, nextErr := scanRouteJSON([]byte(body)).modelRequest()
		require.Equal(t, routeJSONOutcome(legacy, legacyErr), routeJSONOutcome(next, nextErr), "body=%q", body)
	}
}

// TestScanRouteJSONMatchesLegacyOnRandomBodies builds mostly well-formed
// payloads with a fixed seed, so a failure is reproducible: routing keys repeat
// and are escaped, values take every JSON type, whitespace moves, and the
// payload is then sometimes truncated or given trailing junk.
func TestScanRouteJSONMatchesLegacyOnRandomBodies(t *testing.T) {
	random := rand.New(rand.NewSource(21))
	for iteration := 0; iteration < 4000; iteration++ {
		body := routeRandomBody(random, 0)
		if random.Intn(3) == 0 && len(body) > 0 {
			body = body[:random.Intn(len(body))]
		}
		if random.Intn(6) == 0 {
			body += []string{"x", "}", "]", ",", " ", "\n", "\x00"}[random.Intn(7)]
		}
		legacy, legacyErr := legacyGetModelFromJSONBody([]byte(body))
		next, nextErr := scanRouteJSON([]byte(body)).modelRequest()
		require.Equal(t, routeJSONOutcome(legacy, legacyErr), routeJSONOutcome(next, nextErr), "body=%q", body)
	}
}

var routeRandomKeys = []string{
	`"model"`, `"model"`, `"group"`, `"group"`, `"\u006dodel"`, `"mod\u0065l"`,
	`"model\\u0000"`, `""`, `"x"`, `"messages"`, `"content"`,
}

var routeRandomStrings = []string{
	`"a"`, `""`, `"gpt-4o"`, `"a\\u4f60"`, `"\\ud800"`, `"\\uD83D\\uDE00"`,
	`"quote\\"inside"`, `"back\\\\slash"`, `"/"`, `"\\u0000"`, `"\u00e9"`,
}

func routeRandomBody(random *rand.Rand, depth int) string {
	space := func() string {
		if random.Intn(4) == 0 {
			return []string{" ", "\n", "\t", "\r"}[random.Intn(4)]
		}
		return ""
	}
	if depth >= 3 {
		return routeRandomScalar(random)
	}
	if random.Intn(4) == 0 {
		// A root array of values is legal too, and the entry counts the keys of
		// an object whose ancestors are arrays alone, nested to any depth.
		var builder strings.Builder
		builder.WriteString("[")
		items := random.Intn(3)
		for index := range items {
			if index > 0 {
				builder.WriteString(",")
			}
			builder.WriteString(space())
			builder.WriteString(routeRandomBody(random, depth+1))
			builder.WriteString(space())
		}
		builder.WriteString("]")
		return builder.String()
	}
	var builder strings.Builder
	builder.WriteString("{")
	pairs := random.Intn(4)
	for index := range pairs {
		if index > 0 {
			builder.WriteString(",")
		}
		builder.WriteString(space())
		builder.WriteString(routeRandomKeys[random.Intn(len(routeRandomKeys))])
		builder.WriteString(space())
		builder.WriteString(":")
		builder.WriteString(space())
		if random.Intn(2) == 0 {
			builder.WriteString(routeRandomScalar(random))
		} else {
			builder.WriteString(routeRandomBody(random, depth+1))
		}
		builder.WriteString(space())
	}
	builder.WriteString("}")
	return builder.String()
}

func routeRandomScalar(random *rand.Rand) string {
	scalars := []string{
		`"model-name"`, `null`, `true`, `false`, `0`, `-0`, `1.5`, `1e999`,
		`01`, `-`, `.5`, `NaN`, `"\u12"`, `"unterminated`, ``,
	}
	if random.Intn(2) == 0 {
		return routeRandomStrings[random.Intn(len(routeRandomStrings))]
	}
	return scalars[random.Intn(len(scalars))]
}

// TestScanRouteJSONHandlesDeepNesting keeps the scan iterative: nesting depth
// follows the client's payload, and gjson's own validator is recursive.
func TestScanRouteJSONHandlesDeepNesting(t *testing.T) {
	depth := 50000
	scan := scanRouteJSON([]byte(strings.Repeat("[", depth) + strings.Repeat("]", depth)))
	require.True(t, scan.valid)
	require.Zero(t, scan.modelCount)

	require.False(t, scanRouteJSON([]byte(strings.Repeat("[", depth))).valid)
	require.False(t, scanRouteJSON([]byte(`{"a":`+strings.Repeat("[", depth))).valid)
}

// routeDeepBody builds a legal body nested depth containers deep, with a
// routing field at the root and objects alternating with arrays so both paths
// of the stack are exercised. The closing brackets are left off when closed is
// false, which is the truncated input a client can send.
func routeDeepBody(depth int, closed bool) []byte {
	var builder bytes.Buffer
	builder.Grow(4*depth + 64)
	builder.WriteString(`{"model":"gpt-4o","group":"g","nested":`)
	for level := range depth {
		if level%2 == 0 {
			builder.WriteString(`[`)
		} else {
			builder.WriteString(`{"a":`)
		}
	}
	if closed {
		// The innermost object still needs a value before its closing brace.
		builder.WriteString(`0`)
		for level := depth - 1; level >= 0; level-- {
			if level%2 == 0 {
				builder.WriteString(`]`)
			} else {
				builder.WriteString(`}`)
			}
		}
		builder.WriteString(`}`)
	}
	return builder.Bytes()
}

func TestScanRouteJSONDeepBodyDepthAccounting(t *testing.T) {
	body := routeDeepBody(200000, true)
	scan := scanRouteJSON(body)
	require.True(t, scan.valid)
	require.Equal(t, 1, scan.modelCount)
	request, err := scan.modelRequest()
	require.NoError(t, err)
	require.Equal(t, ModelRequest{Model: "gpt-4o", Group: "g"}, request)

	// A truncated deep body is undone by no closing bracket: the scan must stop
	// at the end of the payload and report it invalid rather than read on.
	require.False(t, scanRouteJSON(routeDeepBody(200000, false)).valid)
}

// TestRouteJSONContainersStackBound pins the memory the container stack may
// hold: one bit per open container beyond the inline head, in chunks that are
// appended and never copied, so the last chunk of a very deep body does not
// double the stack.
func TestRouteJSONContainersStackBound(t *testing.T) {
	depth := 1 << 20
	var stack routeJSONContainers
	for index := range depth {
		stack.push(index%2 == 0)
		beyond := index + 1 - routeJSONHeadBits
		if beyond < 0 {
			beyond = 0
		}
		chunks := (beyond + routeJSONChunkBits - 1) / routeJSONChunkBits
		held := len(stack.extra) * routeJSONChunkWords * 8
		require.LessOrEqual(t, held, chunks*routeJSONChunkWords*8, "at depth %d", index+1)
	}
	require.Equal(t, depth, stack.depth)
	require.False(t, stack.topObject())
}

// TestRouteJSONContainersCrossChunk keeps the bit stack consistent when the
// depth walks out of the inline head and back: the kind of every container must
// survive the boundary.
func TestRouteJSONContainersCrossChunk(t *testing.T) {
	var stack routeJSONContainers
	for index := range routeJSONHeadBits + routeJSONChunkBits + 3 {
		stack.push(index%3 == 0)
	}
	require.Equal(t, routeJSONHeadBits+routeJSONChunkBits+3, stack.depth)
	for index := stack.depth - 1; index >= 0; index-- {
		require.Equal(t, index%3 == 0, stack.pop(), "depth %d", index)
	}
	require.Zero(t, stack.depth)
}

func TestGetModelFromJSONBodyMatchesLegacyOnRequestBody(t *testing.T) {
	bodies := append(append([]string{}, routeJSONCorpus...), routeJSONMutatedCorpus()...)
	for _, body := range bodies {
		legacy, legacyErr := legacyGetModelFromJSONBody([]byte(body))
		next, nextErr := getModelFromJSONBody(routeJSONRequest(body))
		require.Equal(t, routeJSONOutcome(legacy, legacyErr), routeJSONOutcome(pointerOrZero(next), nextErr), "body=%q", body)
	}
}

func pointerOrZero(request *ModelRequest) ModelRequest {
	if request == nil {
		return ModelRequest{}
	}
	return *request
}

func routeJSONRequest(body string) *gin.Context {
	c, _ := gin.CreateTestContext(nil)
	request := &http.Request{
		Method:        http.MethodPost,
		URL:           &url.URL{Path: "/v1/chat/completions"},
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		ContentLength: int64(len(body)),
		Body:          io.NopCloser(strings.NewReader(body)),
	}
	c.Request = request
	return c
}

func TestGetModelFromJSONBodyRestoresReadableBody(t *testing.T) {
	body := `{"model":"a","group":"g"}` + "\n"
	c := routeJSONRequest(body)
	_, err := getModelFromJSONBody(c)
	require.NoError(t, err)
	replayed, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(replayed))
}

func TestGetModelFromJSONBodyRejectsRepeatedModel(t *testing.T) {
	_, err := getModelFromJSONBody(routeJSONRequest(`{"model":"a","model":"b"}`))
	require.EqualError(t, err, "model must be provided once")
}

func TestGetModelFromJSONBodyRejectsInvalidJSON(t *testing.T) {
	_, err := getModelFromJSONBody(routeJSONRequest(`{"model":`))
	require.EqualError(t, err, "invalid JSON request body")
}

func TestGetModelFromJSONBodyRejectsNonStringModel(t *testing.T) {
	_, err := getModelFromJSONBody(routeJSONRequest(`{"model":123}`))
	require.EqualError(t, err, "field model must be a string")
}

func TestGetModelFromRequestUsesCachedEndpointModel(t *testing.T) {
	c := routeJSONRequest(`not json at all`)
	c.Set(contextKeyTaskPluginEndpointModel, ModelRequest{Model: "cached", Group: "g"})
	request, err := getModelFromRequest(c)
	require.NoError(t, err)
	require.Equal(t, ModelRequest{Model: "cached", Group: "g"}, *request)
}

func TestGetModelFromRequestReadsFormBody(t *testing.T) {
	body := "model=form-model&group=form-group"
	c, _ := gin.CreateTestContext(nil)
	request := &http.Request{
		Method:        http.MethodPost,
		URL:           &url.URL{Path: "/v1/chat/completions"},
		Header:        http.Header{"Content-Type": []string{"application/x-www-form-urlencoded"}},
		ContentLength: int64(len(body)),
		Body:          io.NopCloser(strings.NewReader(body)),
	}
	c.Request = request
	modelRequest, err := getModelFromRequest(c)
	require.NoError(t, err)
	require.Equal(t, "form-model", modelRequest.Model)
	require.Equal(t, "form-group", modelRequest.Group)
}

func TestRouteBenchBodyIsWellFormed(t *testing.T) {
	for _, size := range routeBenchSizes {
		body := routeBenchBody(size)
		require.Len(t, body, size)
		require.True(t, gjson.ValidBytes(body))
	}
}

var routeBenchSizes = []int{1 << 10, 128 << 10, 1 << 20}

// BenchmarkRouteStageDeepNesting measures the container stack on legal and
// truncated nesting. The two costs it has to keep bounded are the stack itself,
// one bit per open container, and the payload it reads.
func BenchmarkRouteStageDeepNesting(b *testing.B) {
	for _, depth := range []int{1 << 10, 1 << 16, 1 << 20} {
		for _, closed := range []bool{true, false} {
			body := routeDeepBody(depth, closed)
			name := fmt.Sprintf("depth=%d/closed=%t", depth, closed)
			b.Run(name, func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(body)))
				b.ResetTimer()
				for range b.N {
					scanRouteJSON(body)
				}
			})
		}
	}
}

// TestScanRouteJSONDefersDecoding checks that a field is decoded only once the
// payload is accepted and the value is kept. A refused or replaced field must
// not be decoded at all, so a body holding 96 KiB of discarded escaped text
// must cost about the same bytes as the same body with one short untaken value.
// An eager decode would allocate the 16 KiB of text the 96 KiB of escapes stand
// for, which the comparison cannot miss under any build.
func TestScanRouteJSONDefersDecoding(t *testing.T) {
	long := strings.Repeat(`\u0061`, 1<<14)
	short := `\u0061`
	cases := []struct {
		name      string
		withLong  string
		withShort string
	}{
		{
			name:      "repeated-model",
			withLong:  `{"model":"a","model":"` + long + `"}`,
			withShort: `{"model":"a","model":"` + short + `"}`,
		},
		{
			name:      "invalid-tail",
			withLong:  `{"model":"` + long + `"}x`,
			withShort: `{"model":"` + short + `"}x`,
		},
		{
			name:      "duplicate-group",
			withLong:  `{"model":"a","group":"g","group":"` + long + `"}`,
			withShort: `{"model":"a","group":"g","group":"` + short + `"}`,
		},
		{
			name:      "refused-group",
			withLong:  `{"group":"` + long + `","model":123}`,
			withShort: `{"group":"` + short + `","model":123}`,
		},
		{
			name:      "unrelated-key",
			withLong:  `{"` + long + `":"x","model":"a"}`,
			withShort: `{"` + short + `":"x","model":"a"}`,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			longBytes := routeJSONAllocatedBytes([]byte(testCase.withLong))
			shortBytes := routeJSONAllocatedBytes([]byte(testCase.withShort))
			// How a payload is scanned is what this checks, not how much the
			// runtime happens to allocate next to it, so the tolerance is set
			// well under the 16 KiB an eager decode of the discarded text costs.
			require.LessOrEqual(t, longBytes, shortBytes+1024,
				"96 KiB of discarded text cost %d B, a short one %d B: it was decoded", longBytes, shortBytes)
		})
	}
}

// routeJSONAllocatedBytes answers the bytes one scan and its modelRequest
// allocate, as the smallest total over a few runs: the payload is built outside
// the measurement, and the smallest run drops whatever other goroutines
// allocated meanwhile.
func routeJSONAllocatedBytes(payload []byte) uint64 {
	const iterations = 200
	smallest := ^uint64(0)
	for attempt := 0; attempt < 8; attempt++ {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		for range iterations {
			scanRouteJSON(payload).modelRequest()
		}
		runtime.ReadMemStats(&after)
		allocated := (after.TotalAlloc - before.TotalAlloc) / iterations
		if allocated < smallest {
			smallest = allocated
		}
	}
	return smallest
}

// BenchmarkRouteStageStorage measures the body read the entry cannot avoid:
// the payload arrives as a stream and has to be retained for the relay.
func BenchmarkRouteStageStorage(b *testing.B) {
	for _, size := range routeBenchSizes {
		body := routeBenchBody(size)
		b.Run(fmt.Sprintf("body=%dB", size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			next := routeBenchRunner(b, body)
			for range b.N {
				c := next()
				if _, err := common.GetBodyStorage(c); err != nil {
					b.Fatal(err)
				}
				common.CleanupBodyStorage(c)
			}
		})
	}
}

func BenchmarkRouteStageLegacyBodyParse(b *testing.B) {
	for _, size := range routeBenchSizes {
		body := routeBenchBody(size)
		b.Run(fmt.Sprintf("body=%dB", size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for range b.N {
				request, err := legacyGetModelFromJSONBody(body)
				if err != nil || request.Model != "gpt-4o" {
					b.Fatalf("unexpected result: %+v %v", request, err)
				}
			}
		})
	}
}

func BenchmarkRouteStageScanRouteJSON(b *testing.B) {
	for _, size := range routeBenchSizes {
		body := routeBenchBody(size)
		b.Run(fmt.Sprintf("body=%dB", size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for range b.N {
				request, err := scanRouteJSON(body).modelRequest()
				if err != nil || request.Model != "gpt-4o" {
					b.Fatalf("unexpected result: %+v %v", request, err)
				}
			}
		})
	}
}

func BenchmarkGetModelFromJSONBody(b *testing.B) {
	for _, size := range routeBenchSizes {
		body := routeBenchBody(size)
		b.Run(fmt.Sprintf("body=%dB", size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			next := routeBenchRunner(b, body)
			for range b.N {
				c := next()
				request, err := getModelFromJSONBody(c)
				if err != nil || request.Model != "gpt-4o" {
					b.Fatalf("unexpected result: %+v %v", request, err)
				}
				common.CleanupBodyStorage(c)
			}
		})
	}
}

func BenchmarkGetModelFromRequest(b *testing.B) {
	for _, size := range routeBenchSizes {
		body := routeBenchBody(size)
		b.Run(fmt.Sprintf("body=%dB", size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			next := routeBenchRunner(b, body)
			for range b.N {
				c := next()
				request, err := getModelFromRequest(c)
				if err != nil || request.Model != "gpt-4o" {
					b.Fatalf("unexpected result: %+v %v", request, err)
				}
				common.CleanupBodyStorage(c)
			}
		})
	}
}
