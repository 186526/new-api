package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/186526/new-api/common"
)

type upstreamErrorEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

// errNoUpstreamFrame is the failure of an upstream that accepted the request and
// then wrote no data frame at all. It is refused like a first frame that cannot
// be read: there is no answer to start, so the stream must not be closed with a
// fabricated one.
var errNoUpstreamFrame = errors.New("antigravity upstream wrote no readable frame")

func upstreamError(raw []byte) error {
	var payload upstreamErrorEnvelope
	if err := common.Unmarshal(raw, &payload); err != nil || payload.Message == "" {
		return fmt.Errorf("antigravity upstream error: %s", strings.TrimSpace(string(raw)))
	}
	status := payload.Status
	if status == "" {
		status = fmt.Sprintf("code=%d", payload.Code)
	}
	return fmt.Errorf("antigravity upstream error: %s: %s", status, payload.Message)
}

// statedFailure reports the failure a frame or a response states outright: a
// top-level error, an explicit error envelope type, or an error member. An
// explicit envelope names the failure even when the member is empty, so a
// response.failed frame without details still ends the answer as failed.
func statedFailure(fields map[string]json.RawMessage) (error, bool) {
	if kind := statusOf(fields["type"]); kind == "response.failed" || kind == "error" {
		if member, ok := fields["error"]; ok && isPresentJSON(member) {
			return upstreamError(member), true
		}
		if nested, ok := fields["response"]; ok && isPresentJSON(nested) {
			var inner map[string]json.RawMessage
			if common.Unmarshal(nested, &inner) == nil {
				if member, ok := inner["error"]; ok && isPresentJSON(member) {
					return upstreamError(member), true
				}
			}
		}
		return fmt.Errorf("antigravity channel: upstream reported an error frame"), true
	}
	if member, ok := fields["error"]; ok && isPresentJSON(member) {
		return upstreamError(member), true
	}
	return nil, false
}

func statusOf(raw json.RawMessage) string {
	if !isPresentJSON(raw) {
		return ""
	}
	var value string
	if err := common.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}

func invalidFrame(member string, err error) error {
	return fmt.Errorf("antigravity channel: invalid frame member %s: %w", member, err)
}
