package antigravity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/186526/new-api/common"
)

// unwrapResponseBody 把非流式上游响应（SSE 聚合成一个 JSON，或单个信封）还原成 Gemini 响应。
func unwrapResponseBody(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("antigravity channel: empty upstream response")
	}
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		return unwrapFrame(trimmed)
	}

	frames := make([][]byte, 0, 16)
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 0, 64*1024), sseMaxBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		frame, err := unwrapFrame([]byte(payload))
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(frames) == 0 {
		return nil, errors.New("antigravity channel: no frames in upstream response")
	}
	return mergeFrames(frames)
}

// unwrapFrame returns the Gemini response one frame carries, or the error it
// states. The frame has to be a JSON object: a null, an array or a bare scalar
// states no answer, and treating it as a missing member silently merged the
// frames after it as if nothing had gone wrong. A frame that names a failure —
// a top-level error, a response.failed envelope, a response whose error or
// status says failed — states that the answer ended badly, so it is refused
// rather than delivered as content.
func unwrapFrame(payload []byte) ([]byte, error) {
	var envelope map[string]json.RawMessage
	if err := common.Unmarshal(payload, &envelope); err != nil || envelope == nil {
		if err == nil {
			err = errors.New("frame is not a JSON object")
		}
		return nil, fmt.Errorf("antigravity channel: invalid frame: %w", err)
	}
	if failure, ok := statedFailure(envelope); ok {
		return nil, failure
	}
	response, ok := envelope["response"]
	if !ok {
		return payload, nil
	}
	if !isPresentJSON(response) {
		return nil, invalidFrame("response", errors.New("frame carries no response object"))
	}
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(response, &fields); err != nil || fields == nil {
		if err == nil {
			err = errors.New("frame carries no response object")
		}
		return nil, invalidFrame("response", err)
	}
	if failure, ok := statedFailure(fields); ok {
		return nil, failure
	}
	if status := statusOf(fields["status"]); status == "failed" {
		return nil, fmt.Errorf("antigravity channel: upstream reported a failed response")
	}
	return response, nil
}
