package mistral

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// mistralVibeCallSource tags a request as Vibe Code traffic. Mistral decides
// which monthly allowance a request draws from by reading the request body: a
// key issued on chat.mistral.ai still consumes the API allowance, and is
// rejected with "API budget exhausted" once that allowance is used up, unless
// the body carries this tag. The tag is ordinary request metadata, so the server
// attributes the request to the Vibe allowance whatever key it was sent with.
const mistralVibeCallSource = "vibe_code"

// mistralVibeCallType labels the call a Vibe session makes. The Vibe CLI sends
// "main_call" for its top-level agent and "subagent" for the agents it spawns; a
// relayed request is always a top-level call.
const mistralVibeCallType = "main_call"

const (
	mistralVibeCallSourceKey = "call_source"
	mistralVibeCallTypeKey   = "call_type"
)

// ApplyVibeAttribution rewrites the request metadata into the form Mistral
// accepts, and adds the metadata that makes the upstream attribute a request to
// the Vibe allowance when tagVibe is set. The server bills a request without the
// tag to the API allowance and rejects it once that allowance is spent, which is
// the state a Vibe Code plan reaches first. Vibe plan keys and API console keys
// share the mstrl_ prefix, so every plan key gets the tag.
//
// Mistral answers 422 to the whole request as soon as one metadata value is not
// a non-empty string, which is why every value is cleaned here rather than
// forwarded. A value the caller already set to a legal string wins, so a client
// that describes its own call keeps that description.
func ApplyVibeAttribution(request *dto.GeneralOpenAIRequest, tagVibe bool) (*dto.GeneralOpenAIRequest, error) {
	if request == nil {
		return nil, nil
	}
	metadata, err := sanitizeMistralMetadata(request.Metadata)
	if err != nil {
		return nil, err
	}
	if tagVibe {
		metadata = withVibeTags(metadata)
	}
	request.Metadata, err = encodeMistralMetadata(metadata)
	if err != nil {
		return nil, err
	}
	return request, nil
}

// tagsVibeAllowance reports whether a request of this channel is tagged for the
// Vibe allowance: a Mistral plan key on a channel that has not turned the tag
// off.
func tagsVibeAllowance(info *relaycommon.RelayInfo) bool {
	return info != nil && info.ChannelMeta != nil &&
		info.ChannelSetting.UsesMistralVibeAttribution() &&
		isMistralPlanAPIKey(info.ApiKey)
}

// sanitizeMistralMetadata is the metadata table Mistral accepts: every value is
// a non-empty string. A member of another type keeps the JSON text of its value,
// so an object keeps every member and a number keeps every digit; a null and an
// empty string are dropped. A table with nothing left is nil.
func sanitizeMistralMetadata(raw json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var members map[string]json.RawMessage
	if err := common.Unmarshal(raw, &members); err != nil {
		return nil, err
	}
	metadata := make(map[string]string, len(members))
	for key, member := range members {
		if text, ok := mistralMetadataValue(member); ok {
			metadata[key] = text
		}
	}
	if len(metadata) == 0 {
		return nil, nil
	}
	return metadata, nil
}

// mistralMetadataValue is one metadata value in the form Mistral accepts, and
// whether the member survives. A JSON string survives with its text unless it is
// empty; every other value survives as its own JSON text, which is the string
// json.Marshal would produce for it but without the float64 round trip that
// would rewrite the digits of a large number. A null reads as an empty string,
// so it is dropped with one.
func mistralMetadataValue(member json.RawMessage) (string, bool) {
	var text string
	if err := common.Unmarshal(member, &text); err == nil {
		return text, text != ""
	}
	return string(member), true
}

// withVibeTags adds the two allowance tags to a cleaned metadata table. The
// upstream reads their presence and not their value, so a table that lost an
// illegal tag value here gets the legal one back.
func withVibeTags(metadata map[string]string) map[string]string {
	if metadata == nil {
		metadata = make(map[string]string, 2)
	}
	if _, exists := metadata[mistralVibeCallSourceKey]; !exists {
		metadata[mistralVibeCallSourceKey] = mistralVibeCallSource
	}
	if _, exists := metadata[mistralVibeCallTypeKey]; !exists {
		metadata[mistralVibeCallTypeKey] = mistralVibeCallType
	}
	return metadata
}

// encodeMistralMetadata renders a cleaned metadata table as the request member.
// A table with nothing in it is nil, so the caller never sends an empty object.
func encodeMistralMetadata(metadata map[string]string) (json.RawMessage, error) {
	if len(metadata) == 0 {
		return nil, nil
	}
	encoded, err := common.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// attributedRequest cleans the request metadata and tags it for the Vibe
// allowance when the channel asks for the tag. Both request conversions use it,
// so a Claude-format request is attributed like a chat one and reaches the
// upstream in the form Mistral accepts either way.
func attributedRequest(request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) (*dto.GeneralOpenAIRequest, error) {
	return ApplyVibeAttribution(request, tagsVibeAllowance(info))
}

// isMistralPlanAPIKey reports whether the key is a Mistral plan key. Both the
// Vibe Code plan key and the API console key of a plan carry the same prefix.
func isMistralPlanAPIKey(apiKey string) bool {
	return strings.HasPrefix(strings.TrimSpace(apiKey), mistralVibeAPIKeyPrefix)
}
