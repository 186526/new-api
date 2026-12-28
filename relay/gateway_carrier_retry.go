package relay

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// carrierRefusal names the upstream refusals a gateway carrier can cause: the
// signatures a gateway sealed for another protocol are meaningless to the
// upstream that reads them next, so the retry without them is the recovery.
type carrierRefusal int

const (
	carrierRefusalNone carrierRefusal = iota
	carrierRefusalGeminiSignature
	carrierRefusalClaudeConversation
)

// carrierRefusalKey marks an attempt that already ran without its carriers, so
// a second refusal is answered to the client instead of retried again.
const carrierRefusalKey = "gateway_carrier_stripped"

// classifyCarrierRefusal reads a failed attempt's error body.
func classifyCarrierRefusal(c *gin.Context, apiErr *types.NewAPIError) carrierRefusal {
	if c.GetBool(carrierRefusalKey) || apiErr == nil {
		return carrierRefusalNone
	}
	var body []byte
	if apiErr.RelayError != nil {
		if encoded, err := common.Marshal(apiErr.RelayError); err == nil {
			body = encoded
		}
	}
	if len(body) == 0 {
		return carrierRefusalNone
	}
	text := strings.ToLower(string(body))
	switch {
	case strings.Contains(text, "invalid thought signature"), strings.Contains(text, "thought_signature"):
		if requestBodyMentionsCarrier(c) {
			return carrierRefusalGeminiSignature
		}
	case strings.Contains(text, "different conversation"):
		if requestBodyMentionsCarrier(c) {
			return carrierRefusalClaudeConversation
		}
	}
	return carrierRefusalNone
}

// requestBodyMentionsCarrier reports whether the request being sent carries a
// value the gateway sealed. A client's own invalid signature is never masked,
// so a request without one is not retried.
func requestBodyMentionsCarrier(c *gin.Context) bool {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false
	}
	body, err := storage.Bytes()
	if err != nil {
		return false
	}
	return bytes.Contains(body, []byte(dto.GatewayEnvelopePrefix))
}

// IsCarrierRefusal answers for the retry decision: the attempt failed because
// of a carrier the gateway wrote into a request for another protocol, and one
// retry without carriers is the recovery. The client's own values are never
// stripped, and a second refusal is answered instead of retried again.
func IsCarrierRefusal(c *gin.Context, apiErr *types.NewAPIError) bool {
	refusal := classifyCarrierRefusal(c, apiErr)
	if refusal == carrierRefusalNone {
		return false
	}
	c.Set(carrierRefusalKey, true)
	return true
}

// StripCarrierFromRequest rewrites the request body kept in storage so the
// retry a refusal asked for leaves without the gateway's carriers. The next
// attempt reads the storage again, so this is the one place the recovery can
// take effect. It reports false when the body names no carrier or cannot be
// read, and then the retry sends the same body and its refusal is answered.
func StripCarrierFromRequest(c *gin.Context) bool {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false
	}
	body, err := storage.Bytes()
	if err != nil || !bytes.Contains(body, []byte(dto.GatewayEnvelopePrefix)) {
		return false
	}
	rewritten, changed := stripCarriersFromBody(body)
	if !changed {
		return false
	}
	replacement, err := common.CreateBodyStorage(rewritten)
	if err != nil {
		return false
	}
	c.Set(common.KeyBodyStorage, replacement)
	c.Set(common.KeyRawBodyStorage, replacement)
	c.Set(common.KeyRequestBody, nil)
	reader, err := replacement.NewReader()
	if err != nil {
		return false
	}
	c.Request.Body = reader
	c.Request.ContentLength = replacement.Size()
	c.Request.GetBody = replacement.NewReader
	return true
}

// stripCarriersFromBody removes gateway carriers from a Chat, Responses,
// Gemini or Claude request body. A carrier is recognised by the envelope prefix only, so
// a value the client or the upstream wrote is never touched.
func stripCarriersFromBody(body []byte) ([]byte, bool) {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(body, &document); err != nil {
		return body, false
	}
	changed := false
	for _, member := range []string{"messages", "input", "contents"} {
		raw, ok := document[member]
		if !ok || !bytes.Contains(raw, []byte(dto.GatewayEnvelopePrefix)) {
			continue
		}
		rewritten, itemsChanged := stripCarrierItems(raw)
		if itemsChanged {
			document[member] = rewritten
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	rewritten, err := json.Marshal(document)
	if err != nil {
		return body, false
	}
	return rewritten, true
}

func stripCarrierItems(raw json.RawMessage) (json.RawMessage, bool) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return raw, false
	}
	changed := false
	for index, item := range items {
		if !bytes.Contains(item, []byte(dto.GatewayEnvelopePrefix)) {
			continue
		}
		rewritten, itemChanged := stripCarrierItem(item)
		if itemChanged {
			items[index] = rewritten
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	rewritten, err := json.Marshal(items)
	if err != nil {
		return raw, false
	}
	return rewritten, true
}

// stripCarrierItem removes the carriers one message or input item holds:
// reasoning_details on Chat, encrypted_content and a sealed thoughtSignature on
// Responses, and redacted_thinking blocks on Claude.
func stripCarrierItem(item json.RawMessage) (json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(item, &fields); err != nil {
		return item, false
	}
	changed := false
	if details, ok := fields["reasoning_details"]; ok {
		stripped := relayconvert.StripChatCarrier(details)
		if !bytes.Equal(stripped, details) {
			// A list that held only carriers strips to nil, which would fail to
			// marshal as a RawMessage and make this function report no change;
			// the member is removed instead.
			if len(stripped) == 0 {
				delete(fields, "reasoning_details")
			} else {
				fields["reasoning_details"] = stripped
			}
			changed = true
		}
	}
	if encrypted, ok := fields["encrypted_content"]; ok {
		var value string
		if json.Unmarshal(encrypted, &value) == nil && strings.HasPrefix(value, dto.GatewayEnvelopePrefix) {
			delete(fields, "encrypted_content")
			changed = true
		}
	}
	if signature, ok := fields["thoughtSignature"]; ok {
		var value string
		if json.Unmarshal(signature, &value) == nil && strings.HasPrefix(value, dto.GatewayEnvelopePrefix) {
			replacement, err := json.Marshal(relayconvert.AntigravityThoughtSignatureMarker)
			if err == nil {
				fields["thoughtSignature"] = replacement
				changed = true
			}
		}
	}
	if content, ok := fields["content"]; ok && bytes.Contains(content, []byte(dto.GatewayEnvelopePrefix)) {
		if stripped, contentChanged := stripCarrierParts(content); contentChanged {
			fields["content"] = stripped
			changed = true
		}
	}
	if parts, ok := fields["parts"]; ok && bytes.Contains(parts, []byte(dto.GatewayEnvelopePrefix)) {
		if stripped, partsChanged := stripGeminiParts(parts); partsChanged {
			fields["parts"] = stripped
			changed = true
		}
	}
	if !changed {
		return item, false
	}
	rewritten, err := json.Marshal(fields)
	if err != nil {
		return item, false
	}
	return rewritten, true
}

func stripGeminiParts(raw json.RawMessage) (json.RawMessage, bool) {
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return raw, false
	}
	changed := false
	for _, part := range parts {
		var signature string
		if json.Unmarshal(part["thoughtSignature"], &signature) == nil && strings.HasPrefix(signature, dto.GatewayEnvelopePrefix) {
			delete(part, "thoughtSignature")
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	updated, err := json.Marshal(parts)
	return updated, err == nil
}

// stripCarrierParts removes redacted_thinking blocks whose data is a gateway
// carrier. Native thinking blocks keep their place, so the conversation an
// upstream binds its own signatures to is unchanged.
func stripCarrierParts(content json.RawMessage) (json.RawMessage, bool) {
	var parts []json.RawMessage
	if err := json.Unmarshal(content, &parts); err != nil {
		return content, false
	}
	kept := make([]json.RawMessage, 0, len(parts))
	changed := false
	for _, part := range parts {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(part, &fields); err != nil {
			kept = append(kept, part)
			continue
		}
		if isCarrierPart(fields) {
			changed = true
			continue
		}
		kept = append(kept, part)
	}
	if !changed {
		return content, false
	}
	rewritten, err := json.Marshal(kept)
	if err != nil {
		return content, false
	}
	return rewritten, true
}

func isCarrierPart(fields map[string]json.RawMessage) bool {
	var blockType, data string
	if json.Unmarshal(fields["type"], &blockType) != nil || blockType != "redacted_thinking" {
		return false
	}
	return json.Unmarshal(fields["data"], &data) == nil && strings.HasPrefix(data, dto.GatewayEnvelopePrefix)
}
