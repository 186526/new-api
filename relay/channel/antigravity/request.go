package antigravity

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/google/uuid"
)

const (
	envelopeUserAgent = "antigravity"
	requestTypeAgent  = "agent"
)

type requestIdentity struct {
	id        string
	unixMilli int64
}

type requestOptions struct {
	settings                   dto.ChannelSettings
	configuredThoughtSignature bool
}

func buildRequestBody(modelName, projectID string, request *dto.GeminiChatRequest, options requestOptions) ([]byte, error) {
	return encodeRequest(modelName, projectID, request, requestMetadata{
		requestOptions: options,
		identity:       requestIdentity{id: uuid.NewString(), unixMilli: time.Now().UnixMilli()},
	})
}

func (identity requestIdentity) requestID() string {
	return fmt.Sprintf("%s/%s/%d/%s/1", requestTypeAgent, identity.id, identity.unixMilli, identity.id)
}

func (identity requestIdentity) labels(modelName string) map[string]string {
	base, _ := modelname.SplitLevel(modelName)
	claude := strings.HasPrefix(base, "claude-")
	return map[string]string{
		"cascade_id":               identity.id,
		"last_step_index":          "0",
		"model_enum":               modelname.ModelEnum(modelName),
		"request_id":               identity.id + "-0",
		"root_cascade_id":          identity.id,
		"trajectory_id":            identity.id,
		"trajectory_source":        "CORTEX_TRAJECTORY_SOURCE_CLI",
		"used_claude":              strconv.FormatBool(claude),
		"used_claude_conservative": "false",
		"used_non_gemini_model":    strconv.FormatBool(!strings.HasPrefix(base, "gemini-")),
	}
}

func sessionID(request *dto.GeminiChatRequest) string {
	hash := fnv.New64a()
	for _, content := range request.Contents {
		if content.Role != "user" && content.Role != "" {
			continue
		}
		for _, part := range content.Parts {
			if part.Text != "" {
				_, _ = hash.Write([]byte(part.Text))
				return strconv.FormatInt(int64(hash.Sum64()), 10)
			}
		}
	}
	return strconv.FormatInt(int64(hash.Sum64()), 10)
}

func geminiRequestFromValue(value any) (*dto.GeminiChatRequest, error) {
	request, ok := value.(*dto.GeminiChatRequest)
	if !ok || request == nil {
		return nil, fmt.Errorf("antigravity channel: expected Gemini generateContent request, got %T", value)
	}
	return request, nil
}
