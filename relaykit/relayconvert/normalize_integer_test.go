package relayconvert

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type normalizeIntegerCase struct {
	name    string
	raw     string
	schema  string
	want    string
	changed bool
}

func TestNormalizeIntegerArguments(t *testing.T) {
	cases := []normalizeIntegerCase{
		{
			name:    "plain float integral",
			raw:     `{"max_tokens":2500.0}`,
			schema:  `{"type":"object","properties":{"max_tokens":{"type":"integer"}}}`,
			want:    `{"max_tokens":2500}`,
			changed: true,
		},
		{
			name:    "exponent form",
			raw:     `{"max_tokens":1e3}`,
			schema:  `{"type":"object","properties":{"max_tokens":{"type":"integer"}}}`,
			want:    `{"max_tokens":1000}`,
			changed: true,
		},
		{
			name:    "negative float",
			raw:     `{"offset":-3.0}`,
			schema:  `{"type":"object","properties":{"offset":{"type":"integer"}}}`,
			want:    `{"offset":-3}`,
			changed: true,
		},
		{
			name:    "non-integral float untouched",
			raw:     `{"temperature":2.5}`,
			schema:  `{"type":"object","properties":{"temperature":{"type":"integer"}}}`,
			want:    `{"temperature":2.5}`,
			changed: false,
		},
		{
			name:    "float outside integer schema untouched",
			raw:     `{"temperature":2.0}`,
			schema:  `{"type":"object","properties":{"temperature":{"type":"number"}}}`,
			want:    `{"temperature":2.0}`,
			changed: false,
		},
		{
			name:    "big integer text untouched",
			raw:     `{"id":12345678901234567890}`,
			schema:  `{"type":"object","properties":{"id":{"type":"integer"}}}`,
			want:    `{"id":12345678901234567890}`,
			changed: false,
		},
		{
			name:    "big integer float form untouched",
			raw:     `{"id":12345678901234567890.0}`,
			schema:  `{"type":"object","properties":{"id":{"type":"integer"}}}`,
			want:    `{"id":12345678901234567890.0}`,
			changed: false,
		},
		{
			name:    "nullable integer type",
			raw:     `{"limit":5.0}`,
			schema:  `{"type":"object","properties":{"limit":{"type":["null","integer"]}}}`,
			want:    `{"limit":5}`,
			changed: true,
		},
		{
			name:    "anyOf branch",
			raw:     `{"limit":7.0}`,
			schema:  `{"type":"object","properties":{"limit":{"anyOf":[{"type":"string"},{"type":"integer"}]}}}`,
			want:    `{"limit":7}`,
			changed: true,
		},
		{
			name:    "oneOf branch",
			raw:     `{"limit":8.0}`,
			schema:  `{"type":"object","properties":{"limit":{"oneOf":[{"type":"integer"},{"type":"string"}]}}}`,
			want:    `{"limit":8}`,
			changed: true,
		},
		{
			name:    "nested properties and array items",
			raw:     `{"outer":{"inner":12.0,"ratio":0.5},"rows":[{"count":3.0},{"count":4.5}]}`,
			schema:  `{"type":"object","properties":{"outer":{"type":"object","properties":{"inner":{"type":"integer"},"ratio":{"type":"number"}}},"rows":{"type":"array","items":{"type":"object","properties":{"count":{"type":"integer"}}}}}}`,
			want:    `{"outer":{"inner":12,"ratio":0.5},"rows":[{"count":3},{"count":4.5}]}`,
			changed: true,
		},
		{
			name:    "additionalProperties object",
			raw:     `{"scores":{"alpha":1.0,"beta":2.5}}`,
			schema:  `{"type":"object","properties":{"scores":{"type":"object","additionalProperties":{"type":"integer"}}}}`,
			want:    `{"scores":{"alpha":1,"beta":2.5}}`,
			changed: true,
		},
		{
			name:    "scalar array items",
			raw:     `{"ids":[1.0,2e2,3.5]}`,
			schema:  `{"type":"object","properties":{"ids":{"type":"array","items":{"type":"integer"}}}}`,
			want:    `{"ids":[1,200,3.5]}`,
			changed: true,
		},
		{
			name:    "unchanged object reports false",
			raw:     `{"name":"tool","count":3}`,
			schema:  `{"type":"object","properties":{"name":{"type":"string"},"count":{"type":"integer"}}}`,
			want:    `{"name":"tool","count":3}`,
			changed: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, changed, err := NormalizeIntegerArguments(json.RawMessage(testCase.raw), json.RawMessage(testCase.schema))
			require.NoError(t, err)
			assert.Equal(t, testCase.changed, changed)
			if testCase.changed {
				assert.JSONEq(t, testCase.want, string(got))
				return
			}
			assert.Equal(t, testCase.want, string(got))
		})
	}
}

func TestNormalizeIntegerArgumentsInvalidRaw(t *testing.T) {
	_, _, err := NormalizeIntegerArguments(json.RawMessage(`{"a":`), json.RawMessage(`{"type":"object"}`))
	require.Error(t, err)
}

func TestNormalizeIntegerArgumentsInvalidSchema(t *testing.T) {
	_, _, err := NormalizeIntegerArguments(json.RawMessage(`{"a":1}`), json.RawMessage(`{"type":`))
	require.Error(t, err)
}

func TestNormalizeIntegerArgumentsUnchangedReturnsCopy(t *testing.T) {
	raw := json.RawMessage(`{"a":1.5}`)
	got, changed, err := NormalizeIntegerArguments(raw, json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer"}}}`))
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, string(raw), string(got))
	assert.NotSame(t, &raw[0], &got[0])
}
