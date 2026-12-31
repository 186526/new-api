package relay

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relay/channel"
	"github.com/186526/new-api/relay/channel/vertex"
	relaycommon "github.com/186526/new-api/relay/common"
	media "github.com/186526/new-api/relay/decision"
	kit "github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (run *decisionRun) flags() (long, images bool) {
	if run.input.Protocol == kit.SystemOne {
		long = HeadersEnabled(run.ctx.GetHeader(SystemOneLongContextHeader))
		images = HeadersEnabled(run.ctx.GetHeader(SystemOneImagesHeader))
	}
	if cfg := run.info.ChannelSetting.Decision; cfg != nil {
		long = long || cfg.AllowLongContext
		images = images || cfg.AllowImages
	}
	return
}

func (run *decisionRun) prepare(target common.DecisionTarget, converted *kit.Conversion) (*media.Payload, *types.NewAPIError) {
	cfg := run.info.ChannelSetting.Decision
	restricted := target.Provider == "openrouter" && cfg != nil && cfg.Region != ""
	base := converted.Body
	var err error
	if restricted {
		// Only an administrator override may establish a regional allowlist.
		base, err = sjson.DeleteBytes(base, "provider.only")
		if err != nil || gjson.GetBytes(base, "provider.only").Exists() {
			return nil, decisionError(400, errors.New("invalid decision supplier preference"))
		}
	}
	raw, err := relaycommon.ApplyParamOverrideWithRelayInfo(base, run.info)
	if err != nil {
		return nil, decisionError(400, err)
	}
	if !bytes.Equal(raw, converted.Body) {
		for _, key := range []string{"model", "input", "state", "questions", "assets", "images", "mode", "store"} {
			if gjson.GetBytes(raw, key).Raw != gjson.GetBytes(converted.Body, key).Raw {
				return nil, decisionError(400, errors.New("decision override changes protected fields"))
			}
		}
	}
	if target.Provider == "openrouter" {
		if restricted {
			raw, err = restrictDecisionSuppliers(raw, gjson.GetBytes(converted.Body, "provider.only"))
			if err != nil {
				return nil, decisionError(403, err)
			}
		}
		raw, err = sjson.SetBytes(raw, "provider.allow_fallbacks", false)
		if err == nil && !converted.Target.Store {
			raw, err = sjson.SetBytes(raw, "provider.data_collection", "deny")
		}
		if err != nil {
			return nil, decisionError(400, err)
		}
	}
	converted.Body = raw
	long, images := run.flags()
	multipart := target.Provider == "typesafe" && target.Protocol == kit.SystemOne
	if multipart && !images && gjson.GetBytes(raw, "assets").Exists() {
		return nil, decisionError(422, errors.New("decision images must be enabled"))
	}
	payload, err := run.media.Prepare(run.ctx.Request.Context(), converted, multipart)
	if errors.Is(err, media.ErrTooLarge) {
		return nil, decisionError(413, err)
	}
	if err != nil {
		return nil, decisionInvalid(run.input.Protocol, err)
	}
	if multipart {
		if problems := ValidateSystemOneBody(payload.Resolved, long, images); len(problems) > 0 {
			return nil, systemOneValidationRefusal(problems)
		}
	}
	return payload, nil
}

func restrictDecisionSuppliers(raw []byte, requested gjson.Result) ([]byte, error) {
	approved := gjson.GetBytes(raw, "provider.only")
	denied := errors.New("decision supplier restriction required")
	if !approved.IsArray() || requested.Exists() && !requested.IsArray() {
		return nil, denied
	}
	allowed := make(map[string]bool)
	for _, supplier := range requested.Array() {
		allowed[supplier.Str] = true
	}
	var suppliers []string
	for _, supplier := range approved.Array() {
		if strings.TrimSpace(supplier.Str) == "" {
			return nil, denied
		}
		if !requested.Exists() || allowed[supplier.Str] {
			suppliers = append(suppliers, supplier.Str)
		}
	}
	if len(suppliers) == 0 {
		return nil, denied
	}
	return sjson.SetBytes(raw, "provider.only", suppliers)
}

func (run *decisionRun) submit(target common.DecisionTarget, converted *kit.Conversion, log gin.H) ([]byte, bool, *types.NewAPIError) {
	payload, failure := run.prepare(target, converted)
	if failure != nil {
		return nil, false, failure
	}
	req, err := run.request(target, payload)
	if err != nil {
		return nil, false, decisionError(400, errors.New("invalid decision channel configuration"))
	}
	if failure = run.reserve(converted.Target, payload, log); failure != nil {
		req.Body.Close()
		return nil, false, failure
	}
	info := run.info
	info.DecisionWireHash = sha256.Sum256(payload.Body)
	info.DecisionWireTarget = req.URL.String()
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	resp, err := channel.DoRequest(run.ctx, req, info)
	if err != nil {
		var upstream *types.NewAPIError
		if errors.As(err, &upstream) {
			if upstream.GetErrorCode() != types.ErrorCodeDoRequestFailed {
				return nil, false, upstream
			}
			log["connected"] = connected.Load()
			return nil, !connected.Load() && !info.ClientCanceledUpstream, decisionError(502, errors.New("decision upstream unavailable"))
		}
		return nil, false, decisionError(502, errors.New("decision transport failed"))
	}
	defer resp.Body.Close()
	log["status"] = resp.StatusCode
	raw, err := readSystemOneUpstreamBody(resp)
	if err != nil {
		return nil, false, decisionError(502, errors.New("invalid decision response encoding or size"))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return run.upstreamFailure(resp, converted, raw, log)
	}
	return run.decode(converted, raw, log)
}

func (run *decisionRun) upstreamFailure(resp *http.Response, converted *kit.Conversion, raw []byte, log gin.H) ([]byte, bool, *types.NewAPIError) {
	status := resp.StatusCode
	usage, _ := kit.ParseUsage(converted.Target.Protocol, raw)
	if usage != nil && usage.Input+usage.Output > 0 {
		run.settle(usage, log)
	}
	if run.input.Protocol == kit.SystemOne && converted.Target.Protocol == kit.SystemOne {
		retry := resp.Header.Get("Retry-After")
		if upstream := systemOneUpstreamError(status, raw, retry); upstream != nil {
			if retry != "" {
				run.ctx.Header("Retry-After", retry)
			}
			return nil, false, upstream
		}
	}
	if status < 400 {
		status = 502
	}
	safe := status == 429 && converted.Target.Protocol == kit.Gemini && gjson.GetBytes(raw, "error.status").String() == "RESOURCE_EXHAUSTED" && !gjson.GetBytes(raw, "usage").Exists()
	return nil, safe, decisionError(status, errors.New("decision upstream rejected request"))
}

func (run *decisionRun) request(target common.DecisionTarget, payload *media.Payload) (*http.Request, error) {
	info := run.info
	base := strings.TrimRight(info.ChannelBaseUrl, "/")
	if base == "" {
		base = target.BaseURL
	}
	endpoint := base + target.Path
	headers := http.Header{}
	switch info.ChannelType {
	case constant.ChannelTypeAdvancedCustom, constant.ChannelCloudflare, constant.ChannelTypeVertexAi:
		if info.ChannelType == constant.ChannelTypeAdvancedCustom {
			defer func(original string) { info.OriginModelName = original }(info.OriginModelName)
			info.OriginModelName = run.ctx.GetString("decision_model")
		}
		adapter := GetAdaptor(info.ApiType)
		adapter.Init(info)
		var err error
		endpoint, err = adapter.GetRequestURL(info)
		if err != nil {
			return nil, err
		}
		if info.ChannelType == constant.ChannelCloudflare {
			if strings.HasPrefix(info.UpstreamModelName, "clef-") {
				endpoint = strings.TrimSuffix(endpoint, info.UpstreamModelName) + "@cf/cloudflare/" + info.UpstreamModelName
			}
			if cfg := info.ChannelSetting.Decision; cfg != nil && cfg.Path != "" {
				endpoint = base + cfg.Path
			}
		}
		if v, ok := adapter.(*vertex.Adaptor); ok {
			endpoint, err = vertexDecisionURL(info, v)
			if err != nil {
				return nil, err
			}
			if info.ChannelOtherSettings.VertexKeyType == dto.VertexKeyTypeAPIKey {
				headers.Set("x-goog-api-key", info.ApiKey)
			}
		}
		if err = adapter.SetupRequestHeader(run.ctx, &headers, info); err != nil {
			return nil, err
		}
	default:
		switch target.Auth {
		case "api-key", "x-api-key", "x-goog-api-key":
			headers.Set(target.Auth, info.ApiKey)
		case "bearer":
			headers.Set("Authorization", "Bearer "+info.ApiKey)
		default:
			return nil, errors.New("invalid decision authentication")
		}
	}
	if target.Protocol == kit.SystemOne {
		long, images := run.flags()
		if long {
			headers.Set(SystemOneLongContextHeader, "true")
		}
		if images {
			headers.Set(SystemOneImagesHeader, "true")
		}
		if run.input.Protocol == kit.SystemOne && target.Provider == "typesafe" {
			query := run.ctx.Request.URL.Query()
			for key := range query {
				if strings.Contains(strings.ToLower(key), "key") || strings.Contains(strings.ToLower(key), "token") {
					query.Del(key)
				}
			}
			if len(query) > 0 {
				endpoint += "?" + query.Encode()
			}
		}
	}
	req, err := http.NewRequestWithContext(run.ctx.Request.Context(), http.MethodPost, endpoint, bytes.NewReader(payload.Body))
	if err != nil {
		return nil, err
	}
	req.Header = headers
	if err = channel.ApplyHeaderOverride(info, run.ctx, req); err != nil {
		return nil, err
	}
	headers.Set("Content-Type", payload.ContentType)
	headers.Set("Accept-Encoding", "gzip")
	return req, nil
}

func vertexDecisionURL(info *relaycommon.RelayInfo, adapter *vertex.Adaptor) (string, error) {
	project := adapter.AccountCredentials.ProjectID
	if project == "" {
		project = info.ChannelOtherSettings.VertexProjectID
	}
	if project == "" {
		return "", errors.New("missing vertex project")
	}
	region := vertex.GetModelRegion(info.ApiVersion, info.UpstreamModelName)
	if cfg := info.ChannelSetting.Decision; cfg != nil && cfg.Region != "" {
		region = cfg.Region
	}
	if region == "" {
		region = "global"
	}
	base := strings.TrimRight(info.ChannelBaseUrl, "/")
	if base == "" || base == "https://aiplatform.googleapis.com" {
		base = "https://aiplatform.googleapis.com"
		if region == "us" || region == "eu" {
			base = "https://aiplatform." + region + ".rep.googleapis.com"
		}
	}
	if region != "global" && region != "us" && region != "eu" {
		return "", errors.New("invalid vertex decision region")
	}
	return fmt.Sprintf("%s/v1beta1/projects/%s/locations/%s/decisions", base, url.PathEscape(project), region), nil
}

func TestDecisionChannel(ctx *gin.Context, ch *model.Channel, name string) *types.NewAPIError {
	raw, err := common.Marshal(gin.H{"model": name, "state": "hello", "questions": gin.H{"test": gin.H{"type": "noul", "instructions": "Is this a greeting?"}}})
	if err != nil {
		return decisionError(400, err)
	}
	input, err := kit.Parse(kit.SystemOne, raw)
	if err != nil {
		return decisionError(400, err)
	}
	info, err := relaycommon.GenRelayInfo(ctx, kit.SystemOne, &dto.SystemOneRequest{Model: name, RawBody: raw}, nil)
	if err != nil {
		return decisionError(400, err)
	}
	info.IsChannelTest = true
	run := decisionRun{ctx: ctx, info: info, input: input, noBilling: true}
	_, _, failure := run.attempt(ch, name)
	return failure
}
