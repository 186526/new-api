package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

func TestSendMistralProbeSendsTheVibeRequestPicture(t *testing.T) {
	var received struct {
		Method        string
		Path          string
		Authorization string
		UserAgent     string
		Affinity      string
		Model         string
		MaxTokens     int
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		received.Method = r.Method
		received.Path = r.URL.Path
		received.Authorization = r.Header.Get("Authorization")
		received.UserAgent = r.Header.Get("User-Agent")
		received.Affinity = r.Header.Get("x-affinity")
		received.Model = body.Model
		received.MaxTokens = body.MaxTokens
		w.Header().Set("x-envoy-upstream-service-time", "25")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer server.Close()

	probe := sendMistralProbe(context.Background(), server.Client(), server.URL, mistralProbeRequest{
		APIKey:   "mstrl_probe",
		Model:    "mistral-small-latest",
		Affinity: "00000000-0000-4000-8000-000000000042",
	})

	if received.Method != http.MethodPost {
		t.Errorf("method = %q, want POST", received.Method)
	}
	if received.Path != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", received.Path)
	}
	if received.Authorization != "Bearer mstrl_probe" {
		t.Errorf("Authorization = %q, want the channel key", received.Authorization)
	}
	if received.UserAgent != constant.MistralVibeUserAgent {
		t.Errorf("User-Agent = %q, want %q", received.UserAgent, constant.MistralVibeUserAgent)
	}
	if received.UserAgent != "mistral-client-python/Mistral-Vibe/3.2.3" {
		t.Errorf("User-Agent = %q, want the Vibe 3.2.3 agent the relay copies", received.UserAgent)
	}
	if received.Affinity == "" {
		t.Error("x-affinity is empty, want the fixed probe route")
	}
	if received.Model != "mistral-small-latest" {
		t.Errorf("model = %q, want the requested model", received.Model)
	}
	if received.MaxTokens != 1 {
		t.Errorf("max_tokens = %d, want 1", received.MaxTokens)
	}

	if probe.Status != http.StatusOK {
		t.Errorf("status = %d, want 200", probe.Status)
	}
	if probe.Model != "mistral-small-latest" {
		t.Errorf("probe model = %q, want the requested model", probe.Model)
	}
	if probe.Duration <= 0 {
		t.Error("duration is not positive")
	}
	if !probe.HasEnvoyService || probe.EnvoyService != 25*time.Millisecond {
		t.Errorf("envoy service = %v (set=%t), want 25ms", probe.EnvoyService, probe.HasEnvoyService)
	}
}

func TestSendMistralProbeReportsTransportFailureAsStatusZero(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	address := server.URL
	server.Close()

	probe := sendMistralProbe(context.Background(), http.DefaultClient, address, mistralProbeRequest{
		APIKey: "mstrl_probe",
		Model:  "mistral-small-latest",
	})

	if probe.Status != 0 {
		t.Errorf("status = %d, want 0 for a transport failure", probe.Status)
	}
	if probe.HasEnvoyService {
		t.Error("envoy service reported for a failed request")
	}
}

func TestFirstProbeModelFallsBackPastEmptyEntries(t *testing.T) {
	if got := firstProbeModel(" , mistral-medium-latest,mistral-small-latest"); got != "mistral-medium-latest" {
		t.Errorf("firstProbeModel = %q, want the first configured model", got)
	}
	if got := firstProbeModel("  "); got != "" {
		t.Errorf("firstProbeModel = %q, want an empty result", got)
	}
}

func TestResolveProbeModelFollowsTheChannelMapping(t *testing.T) {
	mapping := `{"deepseek-v4.1-flash":"deepseek-v4-1-flash-1017","alias":"deepseek-v4.1-flash"}`
	channel := &model.Channel{ModelMapping: &mapping}

	if got := resolveProbeModel(channel, "deepseek-v4.1-flash"); got != "deepseek-v4-1-flash-1017" {
		t.Errorf("resolveProbeModel = %q, want the mapped model", got)
	}
	if got := resolveProbeModel(channel, "alias"); got != "deepseek-v4-1-flash-1017" {
		t.Errorf("resolveProbeModel = %q, want the chain followed to its end", got)
	}
	if got := resolveProbeModel(channel, "unmapped-model"); got != "unmapped-model" {
		t.Errorf("resolveProbeModel = %q, want the model unchanged", got)
	}
	if got := resolveProbeModel(&model.Channel{}, "deepseek-v4.1-flash"); got != "deepseek-v4.1-flash" {
		t.Errorf("resolveProbeModel = %q, want the model unchanged without a mapping", got)
	}
}
