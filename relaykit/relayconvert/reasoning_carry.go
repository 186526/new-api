package relayconvert

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/carry"
)

// ChatCarrier reads the gateway reasoning carrier a Chat history parked in a
// reasoning_details entry. It reports false when no entry carries one, so the
// caller can use the native field instead.
func ChatCarrier(details json.RawMessage) (string, bool) {
	return carry.CarrierOfChatDetails(details)
}

// StripChatCarrier removes the gateway reasoning carrier from a Chat
// reasoning_details value. A value that holds only the carrier becomes nil.
func StripChatCarrier(details json.RawMessage) json.RawMessage {
	return carry.StripChatDetails(details)
}

// WriteChatCarrier replaces the gateway reasoning carrier in a Chat
// reasoning_details value, or appends the entry when the list holds none. It
// reports false for a value that is not a JSON array, so an unreadable value is
// left alone.
func WriteChatCarrier(details json.RawMessage, value string) (json.RawMessage, bool) {
	return carry.WriteChatDetails(details, value)
}

// ClaudeCarrier reads the gateway reasoning carrier a Claude history parked in
// a redacted_thinking block.
func ClaudeCarrier(messages []dto.ClaudeMessage) (string, bool) {
	return carry.CarrierOfClaudeRedacted(messages)
}
