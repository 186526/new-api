package metrics

import (
	"cmp"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	relayRequestsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_requests_total",
		Help: "Finished relay requests by channel, model, group, stream mode and outcome.",
	}, []string{"channel", "model", "group", "stream", "outcome"})

	relayDurationSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_request_duration_seconds",
		Help:    "Relay request duration from request start to the final response, by the channel that served it.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
	}, []string{"channel", "model", "stream"})

	relayTtftSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_ttft_seconds",
		Help:    "Time from request start to the first streamed token, by the channel that served it.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 30, 60},
	}, []string{"channel", "model"})

	upstreamHeaderSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_upstream_header_seconds",
		Help:    "Time from request start to upstream response headers, by the channel that served it.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
	}, []string{"channel", "model", "stream"})

	mistralAffinitySourceTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_mistral_affinity_source_total",
		Help: "Mistral requests by the source of their x-affinity value.",
	}, []string{"source"})

	mistralAffinityPromptTokensTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_mistral_affinity_prompt_tokens_total",
		Help: "Prompt tokens Mistral reported for requests, by the source of their x-affinity value.",
	}, []string{"source"})

	mistralAffinityCachedTokensTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_mistral_affinity_cached_tokens_total",
		Help: "Prompt tokens Mistral served from its prefix cache, by the source of the request's x-affinity value.",
	}, []string{"source"})

	upstreamAttemptsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_upstream_attempts_total",
		Help: "Upstream channel attempts, counting every retry.",
	}, []string{"model", "channel", "outcome"})

	upstreamDurationSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_upstream_duration_seconds",
		Help:    "Duration of one upstream channel attempt.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
	}, []string{"channel", "model", "outcome"})

	relayOutputTokensTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_relay_output_tokens_total",
		Help: "Completion tokens of finished relay requests with a reported usage, by channel, model and stream mode.",
	}, []string{"channel", "model", "stream"})

	relayGenerationSecondsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_relay_generation_seconds_total",
		Help: "Time spent streaming a finished relay request after its first token, by channel, model and stream mode.",
	}, []string{"channel", "model", "stream"})

	relayRequestTps = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_relay_request_tps",
		Help:    "Output tokens per generation second of one finished relay request, by channel, model and stream mode.",
		Buckets: []float64{1, 2, 5, 10, 20, 30, 50, 80, 120, 200, 300, 500, 800},
	}, []string{"channel", "model", "stream"})

	userRequestsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_user_requests_total",
		Help: "Finished relay requests by user and outcome.",
	}, []string{"user", "outcome"})

	relayRequestBodyBytes = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_request_body_bytes",
		Help:    "Uploaded request body size of one finished relay request, by the channel that served it.",
		Buckets: requestBodyBuckets(),
	}, []string{"channel", "stream"})
)

// requestBodyBuckets returns whole-kilobyte upper bounds, so the le label reads
// as an exact size instead of a float such as 1.048576e+06. The range covers a
// long agent conversation (tens of megabytes) and keeps enough steps under 4 MB,
// where most requests land, to show where a large body starts. The bucketer
// turns every bound into a float on its own, so an integer list stays exact.
func requestBodyBuckets() []float64 {
	bounds := []int{
		32 << 10, 64 << 10, 128 << 10, 256 << 10, 512 << 10,
		1 << 20, 2 << 20, 4 << 20, 8 << 20, 16 << 20, 32 << 20, 64 << 20,
	}
	buckets := make([]float64, len(bounds))
	for index, bound := range bounds {
		buckets[index] = float64(bound)
	}
	return buckets
}

// RelayResult is one finished relay request, sampled once at the request
// boundary: a retried request is still one result.
type RelayResult struct {
	UserID      int
	Username    string
	ChannelID   int
	ChannelName string
	Model       string
	Group       string
	Stream      bool
	Outcome     string
	Latency     time.Duration
	Ttft        time.Duration
	HasTtft     bool
	// HeaderDuration is the time from request start to the upstream response
	// headers of the attempt that served the request. HasHeaderDuration is
	// false when the request never received headers.
	HeaderDuration    time.Duration
	HasHeaderDuration bool
	// OutputTokens is the completion token count the settlement recorded. It is
	// zero when the upstream reported no usage, and such a request is left out
	// of the token throughput.
	OutputTokens int64
	// RequestBodyBytes is the size of the request body as the client sent it.
	// It is zero when the size is unknown, and such a request is left out of
	// the body size distribution. A streamed request has no Content-Length, so
	// the caller reads the size from the body the relay recorded.
	RequestBodyBytes int64
}

func ObserveRelay(result RelayResult) {
	if result.Model == "" {
		return
	}
	model := result.Model
	channel := labelName(result.ChannelName, result.ChannelID)
	stream := strconv.FormatBool(result.Stream)
	relayRequestsTotal.WithLabelValues(channel, model, cmp.Or(result.Group, "default"), stream, result.Outcome).Inc()
	relayDurationSeconds.WithLabelValues(channel, model, stream).Observe(result.Latency.Seconds())
	if result.HasTtft {
		relayTtftSeconds.WithLabelValues(channel, model).Observe(result.Ttft.Seconds())
	}
	if result.HasHeaderDuration {
		upstreamHeaderSeconds.WithLabelValues(channel, model, stream).Observe(result.HeaderDuration.Seconds())
	}
	if result.OutputTokens > 0 {
		relayOutputTokensTotal.WithLabelValues(channel, model, stream).Add(float64(result.OutputTokens))
		generation := result.Latency
		if result.HasTtft {
			generation = result.Latency - result.Ttft
		}
		if generation > 0 {
			relayGenerationSecondsTotal.WithLabelValues(channel, model, stream).Add(generation.Seconds())
			relayRequestTps.WithLabelValues(channel, model, stream).Observe(float64(result.OutputTokens) / generation.Seconds())
		}
	}
	if result.UserID > 0 || result.Username != "" {
		userRequestsTotal.WithLabelValues(labelName(result.Username, result.UserID), result.Outcome).Inc()
	}
	if result.RequestBodyBytes > 0 {
		relayRequestBodyBytes.WithLabelValues(channel, stream).Observe(float64(result.RequestBodyBytes))
	}
}

// UpstreamAttempt is one call to one upstream channel, retries included.
type UpstreamAttempt struct {
	Model       string
	ChannelID   int
	ChannelName string
	Outcome     string
	Duration    time.Duration
}

func ObserveUpstreamAttempt(attempt UpstreamAttempt) {
	if attempt.Model == "" {
		return
	}
	channel := labelName(attempt.ChannelName, attempt.ChannelID)
	upstreamAttemptsTotal.WithLabelValues(attempt.Model, channel, attempt.Outcome).Inc()
	upstreamDurationSeconds.WithLabelValues(channel, attempt.Model, attempt.Outcome).Observe(attempt.Duration.Seconds())
}

// ObserveMistralAffinitySource counts where a Mistral request's x-affinity
// value came from, so the share of traffic covered by the session mode is
// visible without reading individual logs.
func ObserveMistralAffinitySource(source string) {
	if source == "" {
		return
	}
	mistralAffinitySourceTotal.WithLabelValues(source).Inc()
}

// ObserveMistralAffinityCache records the prompt and cached token counts of one
// settled Mistral request under the source its x-affinity came from. The hit
// rate of a source is the ratio of the two counters, which shows whether a
// routing source keeps its traffic on one upstream cache; a request that
// reported no prompt tokens is left out.
func ObserveMistralAffinityCache(source string, promptTokens, cachedTokens int) {
	// Mistral caches a prefix only from 64 tokens, so a shorter request can
	// never hit and would only dilute the denominator.
	if source == "" || promptTokens < 64 {
		return
	}
	mistralAffinityPromptTokensTotal.WithLabelValues(source).Add(float64(promptTokens))
	if cachedTokens > 0 {
		if cachedTokens > promptTokens {
			cachedTokens = promptTokens
		}
		mistralAffinityCachedTokensTotal.WithLabelValues(source).Add(float64(cachedTokens))
	}
}
