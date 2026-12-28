package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/modelpath"
	"github.com/186526/new-api/service/cachebreakdiff"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const captureKey = "gateway_relay_observation"
const snapshotLimit = 2 << 20
const fingerprintLimit = 8 << 20

type gatewayObservation struct {
	traffic                                     trafficObservation
	owner                                       *gin.Context
	info                                        *relaycommon.RelayInfo
	snapshot                                    replay.Snapshot
	history                                     *cachebreakdiff.History
	turn                                        cachebreakdiff.Turn
	evidence                                    *cachebreakdiff.Evidence
	sample, complete, capture, failed, finished bool
	pending                                     []*model.ReplayLog
	bytes                                       int
}

func observation(c *gin.Context) *gatewayObservation {
	if c == nil {
		return nil
	}
	value, _ := c.Get(captureKey)
	current, _ := value.(*gatewayObservation)
	// Internal tool and classifier calls inherit a copy of the Gin keys.
	if current != nil && current.owner == c {
		return current
	}
	return nil
}

func gatewayRequestPath(path string) bool {
	switch path {
	case "/v1/messages", "/v1/chat/completions", "/v1/responses", "/responses":
		return true
	}
	return (strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/")) && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent"))
}

// BeginGatewayObservation runs after authentication, before a request script
// has a chance to replace the model or any of the client's messages.
func BeginGatewayObservation(c *gin.Context, frame bool) func() {
	policy := gatewaypolicy.Get()
	if !policy.Enabled || c.Request == nil || c.Request.Method != "POST" || !gatewayRequestPath(c.Request.URL.Path) || observation(c) != nil {
		return func() {}
	}
	capture := policy.CaptureEnabled() && replay.StorageAvailable()
	if policy.CaptureEnabled() && !capture {
		appmetrics.ObserveReplay("skip", "storage")
	}
	if !policy.CacheDiff && !capture && len(policy.Limits) == 0 && len(policy.Routes) == 0 && len(policy.Experiments) == 0 {
		return func() {}
	}
	raw := readObservationBody(c, frame)
	var session string
	if raw == nil {
		// A replay limit must not change the session used for accounting.
		session = originalSessionPrincipal(c).scope(sessionIdentifier(c))
	} else {
		session = GatewaySession(c, raw)
	}
	c.Set("gateway_scoped_session", session)
	start := time.Now()
	snapshot := replay.Snapshot{ID: common.GetUUID(), CreatedAt: start.Unix(), CreatedMicros: start.UnixMicro(), Session: session, Path: c.Request.URL.Path, Model: gjson.GetBytes(raw, "model").String()}
	if name, _, _, ok := modelpath.ModelPath(snapshot.Path); ok {
		snapshot.Model = name
	}
	if nested := gjson.GetBytes(raw, "response"); nested.IsObject() && gjson.GetBytes(raw, "type").String() == "response.create" {
		raw = []byte(nested.Raw)
		snapshot.Model = nested.Get("model").String()
	}
	c.Set("gateway_input_model", snapshot.Model)
	if !policy.CacheDiff && !capture && len(policy.Experiments) == 0 {
		return func() {}
	}
	protected := redaction.IsProtectedRequest(c.Request.Context())
	snapshot.MetadataOnly = protected || len(raw) == 0 || len(raw) > snapshotLimit || !capture
	current := &gatewayObservation{owner: c, snapshot: snapshot, capture: capture}
	current.traffic.mirrorSafe = len(policy.Experiments) > 0 && !snapshot.MetadataOnly && !frame && mirrorSafeRequest(snapshot.Path, raw)
	current.snapshot.Input = current.sanitize(raw)
	if policy.CacheDiff && session != "" && !protected && len(raw) > 0 {
		current.turn.Input = cachebreakdiff.Fingerprint(raw)
		client := common.RDB
		if !common.RedisEnabled {
			client = nil
		}
		current.history = cachebreakdiff.Begin(c.Request.Context(), client, session)
	}
	// Sample whole sessions so replay can compare a warm prefix in order.
	bucket := session
	if bucket == "" {
		bucket = snapshot.ID
	}
	current.sample = policy.SamplePercent > 0 && sampleBucket(bucket) < policy.SamplePercent
	c.Set(captureKey, current)
	return func() { current.finish() }
}

func sampleBucket(key string) int {
	bucket, _ := strconv.ParseUint(common.GenerateHMAC("sample:" + key)[:8], 16, 32)
	return int(bucket % 100)
}

func readObservationBody(c *gin.Context, frame bool) []byte {
	if c.Request.Body == nil {
		return nil
	}
	// A WebSocket frame already owns its bytes. Creating BodyStorage here
	// would make an untouched frame indistinguishable from a rewritten one.
	if frame && !redaction.IsProtectedRequest(c.Request.Context()) {
		if c.Request.GetBody == nil || c.Request.ContentLength > fingerprintLimit {
			return nil
		}
		reader, err := c.Request.GetBody()
		if err != nil {
			return nil
		}
		defer reader.Close()
		raw, err := io.ReadAll(io.LimitReader(reader, fingerprintLimit+1))
		if err != nil || len(raw) > fingerprintLimit {
			return nil
		}
		return raw
	}
	body, err := common.GetBodyStorage(c)
	if err != nil {
		return nil
	}
	c.Request.Body = io.NopCloser(body)
	if body.Size() > fingerprintLimit {
		return nil
	}
	raw, err := body.Bytes()
	if err != nil {
		return nil
	}
	return raw
}

// GatewaySession scopes the client-supplied session to the authenticated caller.
func GatewaySession(c *gin.Context, raw []byte) string {
	if cached, ok := c.Get("gateway_scoped_session"); ok {
		value, _ := cached.(string)
		return value
	}
	if stored := observation(c); stored != nil && stored.snapshot.Session != "" {
		return stored.snapshot.Session
	}
	return originalSessionPrincipal(c).scope(cachebreakdiff.Identity(c.Request.Header, raw))
}

func (o *gatewayObservation) sanitize(raw []byte) json.RawMessage {
	if o.snapshot.MetadataOnly {
		return nil
	}
	if len(raw) > 0 && o.bytes+len(raw) <= snapshotLimit {
		if safe, err := replay.Sanitize(raw); err == nil && o.bytes+len(safe) <= snapshotLimit {
			o.bytes += len(safe)
			return safe
		}
	}
	o.snapshot.MetadataOnly = true
	o.snapshot.Input = nil
	for idx := range o.snapshot.Attempts {
		o.snapshot.Attempts[idx].Converted = nil
		o.snapshot.Attempts[idx].Outbound = nil
	}
	return nil
}

// GatewayTarget identifies a request before or after the channel script.
// Gemini uses the path, while Responses frames can wrap a nested request.
type GatewayTarget struct {
	Path    string
	Body    []byte
	logical bool
}

func (target GatewayTarget) Model() string {
	if name, _, _, ok := modelpath.ModelPath(target.Path); ok {
		return name
	}
	for _, key := range []string{"model", "response.model", "request.model"} {
		if value := gjson.GetBytes(target.Body, key); value.Type == gjson.String && value.Str != "" {
			return value.Str
		}
	}
	return ""
}

// ObserveGatewayHTTP reads independent cursors only. Never consume the reader
// the transport will send or guess that a channel script kept the original.
func ObserveGatewayHTTP(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, converted []byte) {
	if observation(c) == nil {
		return
	}
	var sent []byte
	if req.GetBody != nil && req.ContentLength <= fingerprintLimit {
		if cursor, err := req.GetBody(); err == nil {
			defer cursor.Close()
			if body, err := io.ReadAll(io.LimitReader(cursor, fingerprintLimit+1)); err == nil && len(body) <= fingerprintLimit {
				sent = body
			}
		}
	}
	if converted == nil {
		converted = sent
	}
	observeGatewayRequest(c, info, converted, GatewayTarget{Path: req.URL.Path, Body: sent})
}

func ObserveGatewayPayload(c *gin.Context, info *relaycommon.RelayInfo, payload []byte, logical bool) {
	observeGatewayRequest(c, info, payload, GatewayTarget{Body: payload, logical: logical})
}

func observeGatewayRequest(c *gin.Context, info *relaycommon.RelayInfo, converted []byte, target GatewayTarget) {
	current := observation(c)
	if current == nil || info == nil || info.ChannelMeta == nil || info.IsChannelTest {
		return
	}
	current.info = info
	if current.traffic.mirrorSafe {
		current.traffic.mirrorSafe = !target.logical && mirrorSafeRequest(target.Path, target.Body)
	}
	current.snapshot.ResolvedModel = info.OriginModelName
	protocol := string(info.GetFinalRequestRelayFormat())
	name := target.Model()
	if name == "" {
		name = info.UpstreamModelName
	}
	attempt := replay.Attempt{ChannelID: info.ChannelId, Model: name, Protocol: protocol, Logical: target.logical}
	attempt.Converted = current.sanitize(converted)
	attempt.Outbound = current.sanitize(target.Body)
	if current.snapshot.MetadataOnly {
		attempt.Converted = nil
	}
	current.snapshot.Attempts = append(current.snapshot.Attempts, attempt)
	if current.history != nil {
		current.turn = cachebreakdiff.Turn{
			Input: current.turn.Input, Output: cachebreakdiff.Fingerprint(target.Body),
			Channel: info.ChannelId, Protocol: protocol,
			Model: common.GenerateHMAC("upstream-model:" + name),
			Key:   common.GenerateHMAC("channel-key:" + info.ApiKey),
		}
		current.evidence = &cachebreakdiff.Evidence{}
	}
}

func ObserveGatewayHTTPResponse(c *gin.Context, resp *http.Response) {
	current := observation(c)
	if current == nil || resp == nil || len(current.snapshot.Attempts) == 0 {
		return
	}
	current.snapshot.Attempts[len(current.snapshot.Attempts)-1].Status = resp.StatusCode
	if current.evidence != nil && resp.Body != nil && resp.StatusCode == http.StatusOK {
		resp.Body = current.evidence.ObserveBody(resp.Body, strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream"))
	}
}

func ObserveGatewayFrame(c *gin.Context, raw []byte) {
	if current := observation(c); current != nil && current.evidence != nil {
		current.evidence.Observe(raw)
	}
}

func ObserveGatewayCacheRead(c *gin.Context, count *int32) {
	if current := observation(c); current != nil && current.evidence != nil && count != nil && *count >= 0 {
		current.evidence.SetTokens(int(*count))
	}
}

func (o *gatewayObservation) captureReason() string {
	if !o.capture || !gatewaypolicy.Get().CaptureEnabled() {
		return ""
	}
	if len(o.snapshot.Attempts) > 1 || o.info != nil && o.info.RetryIndex > 0 {
		return "retry"
	}
	if o.info != nil {
		if o.info.HasConversionError() {
			return "conversion_error"
		}
		if o.info.IsStream && o.info.StreamStatus.IncompleteEnd() {
			return "interrupted"
		}
	}
	if o.failed || upstreamhealth.ObservedFailure(o.owner) || o.owner.GetBool("gateway_semantic_failure") {
		return "failure"
	}
	if o.sample && o.complete {
		return "sample"
	}
	return ""
}

func appendGatewayDiagnostics(c *gin.Context, info *relaycommon.RelayInfo, other *model.LogOther, failed bool) {
	if c == nil || other == nil {
		return
	}
	owner, _ := c.Get("gateway_virtual_owner")
	if value, ok := c.Get("gateway_virtual_model"); ok && owner == c {
		other.SetAdmin("virtual_model", value)
	}
	current := observation(c)
	if current == nil {
		return
	}
	if current.info != nil && info != current.info {
		return
	}
	if current.history != nil && current.evidence != nil {
		report := current.history.Compare(current.turn)
		report.Read = current.evidence.Tokens()
		other.SetAdmin("cache_break", report)
	}
	if current.capture && !current.finished {
		current.failed = current.failed || failed
		current.pending = append(current.pending, other.AwaitReplay())
	}
}

func CompleteGatewayRequest(c *gin.Context, info *relaycommon.RelayInfo, success bool) {
	if current := observation(c); current != nil && info != nil && info == current.info {
		current.failed = current.failed || !success
		current.complete = success && !info.StreamStatus.IncompleteEnd() && !c.GetBool("gateway_semantic_failure")
		if current.complete && len(current.snapshot.Attempts) > 0 {
			last := &current.snapshot.Attempts[len(current.snapshot.Attempts)-1]
			if last.Status == 0 {
				last.Status = http.StatusOK
			}
		}
	}
}

func (o *gatewayObservation) finish() {
	if o.finished {
		return
	}
	o.finished = true
	id := ""
	defer func() {
		for _, pending := range o.pending {
			pending.Flush(o.owner, id)
		}
		o.pending = nil
	}()
	parent := context.WithoutCancel(o.owner.Request.Context())
	o.dispatchTraffic()
	if o.complete && o.history != nil && len(o.turn.Output) > 0 && len(o.turn.Input) > 0 {
		ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
		o.history.Commit(ctx, o.turn)
		cancel()
	}
	if !o.capture {
		return
	}
	reason := o.captureReason()
	if reason == "" {
		appmetrics.ObserveReplay("skip", "policy")
		return
	}
	ctx, cancel := context.WithTimeout(parent, 250*time.Millisecond)
	defer cancel()
	if err := replay.Save(ctx, o.snapshot); err != nil {
		reason := "storage"
		if errors.Is(err, replay.ErrCapacity) {
			reason = "capacity"
		}
		appmetrics.ObserveReplay("failure", reason)
		return
	}
	id = o.snapshot.ID
	appmetrics.ObserveReplay("capture", reason)
}
