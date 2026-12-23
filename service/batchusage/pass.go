// Package batchusage reads forwarded OpenAI batch input and output files.
package batchusage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

const headerReadLimit = 1 << 20

// Line is one request of a batch output file.
type Line struct {
	CustomID   string
	Model      string
	Usage      json.RawMessage
	Error      bool
	StatusCode int
}

// HeaderResult is the result of Header. InputHeader remains the descriptive
// name used by input-file callers.
type HeaderResult = InputHeader

// ReadOutput parses a batch output file (JSONL) and answers every line it can
// read. One damaged record is skipped: it must not void the settlement of the
// rest.
func ReadOutput(reader io.Reader) ([]Line, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 8<<20)
	var lines []Line
	for scanner.Scan() {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var record struct {
			CustomID string `json:"custom_id"`
			Response struct {
				StatusCode int             `json:"status_code"`
				Body       json.RawMessage `json:"body"`
			} `json:"response"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			continue
		}
		line := Line{CustomID: record.CustomID, StatusCode: record.Response.StatusCode}
		if len(record.Error) > 0 && string(record.Error) != "null" {
			line.Error = true
		}
		if len(record.Response.Body) > 0 {
			var body struct {
				Model string          `json:"model"`
				Usage json.RawMessage `json:"usage"`
			}
			if json.Unmarshal(record.Response.Body, &body) == nil {
				line.Model = body.Model
				line.Usage = body.Usage
			}
			if record.Response.StatusCode >= 400 {
				line.Error = true
			}
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return lines, err
	}
	return lines, nil
}

// InputHeader names the models and endpoint found in a batch input file. A
// batch normally uses one endpoint; the first one present is reported.
type InputHeader struct {
	Models       []string `json:"models"`
	Endpoint     string   `json:"endpoint"`
	RequestCount int      `json:"request_count"`
}

// Header reads at most the first MiB of a batch input file so submission can
// estimate its precharge without loading the whole file. Damaged and truncated
// lines are skipped.
func Header(reader io.Reader) (InputHeader, error) {
	body, err := io.ReadAll(io.LimitReader(reader, headerReadLimit))
	if err != nil {
		return InputHeader{}, err
	}
	lines := bytes.Split(body, []byte{'\n'})

	header := InputHeader{}
	seenModels := make(map[string]struct{})
	for _, raw := range lines {
		var request struct {
			URL  string `json:"url"`
			Body struct {
				Model string `json:"model"`
			} `json:"body"`
		}
		if len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(bytes.TrimSpace(raw), &request) != nil {
			continue
		}
		header.RequestCount++
		model := strings.TrimSpace(request.Body.Model)
		if model == "" {
			continue
		}
		if _, seen := seenModels[model]; !seen {
			seenModels[model] = struct{}{}
			header.Models = append(header.Models, model)
		}
		if header.Endpoint == "" {
			header.Endpoint = normalizeEndpoint(request.URL)
		}
	}
	return header, nil
}

func normalizeEndpoint(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	return strings.TrimPrefix(endpoint, "/v1/")
}
