package mistral

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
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
// accepts, and writes the metadata that makes the upstream bill the request to
// the ledger it draws from. tagVibe selects the Vibe allowance: the two tags are
// added, and a tag the client wrote is replaced when its value is one Mistral
// rejects. Otherwise the tags are removed, because a request on the API
// allowance must reach the upstream without them or it is billed to the Vibe
// one and refused with "API budget exhausted" once that is spent.
//
// Vibe plan keys and API console keys share the mstrl_ prefix, so the caller
// decides by ledger rather than by key shape.
//
// Mistral answers 422 to the whole request as soon as one metadata value is not
// a non-empty string, which is why every value is cleaned here rather than
// forwarded. A legal value the caller already set wins, so a client that
// describes its own call keeps that description.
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
	} else {
		metadata = withoutVibeTags(metadata)
	}
	request.Metadata, err = encodeMistralMetadata(metadata)
	if err != nil {
		return nil, err
	}
	return request, nil
}

// tagsVibeAllowance reports whether a request of this channel is tagged for the
// Vibe allowance: a request whose ledger is that allowance. The ledger is the
// one the channel pinned, or for an auto channel the one the selector picked for
// this request. It is the single decision the conversion and the forwarded body
// both read, so a request can never carry a tag on one ledger and not the other.
func tagsVibeAllowance(info *relaycommon.RelayInfo) bool {
	return requestBodyLedger(info) == bodyLedgerVibe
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

// withoutVibeTags drops the two allowance tags from a cleaned metadata table, so
// the request draws from the API allowance. A table with nothing left is nil,
// which the caller does not write at all.
func withoutVibeTags(metadata map[string]string) map[string]string {
	if len(metadata) == 0 {
		return nil
	}
	delete(metadata, mistralVibeCallSourceKey)
	delete(metadata, mistralVibeCallTypeKey)
	if len(metadata) == 0 {
		return nil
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
// allowance when the request draws from that ledger. Both request conversions
// use it, so a Claude-format request is attributed like a chat one and reaches
// the upstream in the form Mistral accepts either way. The ledger is read from
// the process state when the channel leaves the choice to the relay.
//
// On the Vibe ledger the request picture of a Vibe CLI call is filled in as
// well: the session identity and the launch context a non-Vibe client does not
// know. Every field the client already wrote keeps its value.
func attributedRequest(c *gin.Context, request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) (*dto.GeneralOpenAIRequest, error) {
	if request == nil {
		return nil, nil
	}
	if info != nil && !info.IsChannelTest && tagsVibeAllowance(info) {
		profile := buildVibeRequestMetadata(c, request, info)
		merged, err := mergeMistralMetadata(request.Metadata, profile)
		if err != nil {
			return nil, err
		}
		request.Metadata = merged
	}
	return ApplyVibeAttribution(request, tagsVibeAllowance(info))
}
