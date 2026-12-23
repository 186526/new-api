package batchusage

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadOutputKeepsUsageAndMarksFailures(t *testing.T) {
	output := strings.Join([]string{
		`{"id":"batch_req_1","custom_id":"a","response":{"status_code":200,"body":{"model":"gpt-4o","usage":{"prompt_tokens":10,"completion_tokens":4}}}}`,
		`{"id":"batch_req_2","custom_id":"b","response":{"status_code":400,"body":{"error":{"message":"bad"}}}}`,
		`{"id":"batch_req_3","custom_id":"c","error":{"code":"timeout","message":"gave up"}}`,
		`not json`,
	}, "\n")
	lines, err := ReadOutput(strings.NewReader(output))
	require.NoError(t, err)
	require.Len(t, lines, 3)
	assert.Equal(t, "a", lines[0].CustomID)
	assert.Equal(t, "gpt-4o", lines[0].Model)
	assert.JSONEq(t, `{"prompt_tokens":10,"completion_tokens":4}`, string(lines[0].Usage))
	assert.False(t, lines[0].Error)
	assert.True(t, lines[1].Error)
	assert.True(t, lines[2].Error)
}

func TestHeaderReadsDistinctModelsAndEndpoint(t *testing.T) {
	input := strings.Join([]string{
		`{"custom_id":"a","method":"POST","url":"/v1/chat/completions","body":{"model":"gpt-4o"}}`,
		`not json`,
		`{"custom_id":"b","url":"/v1/chat/completions","body":{"model":"gpt-4o-mini"}}`,
		`{"custom_id":"c","url":"/v1/chat/completions","body":{"model":"gpt-4o"}}`,
	}, "\n")
	header, err := Header(strings.NewReader(input))
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4o", "gpt-4o-mini"}, header.Models)
	assert.Equal(t, "chat/completions", header.Endpoint)
	assert.Equal(t, 3, header.RequestCount)
}

func TestHeaderReadsAtMostOneMiBIncludingLongFirstLine(t *testing.T) {
	longBody := `{"url":"/v1/responses","body":{"model":"gpt-5","padding":"` + strings.Repeat("x", headerReadLimit+32) + `"}}`
	header, err := Header(strings.NewReader(longBody))
	require.NoError(t, err)
	assert.Empty(t, header.Models)
	assert.Empty(t, header.Endpoint)
	assert.Zero(t, header.RequestCount)
}

func TestHeaderCountsLines(t *testing.T) {
	input := strings.Join([]string{
		`{"custom_id":"a","url":"/v1/chat/completions","body":{"model":"gpt-4o"}}`,
		`{"custom_id":"b","url":"/v1/chat/completions","body":{"model":"gpt-4o"}}`,
		`{"custom_id":"c","url":"/v1/responses","body":{"model":"gpt-5"}}`,
		`not json`,
		`{"custom_id":"truncated","body":{"model":`,
	}, "\n")
	header, err := Header(strings.NewReader(input))
	require.NoError(t, err)
	assert.Equal(t, 3, header.RequestCount)
	assert.Len(t, header.Models, 2)
}

func TestHeaderSkipsTruncatedTail(t *testing.T) {
	input := `{"custom_id":"a","url":"/v1/responses","body":{"model":"gpt-5"}}` + "\n" +
		`{"custom_id":"truncated","body":{"model":`
	header, err := Header(strings.NewReader(input))
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-5"}, header.Models)
	assert.Equal(t, "responses", header.Endpoint)
	assert.Equal(t, 1, header.RequestCount)

	largeTail := strings.Repeat("x", headerReadLimit+1024)
	header, err = Header(strings.NewReader(`{"url":"/v1/chat/completions","body":{"model":"gpt-4o"}}` + "\n" + largeTail))
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4o"}, header.Models)
	assert.Equal(t, 1, header.RequestCount)
}
