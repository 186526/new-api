package antigravity

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
)

const (
	envelopeUserAgent = "antigravity"
	requestTypeAgent  = "agent"
)

// cascadeNameSpace and trajectoryNameSpace are two fixed UUIDv5 name spaces.
// They keep the two identifiers in disjoint derivation spaces, so a cascade
// value can never be mistaken for a trajectory value of the same seed.
var (
	cascadeNameSpace    = uuid.MustParse("9b2f3c64-1a7d-5e18-8c05-6d4b7a91e2f3")
	trajectoryNameSpace = uuid.MustParse("2d8e1f47-3b90-4c62-a1d5-90f8e6c3b714")
)

// requestSeed identifies one inbound conversation: the channel, the calling
// client's token and the opening message. Deriving from it keeps the cascade
// stable across turns without storing anything, while one client's conversations
// never share a cascade with another's.
type requestSeed struct {
	channelID     int
	clientTokenID int
	fingerprint   string
}

func (seed requestSeed) name() string {
	return fmt.Sprintf("antigravity/cascade/v1|%d|%d|%s", seed.channelID, seed.clientTokenID, seed.fingerprint)
}

// cascadeID is the conversation UUID. Every turn of the same conversation
// derives the same value, and a retry of one turn reuses it.
func (seed requestSeed) cascadeID() string {
	return uuid.NewSHA1(cascadeNameSpace, []byte(seed.name())).String()
}

// trajectoryID is fresh for every transmission: the nonce carries the entropy,
// the name space is what keeps the value apart from the cascade.
func (seed requestSeed) trajectoryID(nonce string) string {
	return uuid.NewSHA1(trajectoryNameSpace, []byte(seed.name()+"/"+nonce)).String()
}

type requestIdentity struct {
	cascadeID        string
	trajectoryID     string
	stepCount        int
	unixMilli        int64
	modelEnum        string
	modelDisplayName string
}

type requestOptions struct {
	settings                   dto.ChannelSettings
	configuredThoughtSignature bool
	seed                       requestSeed
}

func buildRequestBody(modelName, projectID string, request *dto.GeminiChatRequest, options requestOptions) ([]byte, error) {
	return encodeRequest(modelName, projectID, request, requestMetadata{
		requestOptions: options,
		identity:       newRequestIdentity(modelName, request, options.seed),
	})
}

func newRequestIdentity(modelName string, request *dto.GeminiChatRequest, seed requestSeed) requestIdentity {
	return requestIdentity{
		cascadeID:        seed.cascadeID(),
		trajectoryID:     seed.trajectoryID(uuid.NewString()),
		stepCount:        inboundStepCount(request),
		unixMilli:        time.Now().UnixMilli(),
		modelEnum:        service.AntigravityModelEnum(seed.channelID, modelName),
		modelDisplayName: service.AntigravityModelDisplayName(seed.channelID, modelName),
	}
}

// inboundStepCount is the number of entries the client already sent minus one,
// floored at zero: the first turn of a conversation is step 0 and its request
// carries step number 1. It is exact for a first turn and undercounts a later
// one, because the client's step counter also advances on tool calls and
// system checkpoints that never appear in contents.
func inboundStepCount(request *dto.GeminiChatRequest) int {
	if request == nil || len(request.Contents) == 0 {
		return 0
	}
	return len(request.Contents) - 1
}

func (identity requestIdentity) requestID() string {
	return fmt.Sprintf("%s/%s/%d/%s/%d", requestTypeAgent, identity.cascadeID, identity.unixMilli, identity.trajectoryID, identity.stepCount+1)
}

func (identity requestIdentity) labels(modelName string) map[string]string {
	base, _ := modelname.SplitLevel(modelName)
	claude := strings.HasPrefix(base, "claude-")
	labels := map[string]string{
		"cascade_id":               identity.cascadeID,
		"last_step_index":          strconv.Itoa(identity.stepCount),
		"request_id":               identity.trajectoryID + "-0",
		"root_cascade_id":          identity.cascadeID,
		"trajectory_id":            identity.trajectoryID,
		"trajectory_source":        "CORTEX_TRAJECTORY_SOURCE_CLI",
		"used_claude":              strconv.FormatBool(claude),
		"used_claude_conservative": "false",
		"used_non_gemini_model":    strconv.FormatBool(!strings.HasPrefix(base, "gemini-")),
	}
	if identity.modelEnum != "" {
		labels["model_enum"] = identity.modelEnum
	}
	return labels
}

// modelDisplayNameOr returns the human name the upstream published for this
// model, or the wire id when the catalog has no entry. The impersonation
// envelope names the display name ("Gemini 4 Neon (Medium)"); tier 0 and a cold
// catalog therefore behave exactly as before.
func (identity requestIdentity) modelDisplayNameOr(wireModel string) string {
	if identity.modelDisplayName != "" {
		return identity.modelDisplayName
	}
	return wireModel
}

// sessionID is the cascade UUID's FNV-1a 64-bit hash as a signed decimal, which
// is what agy sends. It depends only on the cascade, so it stays identical for
// every turn of a conversation.
func sessionID(cascadeID string) string {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(cascadeID))
	return strconv.FormatInt(int64(hash.Sum64()), 10)
}

// conversationFingerprint is the opening text of the inbound conversation. It is
// the only content-derived part of the cascade seed, so it must stay bounded and
// free of per-turn state: a later turn re-sends the same opening message.
func conversationFingerprint(request *dto.GeminiChatRequest) string {
	if request == nil {
		return ""
	}
	for _, content := range request.Contents {
		if content.Role != "user" && content.Role != "" {
			continue
		}
		for _, part := range content.Parts {
			if part.Text != "" {
				return part.Text
			}
		}
	}
	return ""
}

// carriedFingerprint prefers the opening text request preprocessing read from
// the body the client sent. Eviction replaces the earliest images with text, so
// an image-only opening turn would otherwise read its placeholder as the
// fingerprint and move the whole conversation onto a new cascade, which the
// upstream reads as a new session and loses its prompt cache over. A nil
// pointer means preprocessing left the text alone.
func carriedFingerprint(info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) string {
	if info != nil && info.ConversationFingerprint != nil {
		return *info.ConversationFingerprint
	}
	return conversationFingerprint(request)
}

func geminiRequestFromValue(value any) (*dto.GeminiChatRequest, error) {
	request, ok := value.(*dto.GeminiChatRequest)
	if !ok || request == nil {
		return nil, fmt.Errorf("antigravity channel: expected Gemini generateContent request, got %T", value)
	}
	return request, nil
}

// ConversationFingerprint exposes the adaptor's walk to other packages so a
// client-side reader can be pinned to the same shape in a parity test.
func ConversationFingerprint(request *dto.GeminiChatRequest) string {
	return conversationFingerprint(request)
}
