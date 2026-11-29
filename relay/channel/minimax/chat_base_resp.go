package minimax

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// MiniMax reports a rejected chat completion inside an HTTP 200 answer: the
// body carries base_resp.status_code, the same envelope the TTS and image
// endpoints check. The OpenAI handler reads only the `error` member, so without
// this check a rejected chat reaches the client as a successful empty answer.
const (
	miniMaxStatusInvalidOutputContent = 1027
	miniMaxStatusTokenLimitExceeded   = 1039
	miniMaxStatusInvalidParameters    = 2013

	// maxChatProbeBytes bounds how much of a stream is read before the first
	// event ends. A refusal arrives as one JSON body, so this only has to hold
	// a framed error. It also has to be the line buffer: an SSE line carries a
	// whole text delta, which is far past bufio's 4 KiB default, and ReadSlice
	// answers a longer line with ErrBufferFull instead of assembling it.
	maxChatProbeBytes = 64 << 10
)

type miniMaxChatEnvelope struct {
	BaseResp *MiniMaxBaseResp `json:"base_resp"`
}

// checkChatBaseResp turns a failure MiniMax carried in a 200 body into the
// error the client should read. The bytes examined are put back in front of
// resp.Body, so a successful answer reaches the handler unchanged.
//
// Only the first chunk of a stream is examined: MiniMax answers a refused
// request with a JSON body even when the request asked for a stream, so a
// failure cannot appear after the first event.
func checkChatBaseResp(resp *http.Response, isStream bool) *types.NewAPIError {
	if resp == nil || resp.Body == nil {
		return nil
	}

	var chunk []byte
	var err error
	if isStream {
		chunk, err = probeFirstEvent(resp)
	} else {
		chunk, err = probeWholeBody(resp)
	}
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	payload := bytes.TrimSpace(chunk)
	if data, framed := bytes.CutPrefix(payload, []byte("data:")); framed {
		payload = bytes.TrimSpace(data)
	}
	var envelope miniMaxChatEnvelope
	if err := common.Unmarshal(payload, &envelope); err != nil {
		return nil
	}
	if envelope.BaseResp == nil || envelope.BaseResp.StatusCode == 0 {
		return nil
	}

	status := http.StatusBadGateway
	var options []types.NewAPIErrorOptions
	switch envelope.BaseResp.StatusCode {
	case miniMaxStatusInvalidOutputContent, miniMaxStatusTokenLimitExceeded, miniMaxStatusInvalidParameters:
		// The request itself is wrong, so another channel cannot serve it.
		status = http.StatusBadRequest
		options = append(options, types.ErrOptionWithSkipRetry())
	}
	return types.WithOpenAIError(types.OpenAIError{
		Message: envelope.BaseResp.StatusMsg,
		Type:    "minimax_error",
		Code:    fmt.Sprintf("%d", envelope.BaseResp.StatusCode),
	}, status, options...)
}

// probeWholeBody reads the answer and replays it. A JSON answer is bounded by
// the response the handler is about to parse anyway. The replayed reader keeps
// the original closer, so the handler's close still releases the upstream body.
func probeWholeBody(resp *http.Response) ([]byte, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	resp.Body = readCloser{Reader: bytes.NewReader(body), Closer: resp.Body}
	return body, nil
}

// probeFirstEvent reads up to the end of the first event and replays it ahead
// of the reader, which still holds the rest of the stream.
//
// The reader is sized to the probe bound and ErrBufferFull keeps reading, so a
// first event larger than a single line buffer is assembled rather than
// reported as a read failure. A line that does fill the buffer ends the probe,
// which leaves the reader unable to replay the rest of the event; the caller
// treats the unparsable prefix as "no base_resp" and a stream whose first event
// is that large is not a refusal.
func probeFirstEvent(resp *http.Response) ([]byte, error) {
	reader := bufio.NewReaderSize(resp.Body, maxChatProbeBytes)
	var buffered bytes.Buffer
	for buffered.Len() < maxChatProbeBytes {
		line, err := reader.ReadSlice('\n')
		buffered.Write(line)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			resp.Body = readCloser{Reader: io.MultiReader(bytes.NewReader(buffered.Bytes()), reader), Closer: resp.Body}
			if errors.Is(err, io.EOF) {
				return buffered.Bytes(), nil
			}
			return nil, err
		}
		if strings.TrimSpace(string(line)) == "" {
			break
		}
	}
	resp.Body = readCloser{Reader: io.MultiReader(bytes.NewReader(buffered.Bytes()), reader), Closer: resp.Body}
	return buffered.Bytes(), nil
}

type readCloser struct {
	io.Reader
	io.Closer
}
