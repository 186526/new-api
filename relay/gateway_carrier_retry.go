package relay

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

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
