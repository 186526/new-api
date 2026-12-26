package mistral

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

const (
	mistralVibeCallSource    = "vibe_code"
	mistralVibeCallType      = mistralVibeCallTypeMain
	mistralVibeCallSourceKey = "call_source"
	mistralVibeCallTypeKey   = "call_type"
)

// ApplyVibeAttribution keeps non-empty client metadata, fills missing tags for
// a Vibe request, and removes both tags for an API request.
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

// Use the same per-attempt ledger for the profile and final serialization.
func attributedRequest(c *gin.Context, request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo, ledger bodyLedger) (*dto.GeneralOpenAIRequest, error) {
	if request == nil {
		return nil, nil
	}
	if ledger == bodyLedgerVibe {
		profile := buildVibeRequestMetadata(c, request, info)
		merged, err := mergeMistralMetadata(request.Metadata, profile)
		if err != nil {
			return nil, err
		}
		request.Metadata = merged
	}
	return ApplyVibeAttribution(request, ledger == bodyLedgerVibe)
}
