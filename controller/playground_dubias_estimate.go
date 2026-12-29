package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/dubias"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/billing_setting"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/186526/new-api/tokenkit"
	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/gin-gonic/gin"
)

type dubiasPlan struct {
	Options    dubias.Options
	Group      string
	Challenges []lmfpd.Challenge
	BuiltAt    string
	Digest     string
	Pricing    string
	Candidates []string
}

func PlaygroundDubiasEstimate(c *gin.Context) {
	options := dubias.Options{Protocol: "chat", Parallel: true}
	if !readDubiasRequest(c, &options, 4096) {
		return
	}
	owner, ok := middleware.GetSessionAuthIdentity(c)
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if !ok || !options.Valid() || constant.IsInternalCapabilityModel(options.Model) {
		dubiasInvalid(c, 400)
		return
	}
	plan := dubiasPlan{Options: options, Group: group}
	groups, err := plan.groups(c.Request.Context(), common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	if err != nil {
		dubiasRoundError(c, err)
		return
	}
	if len(groups) == 0 {
		dubiasInvalid(c, 400)
		return
	}
	plan.Candidates = groups
	challenges, err := lmfpd.GenerateChallenges(3)
	if err != nil {
		dubiasUnavailable(c, err)
		return
	}
	plan.Challenges = challenges
	estimate, _, err := plan.prepare(c)
	if err != nil {
		dubiasUnavailable(c, err)
		return
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		dubiasUnavailable(c, err)
		return
	}
	estimate.Ticket, estimate.ExpiresAt, err = model.CreateDubiasQuote(c.Request.Context(), owner, string(raw))
	if err != nil {
		dubiasRoundError(c, err)
		return
	}
	c.JSON(http.StatusOK, estimate)
}

func (plan dubiasPlan) groups(ctx context.Context, userGroup string) ([]string, error) {
	if plan.Options.Protocol == "gemini" {
		if _, err := relaycommon.GeminiModelPath(plan.Options.Model); err != nil {
			return nil, nil
		}
	}
	groups := []string{plan.Group}
	if plan.Group == "auto" {
		groups = service.GetUserAutoGroup(userGroup)
	}
	return model.EnabledGroupsForModel(ctx, groups, plan.Options.Model)
}

func dubiasRoundError(c *gin.Context, err error) {
	status, key := http.StatusServiceUnavailable, i18n.MsgDubiasUnavailable
	switch {
	case errors.Is(err, model.ErrDubiasConflict):
		status, key = http.StatusConflict, i18n.MsgDubiasExpired
	case errors.Is(err, model.ErrDubiasBusy):
		status, key = http.StatusTooManyRequests, i18n.MsgDubiasBusy
	}
	if status != http.StatusConflict {
		c.Header("Retry-After", "5")
	}
	writePlaygroundError(c, types.NewErrorWithStatusCode(errors.New(i18n.T(c, key)), types.ErrorCodeInvalidRequest, status))
}

func (plan *dubiasPlan) prepare(c *gin.Context) (dubias.Estimate, []dubias.Request, error) {
	var requests []dubias.Request
	estimate := dubias.Estimate{Options: plan.Options, Group: plan.Group}
	scorer, err := dubias.Detector(c.Request.Context())
	if err != nil {
		return estimate, nil, err
	}
	plan.BuiltAt = scorer.BuiltAt()
	estimate.BuiltAt = plan.BuiltAt
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	plan.Pricing = plan.pricing(userGroup)
	for _, challenge := range plan.Challenges {
		if err := c.Request.Context().Err(); err != nil {
			return estimate, nil, err
		}
		var image []byte
		if plan.Options.Image {
			image, err = dubias.RenderPrompt(challenge.Prompt)
			if err != nil {
				return estimate, nil, err
			}
		}
		request, err := plan.Options.Build(challenge.Prompt, challenge.ExpectedCount, image)
		if err != nil {
			return estimate, nil, err
		}
		requests = append(requests, request)
	}
	estimate.Detection = plan.price(c, requests)
	if plan.Options.Tokenizer {
		probes, err := plan.probes(c)
		if err != nil {
			return estimate, nil, err
		}
		estimate.Typical = plan.price(c, slices.Concat(probes[:11], probes[21:]))
		estimate.Full = plan.price(c, probes)
		requests = append(requests, probes...)
	}
	signature, err := json.Marshal([]any{"dubias-v3", dubias.RenderVersion, dubias.ProbeVersion, estimate, requests, plan.Pricing})
	plan.Digest = fmt.Sprintf("%x", sha256.Sum256(signature))
	return estimate, requests[:3], err
}

func (plan dubiasPlan) probes(c *gin.Context) ([]dubias.Request, error) {
	texts, err := dubias.ProbeTexts()
	if err != nil {
		return nil, err
	}
	probes := make([]dubias.Request, 0, len(texts))
	for _, text := range texts {
		if err := c.Request.Context().Err(); err != nil {
			return nil, err
		}
		probe, err := plan.Options.Build(text, 0, nil)
		if err != nil {
			return nil, err
		}
		probes = append(probes, probe)
	}
	return probes, nil
}

func (plan dubiasPlan) pricing(userGroup string) string {
	name := helper.ResolveBillingModelName(plan.Options.Model)
	expr, _ := billing_setting.GetBillingExpr(name)
	price, fixed := ratio_setting.GetModelPrice(name, false)
	ratio, found, _ := ratio_setting.GetModelRatio(name)
	image, _ := ratio_setting.GetImageRatio(name)
	rates := make([]float64, len(plan.Candidates))
	for index, group := range plan.Candidates {
		rates[index] = service.GetUserGroupRatio(userGroup, group)
	}
	values, _ := json.Marshal([]any{name, userGroup, plan.Candidates, rates, common.QuotaPerUnit, billing_setting.GetBillingMode(name), expr, price, fixed, ratio, found, image, ratio_setting.GetCompletionRatio(name)})
	return fmt.Sprintf("%x", sha256.Sum256(values))
}

func (plan dubiasPlan) price(c *gin.Context, requests []dubias.Request) *dubias.Price {
	if !helper.HasPriceOrRatioEntry(helper.ResolveBillingModelName(plan.Options.Model)) {
		return nil
	}
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	rates := map[float64]string{}
	for _, group := range plan.Candidates {
		rates[service.GetUserGroupRatio(userGroup, group)] = group
	}
	var result *dubias.Price
	for _, group := range rates {
		plan.Group = group
		total := plan.priceGroup(c, requests)
		if total == nil {
			return nil
		}
		if result == nil {
			result = total
			continue
		}
		result.Min = min(result.Min, total.Min)
		result.Max = max(result.Max, total.Max)
	}
	return result
}

func (plan dubiasPlan) priceGroup(c *gin.Context, requests []dubias.Request) *dubias.Price {
	total := new(dubias.Price)
	for _, req := range requests {
		item, ok := plan.priceRequest(c, req)
		if !ok {
			return nil
		}
		total.Min += item.Min
		total.Max += item.Max
		total.Input += item.Input
		total.Output += item.Output
	}
	return total
}

func (plan dubiasPlan) priceRequest(c *gin.Context, req dubias.Request) (dubias.Price, bool) {
	var item dubias.Price
	info := &relaycommon.RelayInfo{OriginModelName: plan.Options.Model, UsingGroup: plan.Group, UserGroup: common.GetContextKeyString(c, constant.ContextKeyUserGroup), ChannelMeta: &relaycommon.ChannelMeta{}}
	switch plan.Options.Protocol {
	case "chat":
		info.Request, info.RelayFormat = new(dto.GeneralOpenAIRequest), types.RelayFormatOpenAI
	case "responses":
		info.Request, info.RelayFormat = new(dto.OpenAIResponsesRequest), types.RelayFormatOpenAIResponses
	case "messages":
		info.Request, info.RelayFormat = new(dto.ClaudeRequest), types.RelayFormatClaude
	case "gemini":
		info.Request, info.RelayFormat = new(dto.GeminiChatRequest), types.RelayFormatGemini
	}
	if err := json.Unmarshal(req.Body, info.Request); err != nil {
		return item, false
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, plan.Options.Model)
	meta := info.Request.GetTokenCountMeta()
	input, err := service.CountRequestToken(c, meta, info)
	if err != nil || input <= 0 {
		return item, false
	}
	item.Input = input
	item.Output = 1
	if req.Expected > 0 {
		item.Output = tokenkit.Count(plan.Options.Model, strings.TrimSpace(strings.Repeat("123 ", req.Expected)))
	}
	usage := &dto.Usage{PromptTokens: input, CompletionTokens: item.Output, TotalTokens: input + item.Output}
	if len(meta.Files) > 0 {
		meta.Files = nil
		base, err := service.CountRequestToken(c, meta, info)
		if err != nil {
			return item, false
		}
		usage.PromptTokensDetails.ImageTokens = max(0, input-base)
	}
	requestInput, err := helper.BuildBillingExprRequestInputFromRequest(info.Request, plan.headers())
	if err != nil {
		return item, false
	}
	requestInput.Body = req.Body
	info.BillingRequestInput = &requestInput
	info.PriceData, err = helper.ModelPriceHelper(c, info, input, meta)
	if err != nil || info.QuotaClamp != nil {
		return item, false
	}
	return plan.priceVariants(c, info, usage, item)
}

func (plan dubiasPlan) headers() map[string]string {
	headers := map[string]string{"Content-Type": "application/json"}
	if plan.Options.Protocol == "messages" {
		headers["Anthropic-Version"] = "2023-06-01"
		if plan.Options.Tier != "" {
			headers["Anthropic-Beta"] = "fast-mode-2026-02-01"
		}
	}
	return headers
}

func (plan dubiasPlan) priceVariants(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, item dubias.Price) (dubias.Price, bool) {
	quota, ok := service.EstimateDubiasCharge(c, info, usage)
	if !ok {
		return item, false
	}
	item.Min, item.Max = quota, quota
	if info.TieredBillingSnapshot == nil {
		return item, true
	}
	original := *info.BillingRequestInput
	for _, mask := range []int{1, 2, 3} {
		var fields map[string]json.RawMessage
		if json.Unmarshal(original.Body, &fields) != nil {
			return item, false
		}
		filtered := original
		if mask&1 != 0 {
			delete(fields, "service_tier")
			delete(fields, "speed")
			filtered.Headers = map[string]string{"Content-Type": "application/json"}
		}
		if mask&2 != 0 {
			for _, key := range []string{"reasoning_effort", "reasoning", "thinking", "output_config", "generationConfig"} {
				delete(fields, key)
			}
		}
		filtered.Body, _ = json.Marshal(fields)
		info.BillingRequestInput = &filtered
		amount, ok := service.EstimateDubiasCharge(c, info, usage)
		if !ok {
			return item, false
		}
		item.Min = min(item.Min, amount)
		item.Max = max(item.Max, amount)
	}
	return item, true
}
