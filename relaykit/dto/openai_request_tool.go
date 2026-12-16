package dto

import (
	"encoding/json"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

const CustomType = "custom"

type ToolCallRequest struct {
	ID       string          `json:"id,omitempty"`
	Type     string          `json:"type"`
	Function FunctionRequest `json:"function"`
	Custom   json.RawMessage `json:"custom,omitempty"`
	// Native is a complete vendor tool object sent instead of the fields
	// above. Function has no omitempty, so a non-function tool would
	// otherwise carry "function":{"name":""}, which vendor schemas with
	// additionalProperties:false reject. Never read from client JSON.
	Native json.RawMessage `json:"-"`
}

func (t ToolCallRequest) MarshalJSON() ([]byte, error) {
	if len(t.Native) > 0 {
		return t.Native, nil
	}
	type Alias ToolCallRequest
	return kitutil.Marshal((*Alias)(&t))
}

type FunctionRequest struct {
	Description string `json:"description,omitempty"`
	Name        string `json:"name"`
	// Parameters keeps the client's schema bytes: upstreams generate
	// arguments in schema property order, and a decoded map would sort it.
	Parameters json.RawMessage `json:"parameters,omitempty"`
	Arguments  string          `json:"arguments,omitempty"`
	Strict     *bool           `json:"strict,omitempty"`
}

// UnmarshalJSON leaves a null parameters value out, as the former decoded
// value did.
func (f *FunctionRequest) UnmarshalJSON(data []byte) error {
	type functionFields FunctionRequest
	var fields functionFields
	if err := kitutil.Unmarshal(data, &fields); err != nil {
		return err
	}
	if kitutil.GetJsonType(fields.Parameters) == "null" {
		fields.Parameters = nil
	}
	*f = FunctionRequest(fields)
	return nil
}
