package channel

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func TestAttachUpstreamTraceRecordsConnectionPhases(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("x-envoy-upstream-service-time", "12")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(`{"ping":true}`))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req = attachUpstreamTrace(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send request: %v", err)
	}
	defer resp.Body.Close()

	info := &relaycommon.RelayInfo{StartTime: time.Now()}
	commitUpstreamTrace(req, info, resp.Proto)
	wire := info.UpstreamWireTrace
	if wire == nil {
		t.Fatal("UpstreamWireTrace = nil, want the recorded phases")
	}
	if wire.ConnectStart.IsZero() || wire.ConnectDone.IsZero() {
		t.Errorf("connect phases = %v..%v, want both recorded", wire.ConnectStart, wire.ConnectDone)
	}
	if wire.BodyWritten.IsZero() || wire.FirstByte.IsZero() {
		t.Errorf("body/first byte = %v/%v, want both recorded", wire.BodyWritten, wire.FirstByte)
	}
	if wire.FirstByte.Before(wire.BodyWritten) {
		t.Error("first byte arrived before the request body was written")
	}
	if wire.ConnectAttempts < 1 {
		t.Errorf("ConnectAttempts = %d, want at least one", wire.ConnectAttempts)
	}
	if wire.RemoteAddr == "" {
		t.Error("RemoteAddr is empty, want the connected address")
	}
	if wire.Proto != resp.Proto {
		t.Errorf("Proto = %q, want %q", wire.Proto, resp.Proto)
	}

	headers := diagnosticUpstreamHeaders(resp.Header)
	if got := headers["x-envoy-upstream-service-time"]; got != "12" {
		t.Errorf("envoy service time = %q, want %q", got, "12")
	}
}

func TestDiagnosticUpstreamHeadersKeepsOnlyDiagnosticKeys(t *testing.T) {
	header := http.Header{}
	header.Set("x-envoy-upstream-service-time", "42")
	header.Set("cf-ray", strings.Repeat("a", 200))
	header.Set("x-ratelimit-limit", "600")
	header.Set("set-cookie", "secret")

	kept := diagnosticUpstreamHeaders(header)

	if _, exists := kept["x-ratelimit-limit"]; exists {
		t.Error("quota header reached the diagnostic map")
	}
	if _, exists := kept["set-cookie"]; exists {
		t.Error("set-cookie reached the diagnostic map")
	}
	if got := kept["cf-ray"]; len(got) != 128 {
		t.Errorf("cf-ray length = %d, want it truncated to 128", len(got))
	}
	if got := kept["x-envoy-upstream-service-time"]; got != "42" {
		t.Errorf("envoy service time = %q, want %q", got, "42")
	}
}

func TestCommitUpstreamTraceIgnoresRequestsWithoutTrace(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "http://example.com", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	info := &relaycommon.RelayInfo{}

	commitUpstreamTrace(req, info, "HTTP/1.1")

	if info.UpstreamWireTrace != nil {
		t.Errorf("UpstreamWireTrace = %+v, want nil without a trace", info.UpstreamWireTrace)
	}
}
