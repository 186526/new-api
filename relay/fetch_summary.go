package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/websearch"
	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/186526/new-api/service/websearch/request"
	"github.com/186526/new-api/service/websearch/response"
	"github.com/186526/new-api/setting/gatewaypolicy"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type fetchSummary struct {
	model, group, language string
	cache                  request.SummaryCache
}

func prepareFetchSummary(c *gin.Context, target string, ttlSeconds int) fetchSummary {
	policy := gatewaypolicy.Get()
	name := strings.TrimSpace(policy.SummaryModel)
	summary := fetchSummary{language: request.LanguageOf(target)}
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	if !policy.Enabled || name == "" || userID <= 0 || common.IsSystemOneModel(name) {
		return summary
	}
	if common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		limits, _ := common.GetContextKeyType[map[string]bool](c, constant.ContextKeyTokenModelLimit)
		if !middleware.TokenModelLimitAllows(limits, name) {
			return summary
		}
	}
	group := authorizedSummaryGroup(c, strings.TrimSpace(policy.SummaryGroup))
	if group == "" {
		return summary
	}
	if pin, pinned, _ := service.GetChannelConstraints(c).ResolvedPin(); pinned && !model.IsChannelEnabledForGroupModel(group, name, pin.ChannelId) {
		return summary
	}
	configured, err := model.IsModelConfiguredForGroups([]string{group}, name)
	if err != nil || !configured {
		return summary
	}
	ctx := abstract.WithCacheTenant(c.Request.Context(), userID)
	summary.model, summary.group = name, group
	summary.cache = request.NewSummaryCache(ctx, target, request.CacheTTL(false, ttlSeconds))
	return summary
}

func authorizedSummaryGroup(c *gin.Context, configured string) string {
	user := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "auto" {
		group = common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
	}
	if configured != "" {
		group = configured
	}
	token := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	if token == "auto" {
		if !slices.Contains(service.GetRequestAutoGroups(c, user), group) {
			return ""
		}
	} else {
		if token == "" {
			token = user
		}
		if group != token {
			return ""
		}
	}
	if !service.IsUserSelectableGroup(user, group) {
		return ""
	}
	return group
}

func (summary fetchSummary) render(c *gin.Context, answer websearch.Answer) (websearch.Answer, error) {
	page := gjson.GetBytes(answer.Body, "content")
	if page.Type != gjson.String || strings.TrimSpace(page.Str) == "" {
		return answer, nil
	}
	if language, classified := answer.Meta.LocalLanguage(); classified {
		summary.language = language
	} else if summary.language == "" {
		summary.language = request.LanguageOf(answer.Meta.FinalURL)
	}
	if answer.Meta.NoStore || !request.SummaryMayCache(answer.Header) {
		summary.cache = request.SummaryCache{}
	}
	title := gjson.GetBytes(answer.Body, "title").String()
	content, state := summary.text(c, page.Str)
	if state == "fallback" {
		fallback := request.SummaryFallback(title, page.Str, summary.language)
		title, content = fallback.Title, fallback.Content
	}
	// The native page's length, validators and digest describe a different representation.
	answer.Header = http.Header{"Cache-Control": {"no-store"}}
	body, err := response.MarshalFetchSummary(title, content, state)
	answer.Body = body
	return answer, err
}

func (summary fetchSummary) text(c *gin.Context, content string) (string, string) {
	if summary.model == "" {
		return "", "fallback"
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	template := strings.Join([]string{"fetch-summary-v1", fetchSummaryPrompt, summary.model, summary.group, summary.language}, "\x00")
	digest := request.CacheKeyFor(template, content)
	result, cached, err := summary.cache.GetOrGenerate(ctx, digest, func() (string, error) {
		return summary.generate(ctx, c, content)
	})
	if err != nil {
		return "", "fallback"
	}
	if cached {
		return result, "cached"
	}
	return result, "generated"
}

func (summary fetchSummary) generate(ctx context.Context, c *gin.Context, content string) (string, error) {
	sections := request.SummarySections(content, summary.language)
	if len(sections) == 0 {
		return "", errors.New("page exceeds summary input limit")
	}
	var result strings.Builder
	for _, section := range sections {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		text, err := summary.complete(ctx, c, section.Text)
		if err != nil {
			return "", err
		}
		if result.Len() > 0 {
			result.WriteString("\n\n")
		}
		fmt.Fprintf(&result, "[offset=%d max_chars=%d]\n%s", section.Offset, section.Length, text)
		if result.Len() > 47<<10 {
			return "", errors.New("summary exceeds answer limit")
		}
	}
	return result.String(), nil
}
