package upstreamhealth

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
)

const attemptKey = "gateway.upstream.health"
const maxBody = 512 << 10

func Enabled() bool {
	policy := gatewaypolicy.Get()
	return policy.Enabled && policy.Health
}

// Attempt belongs to one upstream attempt, never to the whole retry chain.
type Attempt struct {
	owner    *gin.Context
	started  time.Time
	mu       sync.Mutex
	model    string
	response *responseFacts
}

type responseFacts struct {
	reason string
	first  time.Time
	stream *frames
}

func Begin(c *gin.Context, started time.Time) *Attempt {
	if !Enabled() {
		return nil
	}
	attempt := &Attempt{owner: c, started: started, response: &responseFacts{}}
	c.Set("gateway_semantic_failure", false)
	c.Set(attemptKey, attempt)
	return attempt
}

func current(c *gin.Context) *Attempt {
	value, _ := c.Get(attemptKey)
	attempt, _ := value.(*Attempt)
	if attempt != nil && attempt.owner != c {
		return nil
	}
	return attempt
}

// A channel script can select a different model after routing. Keep that
// observation on this attempt without changing the caller's pricing model.
func ObserveRequestModel(c *gin.Context, model string) {
	attempt := current(c)
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	attempt.model = model
	attempt.mu.Unlock()
}

func (attempt *Attempt) RequestModel() string {
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	return attempt.model
}

// The consume log can be assembled before the controller records the outcome.
func ObservedFailure(c *gin.Context) bool {
	reason, _ := current(c).Result()
	return reason != ""
}

func ObservePayload(c *gin.Context, body []byte) {
	attempt := current(c)
	if attempt == nil || len(body) > maxBody {
		return
	}
	reason := CheckBody(body)
	attempt.mu.Lock()
	attempt.response = &responseFacts{reason: reason}
	attempt.mu.Unlock()
}

// ObserveHTTP is called after a successful RoundTrip, before consuming the
// body. Do not peek or drain: headers, backpressure and cancellations must
// behave identically with or without the observer.
func ObserveHTTP(c *gin.Context, resp *http.Response) {
	attempt := current(c)
	if attempt == nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	facts := &responseFacts{}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	attempt.response = facts
	media := strings.ToLower(resp.Header.Get("Content-Type"))
	switch {
	case strings.Contains(media, "text/html"):
		facts.reason = "html"
	case resp.Body == nil:
		facts.reason = "empty"
	case strings.Contains(media, "text/event-stream"), strings.Contains(media, "ndjson"), resp.ContentLength > maxBody, resp.Header.Get("Content-Encoding") != "":
		return
	default:
		resp.Body = &bodyObserver{ReadCloser: resp.Body, attempt: attempt, facts: facts}
	}
}

type bodyObserver struct {
	io.ReadCloser
	attempt *Attempt
	facts   *responseFacts
	buffer  bytes.Buffer
	done    bool
}

func (observer *bodyObserver) Read(buf []byte) (int, error) {
	count, err := observer.ReadCloser.Read(buf)
	if observer.done {
		return count, err
	}
	if count > maxBody-observer.buffer.Len() {
		observer.done = true
		observer.buffer.Reset()
		return count, err
	}
	observer.buffer.Write(buf[:count])
	if err == io.EOF {
		observer.done = true
		raw := bytes.TrimSpace(observer.buffer.Bytes())
		if !bytes.HasPrefix(raw, []byte("data:")) && !bytes.HasPrefix(raw, []byte("event:")) {
			reason := CheckBody(raw)
			observer.attempt.mu.Lock()
			observer.facts.reason = reason
			observer.attempt.mu.Unlock()
		}
	}
	return count, err
}

// StreamObserver is called by the single scanner goroutine. Completion is
// read only after the scanner joins. Do no extra JSON work past first output.
func StreamObserver(c *gin.Context) func(string) {
	attempt := current(c)
	if attempt == nil {
		return nil
	}
	state := &frames{}
	attempt.mu.Lock()
	facts := attempt.response
	facts.stream = state
	attempt.mu.Unlock()
	return func(data string) {
		attempt.mu.Lock()
		defer attempt.mu.Unlock()
		if state.output || state.reason != "" {
			return
		}
		state.inspect(data)
		if state.output {
			facts.first = time.Now()
		}
	}
}

// Result only includes a latency for an observed, meaningful stream delta.
// The time to a buffered response is not comparable to a first token.
func (attempt *Attempt) Result() (string, time.Duration) {
	if attempt == nil {
		return "", 0
	}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	facts := attempt.response
	if facts.stream != nil {
		if facts.first.After(attempt.started) {
			return facts.stream.failure(), facts.first.Sub(attempt.started)
		}
		return facts.stream.failure(), 0
	}
	return facts.reason, 0
}
