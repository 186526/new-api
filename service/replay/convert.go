package replay

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

func sourceProtocol(path string) string {
	path = common.NormalizeRelayPath(path)
	switch path {
	case "/v1/chat/completions":
		return string(types.RelayFormatOpenAI)
	case "/v1/messages":
		return types.RelayFormatClaude
	case "/responses", "/v1/responses":
		return types.RelayFormatOpenAIResponses
	}
	if (strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/")) && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")) {
		return types.RelayFormatGemini
	}
	return ""
}

func requestFor(protocol string) dto.Request {
	switch types.RelayFormat(protocol) {
	case types.RelayFormatOpenAI:
		return &dto.GeneralOpenAIRequest{}
	case types.RelayFormatOpenAIResponses:
		return &dto.OpenAIResponsesRequest{}
	case types.RelayFormatClaude:
		return &dto.ClaudeRequest{}
	case types.RelayFormatGemini:
		return &dto.GeminiChatRequest{}
	}
	return nil
}

func supported(protocol string) bool { return requestFor(protocol) != nil }

// Convert operates only on the structural projection. It has no media sources,
// original request context, hook runtime, channel overrides or billing session.
func Convert(ctx context.Context, snap Snapshot, result *Result, options *convmeta.Options) (json.RawMessage, error) {
	request := requestFor(sourceProtocol(snap.Path))
	if request == nil || snap.MetadataOnly || !supported(result.Protocol) {
		return nil, ErrInvalid
	}
	if err := json.Unmarshal(snap.Input, request); err != nil {
		return nil, ErrInvalid
	}
	request.SetModelName(result.Model)
	meta := &convmeta.Values{
		OriginModelName: snap.Model, UpstreamModelName: result.Model, ChannelID: result.ChannelID,
		IsStream:            gjson.GetBytes(snap.Input, "stream").Bool() || strings.HasSuffix(snap.Path, ":streamGenerateContent"),
		ChannelMetaAttached: true, Options: options,
	}
	converted, err := relayconvert.ConvertRequest(ctx, meta, types.RelayFormat(result.Protocol), request)
	if err != nil {
		var loss *types.ConversionLossError
		if errors.As(err, &loss) {
			result.Diagnostics = diagnosticCodes(loss.Diagnostics)
		}
		return nil, err
	}
	result.Diagnostics = diagnosticCodes(converted.Diagnostics)
	body, err := json.Marshal(converted.Value)
	if err != nil {
		return nil, err
	}
	body, err = Sanitize(body)
	if err != nil {
		return nil, err
	}
	result.ToolSchema, result.ToolCount = toolSchema(body)
	return body, nil
}

func diagnosticCodes(diagnostics []types.ConversionDiagnostic) []string {
	var codes []string
	for _, diagnostic := range diagnostics[:min(len(diagnostics), 16)] {
		codes = append(codes, diagnostic.Code)
	}
	return codes
}

func toolSchema(body []byte) (string, int) {
	tools := gjson.GetBytes(body, "tools")
	if !tools.Exists() {
		return "", 0
	}
	count := 0
	tools.ForEach(func(_, tool gjson.Result) bool {
		declarations := tool.Get("functionDeclarations")
		if declarations.IsArray() {
			count += len(declarations.Array())
		} else {
			count++
		}
		return true
	})
	return fmt.Sprintf("%x", sha256.Sum256([]byte(tools.Raw))), count
}

func compareFields(before, after []byte) []string {
	oldFields := gjson.ParseBytes(before).Map()
	current := gjson.ParseBytes(after).Map()
	var fields []string
	for key, prior := range oldFields {
		if prior.Raw != current[key].Raw {
			fields = append(fields, key)
		}
	}
	for key := range current {
		if _, ok := oldFields[key]; !ok {
			fields = append(fields, key)
		}
	}
	slices.Sort(fields)
	return fields
}

func compare(ctx context.Context, host Host, snap Snapshot, attempt Attempt) Result {
	result := Result{ChannelID: attempt.ChannelID, SnapshotID: snap.ID, Model: attempt.Model, Protocol: attempt.Protocol, CapturedStatus: attempt.Status, Terminal: "unobserved"}
	if result.Model == "" {
		result.Model = snap.Model
	}
	options := host.Options(ctx, attempt.ChannelID)
	var input baselineInput
	path := os.Getenv("GATEWAY_REPLAY_BASELINE")
	if path != "" {
		// Both builds use the same resolved model-specific options.
		input = newBaselineInput(snap, result, options)
		options = input.Options.values()
	}
	body, err := Convert(ctx, snap, &result, options)
	if err == nil {
		result.Status = 200
		host.Project(ctx, &result, body)
	} else {
		result.Error = "conversion_failed"
	}
	result.Stream, err = syntheticStream(ctx, result.Protocol, sourceProtocol(snap.Path), options)
	if err != nil && result.Error == "" {
		result.Error = "stream_conversion_failed"
	}
	if len(attempt.Converted) != 0 {
		result.CapturedToolSchema, _ = toolSchema(attempt.Converted)
		captured := Result{Protocol: result.Protocol, Model: result.Model}
		host.Project(ctx, &captured, attempt.Converted)
		result.CapturedProjectedQuota = captured.ProjectedQuota
		if body != nil {
			result.ChangedFields = compareFields(attempt.Converted, body)
			changed := len(result.ChangedFields) > 0
			result.Changed = &changed
		}
	} else if path == "" {
		result.Error = "baseline_missing"
	}
	if path != "" {
		result.Version = input.compareVersion(ctx, path, host, candidate{result, body})
		if result.Version.Error != "" && result.Error == "" {
			result.Error = result.Version.Error
		}
	}
	return result
}
