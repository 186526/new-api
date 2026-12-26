package cachebreakdiff

import (
	"bytes"
	"io"
	"sync/atomic"

	"github.com/tidwall/gjson"
)

// Evidence keeps the distinction between an upstream zero and an absent
// counter. A normalized usage DTO alone cannot answer that question.
type Evidence struct{ read atomic.Pointer[int] }

func (e *Evidence) Tokens() *int        { return e.read.Load() }
func (e *Evidence) SetTokens(count int) { e.read.Store(&count) }
func (e *Evidence) Observe(raw []byte) {
	if !bytes.Contains(raw, []byte("cache")) {
		return
	}
	root := gjson.ParseBytes(raw)
	for _, path := range []string{"usage", "response.usage", "message.usage", "usageMetadata", "metadata.usage"} {
		usage := root.Get(path)
		if !usage.IsObject() {
			continue
		}
		for _, field := range []string{"cache_read_input_tokens", "input_tokens_details.cached_tokens", "prompt_tokens_details.cached_tokens", "prompt_cache_hit_tokens", "cachedContentTokenCount", "cacheReadInputTokens"} {
			if value := usage.Get(field); value.Type == gjson.Number && value.Int() >= 0 {
				e.SetTokens(int(value.Int()))
				return
			}
		}
	}
}

type observingReader struct {
	io.ReadCloser
	evidence     *Evidence
	stream, skip bool
	buffer       []byte
}

func (e *Evidence) ObserveBody(body io.ReadCloser, stream bool) io.ReadCloser {
	return &observingReader{ReadCloser: body, evidence: e, stream: stream}
}

func (r *observingReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	part := p[:n]
	if r.stream {
		for len(part) > 0 {
			line, rest, ok := bytes.Cut(part, []byte("\n"))
			r.collect(line)
			if ok {
				r.flush()
			}
			part = rest
		}
	} else {
		r.collect(part)
	}
	if err == io.EOF {
		r.flush()
	}
	return n, err
}
func (r *observingReader) collect(chunk []byte) {
	if len(r.buffer)+len(chunk) > 2<<20 {
		r.skip = true
	}
	if !r.skip {
		r.buffer = append(r.buffer, chunk...)
	}
}
func (r *observingReader) flush() {
	if !r.skip {
		raw := bytes.TrimSpace(bytes.TrimPrefix(r.buffer, []byte("data:")))
		r.evidence.Observe(raw)
	}
	r.buffer = r.buffer[:0]
	r.skip = false
}
