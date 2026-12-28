// Package batchusage reads forwarded OpenAI batch input and output files.
package batchusage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
	var lines []Line
	err := VisitOutput(reader, 0, func(line Line) error {
		lines = append(lines, line)
		return nil
	})
	return lines, err
}

var ErrOutputRead = errors.New("read batch output")

// A positive request count identifies a validated input. In that case each
// result needs a unique ID, and a damaged line invalidates the whole charge.
func VisitOutput(reader io.Reader, requestCount int, visit func(Line) error) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), maxLineBytes)
	seen := make(map[string]bool)
	for index := 1; scanner.Scan(); index++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		line, err := decodeOutputLine(raw)
		if requestCount > 0 {
			if err != nil || len(seen) >= requestCount || len(line.CustomID) > 512 || strings.TrimSpace(line.CustomID) == "" ||
				seen[line.CustomID] || !line.Error && (line.StatusCode < 200 || line.StatusCode >= 300) {
				return fmt.Errorf("unreliable batch output at line %d", index)
			}
			seen[line.CustomID] = true
		}
		if err != nil {
			continue
		}
		if err := visit(line); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrOutputRead, err)
	}
	return nil
}

func decodeOutputLine(raw []byte) (Line, error) {
	var record struct {
		CustomID string `json:"custom_id"`
		Response struct {
			StatusCode int `json:"status_code"`
			Body       struct {
				Model string          `json:"model"`
				Usage json.RawMessage `json:"usage"`
			} `json:"body"`
		} `json:"response"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return Line{}, err
	}
	return Line{
		CustomID: record.CustomID, StatusCode: record.Response.StatusCode,
		Model: record.Response.Body.Model, Usage: record.Response.Body.Usage,
		Error: record.Response.StatusCode >= 400 || len(record.Error) > 0 && string(record.Error) != "null",
	}, nil
}

// InputHeader names the models and endpoint found in a batch input file. A
// batch normally uses one endpoint; the first one present is reported.
type InputHeader struct {
	Counts       map[string]int `json:"counts,omitempty"`
	Models       []string       `json:"models"`
	Endpoint     string         `json:"endpoint"`
	RequestCount int            `json:"request_count"`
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
