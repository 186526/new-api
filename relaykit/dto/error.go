package dto

import (
	"encoding/json"
	"fmt"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

//type OpenAIError struct {
//	Message string `json:"message"`
//	Type    string `json:"type"`
//	Param   string `json:"param"`
//	Code    any    `json:"code"`
//}

type OpenAIErrorWithStatusCode struct {
	Error      types.OpenAIError `json:"error"`
	StatusCode int               `json:"status_code"`
	LocalError bool
}

// GeneralErrorResponse covers the error bodies of every upstream protocol.
// Message and Detail stay raw so a body such as Mistral's
// {"message":{"detail":[{"loc":["body","temperature"],...}]}} still decodes
// and its field-level detail reaches the client.
type GeneralErrorResponse struct {
	Error    json.RawMessage `json:"error"`
	Message  json.RawMessage `json:"message"`
	Msg      string          `json:"msg"`
	Err      string          `json:"err"`
	ErrorMsg string          `json:"error_msg"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Detail   json.RawMessage `json:"detail,omitempty"`
	Header   struct {
		Message string `json:"message"`
	} `json:"header"`
	Response struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"response"`
}

type validationDetailItem struct {
	Loc []any  `json:"loc"`
	Msg string `json:"msg"`
}

func (e GeneralErrorResponse) TryToOpenAIError() *types.OpenAIError {
	var openAIError types.OpenAIError
	if len(e.Error) > 0 {
		err := kitutil.Unmarshal(e.Error, &openAIError)
		if err == nil && openAIError.Message != "" {
			return &openAIError
		}
	}
	return nil
}

func (e GeneralErrorResponse) ToMessage() string {
	if len(e.Error) > 0 {
		switch kitutil.GetJsonType(e.Error) {
		case "object":
			var openAIError types.OpenAIError
			err := kitutil.Unmarshal(e.Error, &openAIError)
			if err == nil && openAIError.Message != "" {
				return openAIError.Message
			}
		case "string":
			var msg string
			err := kitutil.Unmarshal(e.Error, &msg)
			if err == nil && msg != "" {
				return msg
			}
		case "null":
			return ""
		default:
			return string(e.Error)
		}
	}
	if message := formatErrorMessage(e.Message); message != "" {
		return message
	}
	if e.Msg != "" {
		return e.Msg
	}
	if e.Err != "" {
		return e.Err
	}
	if e.ErrorMsg != "" {
		return e.ErrorMsg
	}
	if detail := formatValidationDetail(e.Detail); detail != "" {
		return detail
	}
	if e.Header.Message != "" {
		return e.Header.Message
	}
	if e.Response.Error.Message != "" {
		return e.Response.Error.Message
	}
	return ""
}

// formatErrorMessage reads the top-level message field. Besides a plain
// string it accepts an object carrying detail (Mistral) or message.
func formatErrorMessage(raw json.RawMessage) string {
	switch kitutil.GetJsonType(raw) {
	case "string":
		return kitutil.JsonRawMessageToString(raw)
	case "object":
		var fields map[string]json.RawMessage
		if err := kitutil.Unmarshal(raw, &fields); err != nil {
			return ""
		}
		if detail, ok := fields["detail"]; ok {
			if text := formatValidationDetail(detail); text != "" {
				return text
			}
		}
		if message, ok := fields["message"]; ok {
			if text := formatValidationDetail(message); text != "" {
				return text
			}
		}
	}
	return ""
}

// formatValidationDetail renders FastAPI-style validation details as
// "field.path: reason", joining several entries with "; ".
func formatValidationDetail(raw json.RawMessage) string {
	switch kitutil.GetJsonType(raw) {
	case "string":
		return kitutil.JsonRawMessageToString(raw)
	case "array":
		var items []validationDetailItem
		if err := kitutil.Unmarshal(raw, &items); err != nil {
			return ""
		}
		parts := make([]string, 0, len(items))
		for _, item := range items {
			reason := strings.TrimSpace(item.Msg)
			field := validationFieldPath(item.Loc)
			switch {
			case field != "" && reason != "":
				parts = append(parts, field+": "+reason)
			case field != "":
				parts = append(parts, field)
			case reason != "":
				parts = append(parts, reason)
			}
		}
		return strings.Join(parts, "; ")
	}
	return ""
}

func validationFieldPath(loc []any) string {
	parts := make([]string, 0, len(loc))
	for _, value := range loc {
		var text string
		switch typed := value.(type) {
		case nil:
			continue
		case string:
			text = typed
		default:
			text = fmt.Sprint(typed)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) > 0 && parts[0] == "body" {
		parts = parts[1:]
	}
	return strings.Join(parts, ".")
}
