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

const (
	MaxRequests  = 50000
	maxFileBytes = 200 << 20
	maxLineBytes = 8 << 20
)

type inputLine struct {
	ID     string `json:"custom_id"`
	Method string `json:"method"`
	URL    string `json:"url"`
	Body   struct {
		Model string `json:"model"`
	} `json:"body"`
}

// ValidateInput is the billing boundary. Header remains a lossy preview only.
func ValidateInput(reader io.Reader, endpoint string) (InputHeader, error) {
	switch endpoint {
	case "/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/completions", "/v1/images/generations", "/v1/moderations":
	default:
		return InputHeader{}, errors.New("invalid batch endpoint")
	}
	input := &io.LimitedReader{R: reader, N: maxFileBytes + 1}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), maxLineBytes)
	header := InputHeader{Endpoint: normalizeEndpoint(endpoint), Counts: make(map[string]int)}
	seen := make(map[string]bool)
	for index := 1; scanner.Scan(); index++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var row inputLine
		if err := json.Unmarshal(raw, &row); err != nil || row.Method != "POST" || row.URL != endpoint ||
			strings.TrimSpace(row.ID) == "" || len(row.ID) > 512 || seen[row.ID] ||
			strings.TrimSpace(row.Body.Model) == "" || len(row.Body.Model) > 255 || row.Body.Model != strings.TrimSpace(row.Body.Model) {
			return InputHeader{}, fmt.Errorf("invalid batch input at line %d", index)
		}
		if header.RequestCount == MaxRequests {
			return InputHeader{}, errors.New("too many batch requests")
		}
		seen[row.ID] = true
		if header.Counts[row.Body.Model] == 0 {
			header.Models = append(header.Models, row.Body.Model)
		}
		header.Counts[row.Body.Model]++
		header.RequestCount++
	}
	if err := scanner.Err(); err != nil {
		return InputHeader{}, err
	}
	if input.N == 0 || header.RequestCount == 0 {
		return InputHeader{}, errors.New("invalid batch input size")
	}
	return header, nil
}
