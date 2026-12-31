package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/modelpath"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/intent"
	"github.com/186526/new-api/setting/decision_setting"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type IntentTransport func(context.Context, *gin.Context, gatewaypolicy.Policy, []byte) ([]byte, error)

var sendIntent IntentTransport

// The relay owns adapter selection and the caller's billing session.
func RegisterIntentTransport(transport IntentTransport) { sendIntent = transport }

func virtualRoute(policy gatewaypolicy.Policy, name string) (gatewaypolicy.Route, bool) {
	if policy.Enabled {
		for _, route := range policy.Routes {
			if route.Name == name {
				return route, true
			}
		}
	}
	return gatewaypolicy.Route{}, false
}

func tokenAllows(c *gin.Context, name string) bool {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	grants, _ := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	limits, _ := grants.(map[string]bool)
	return TokenModelLimitAllows(limits, name)
}

func routeGroups(c *gin.Context, route gatewaypolicy.Route, groups []string) []string {
	if !tokenAllows(c, route.Name) || len(route.TokenIDs) > 0 && !slices.Contains(route.TokenIDs, c.GetInt("token_id")) {
		return nil
	}
	if len(route.Groups) == 0 {
		return groups
	}
	var result []string
	for _, group := range groups {
		if slices.Contains(route.Groups, group) {
			result = append(result, group)
		}
	}
	return result
}

func currentGroups(c *gin.Context) []string {
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	}
	user := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if group == "auto" {
		return service.GetRequestAutoGroups(c, user)
	}
	if group == "" {
		group = user
	}
	return []string{group}
}

// A client must be able to use both the alias and a member in the same group.
func VirtualModels(c *gin.Context, groups []string) []string {
	policy := gatewaypolicy.Get()
	if !policy.Enabled || len(policy.Routes) == 0 {
		return nil
	}
	var aliases []string
	offered := map[string][]string{}
	for _, route := range policy.Routes {
		for _, group := range routeGroups(c, route, groups) {
			if _, ok := offered[group]; !ok {
				offered[group] = model.GetGroupEnabledModels(group)
			}
			if slices.ContainsFunc(route.Members, func(member gatewaypolicy.Member) bool {
				return tokenAllows(c, member.Model) && slices.Contains(offered[group], member.Model)
			}) {
				aliases = append(aliases, route.Name)
				break
			}
		}
	}
	return aliases
}

type routeInput struct {
	format            types.RelayFormat
	request           dto.Request
	vision, countOnly bool
}

func parseRouteInput(path string, raw []byte) (routeInput, error) {
	input := routeInput{}
	switch path {
	case "/v1/responses", "/responses", "/v1/responses/compact":
		input.format, input.request = types.RelayFormatOpenAIResponses, &dto.OpenAIResponsesRequest{}
	case "/v1/messages", "/v1/messages/count_tokens":
		input.format, input.request = types.RelayFormatClaude, &dto.ClaudeRequest{}
	case "/v1/chat/completions", "/v1/completions", "/v1/tokenize":
		input.format, input.request = types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{}
		if path == "/v1/tokenize" && gjson.GetBytes(raw, "input").Exists() {
			input.format, input.request = types.RelayFormatOpenAIResponses, &dto.OpenAIResponsesRequest{}
		}
	default:
		if _, _, _, ok := modelpath.ModelPath(path); !ok || !(strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent") || strings.HasSuffix(path, ":countTokens")) {
			return input, errors.New("unsupported virtual model protocol")
		}
		input.format, input.request = types.RelayFormatGemini, &dto.GeminiChatRequest{}
	}
	if err := common.Unmarshal(raw, input.request); err != nil {
		return input, err
	}
	input.vision = relaycommon.RequestImageCount(input.format, input.request) > 0
	input.countOnly = strings.HasSuffix(path, "/count_tokens") || strings.HasSuffix(path, ":countTokens") || path == "/v1/tokenize"
	return input, nil
}

func (input routeInput) fits(c *gin.Context, member gatewaypolicy.Member) bool {
	if input.vision && !member.Vision {
		return false
	}
	probe := c.Copy()
	common.SetContextKey(probe, constant.ContextKeyOriginalModel, member.Model)
	meta := input.request.GetTokenCountMeta()
	if meta == nil || meta.MaxTokens < 0 || meta.MaxTokens > member.Context {
		return false
	}
	// Discovery must not turn an image URL into a network request.
	for _, file := range meta.Files {
		if file.FileType == "" {
			file.FileType = types.FileTypeFile
		}
	}
	tokens, err := service.CountRequestTokenWithoutMedia(probe, meta, &relaycommon.RelayInfo{RelayFormat: input.format})
	return err == nil && tokens >= 0 && tokens <= member.Context-meta.MaxTokens
}

func (input routeInput) candidates(c *gin.Context, route gatewaypolicy.Route, locked string) []gatewaypolicy.Member {
	groups := routeGroups(c, route, currentGroups(c))
	if len(groups) == 0 {
		return nil
	}
	if common.GetContextKeyString(c, constant.ContextKeyUsingGroup) == "auto" {
		common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, groups)
	}
	offered := service.GetGroupsEnabledModels(groups)
	var candidates []gatewaypolicy.Member
	for _, member := range route.Members {
		if locked != "" && locked != member.Model {
			continue
		}
		if tokenAllows(c, member.Model) && slices.Contains(offered, member.Model) && input.fits(c, member) {
			candidates = append(candidates, member)
		}
	}
	return candidates
}

func duringPeak(route gatewaypolicy.Route, hour int) bool {
	if route.PeakStart > route.PeakEnd {
		return hour >= route.PeakStart || hour < route.PeakEnd
	}
	return hour >= route.PeakStart && hour < route.PeakEnd
}

func chooseMember(members []gatewaypolicy.Member, decision intent.Result, peak bool) string {
	preferCheap := decision.Simple || peak && decision.Reason == "complex"
	for _, member := range members {
		if member.Cheap == preferCheap {
			return member.Model
		}
	}
	for _, member := range members {
		if !member.Cheap {
			return member.Model
		}
	}
	return ""
}

func judgeRoute(c *gin.Context, policy gatewaypolicy.Policy, request intent.Request) intent.Result {
	if !tokenAllows(c, policy.IntentModel) || policy.IntentGroup != "" && !slices.Contains(currentGroups(c), policy.IntentGroup) {
		request.Model = ""
	}
	snapshot, _ := json.Marshal(policy)
	request.PolicyVersion = decision_setting.Version() + common.GenerateHMAC(string(snapshot))
	request.Authorize = func(backend intent.Backend) bool {
		return DecisionBackendAllowed(c, request.Model, backend.Model, backend.Provider, backend.ChannelID)
	}
	return intent.Evaluate(c.Request.Context(), request, func(ctx context.Context, raw []byte) ([]byte, error) {
		if sendIntent == nil {
			return nil, errors.New("intent transport is unavailable")
		}
		return sendIntent(ctx, c, policy, raw)
	})
}

var errVirtualDenied = errors.New("no authorized virtual model member fits this request")

// A script can choose the member, but cannot grant access to the incoming
// alias, widen the member list or remove its capability constraints.
func inputRoute(c *gin.Context, policy gatewaypolicy.Policy, name string) (gatewaypolicy.Route, bool) {
	if original := c.GetString("gateway_input_model"); original != "" && original != name {
		if route, ok := virtualRoute(policy, original); ok {
			return route, true
		}
	}
	return virtualRoute(policy, name)
}

// ResolveVirtualBody operates on a normalized request, including a WebSocket
// response.create stripped of its envelope. The socket's first member is binding.
func ResolveVirtualBody(c *gin.Context, name string, raw []byte, locked string) (string, []byte, error) {
	policy := gatewaypolicy.Get()
	route, ok := inputRoute(c, policy, name)
	if !ok {
		return name, raw, nil
	}
	path := relayconstant.PlaygroundAPIPath(c.Request.URL.Path)
	input, err := parseRouteInput(path, raw)
	if err != nil {
		return "", nil, err
	}
	scriptChoice := name != route.Name
	if scriptChoice {
		if locked != "" && locked != name {
			return "", nil, errVirtualDenied
		}
		locked = name
	}
	candidates := input.candidates(c, route, locked)
	if len(candidates) == 0 {
		return "", nil, errVirtualDenied
	}
	result := intent.Result{Body: raw, Reason: "hook"}
	selected := locked
	if !scriptChoice {
		request := intent.Request{Model: policy.IntentModel, Session: service.GatewaySession(c, raw), Body: raw, Prune: route.Prune, CountOnly: input.countOnly || locked != ""}
		result = judgeRoute(c, policy, request)
	}
	if locked == "" {
		selected = chooseMember(candidates, result, duringPeak(route, time.Now().Hour()))
	} else if !scriptChoice {
		result.Reason = "socket_binding"
	}
	if selected == "" {
		return "", nil, errVirtualDenied
	}
	if input.format != types.RelayFormatGemini {
		result.Body, err = setModelMember(result.Body, selected)
		if err != nil {
			return "", nil, err
		}
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, selected)
	modelpath.Apply(c)
	service.RequestPolicy(c).AddEvent(service.PolicyEvent{Rule: route.Name, Group: common.GetContextKeyString(c, constant.ContextKeyUsingGroup), Decision: service.PolicyDecision{Source: "virtual_model", Action: selected, Reason: result.Reason}})
	c.Set("gateway_virtual_owner", c)
	c.Set("gateway_virtual_model", gin.H{"name": route.Name, "model": selected, "reason": result.Reason, "removed_pairs": result.Removed})
	return selected, result.Body, nil
}

func ResolveVirtualHTTP(c *gin.Context, name string) (string, error) {
	if _, ok := inputRoute(c, gatewaypolicy.Get(), name); !ok {
		return name, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return "", err
	}
	raw, err := storage.Bytes()
	if err != nil {
		return "", err
	}
	member, body, err := ResolveVirtualBody(c, name, raw, "")
	if err != nil {
		return "", err
	}
	return member, InstallGatewayBody(c, body)
}

func InstallGatewayBody(c *gin.Context, raw []byte) error {
	storage, err := common.CreateBodyStorage(raw)
	if err != nil {
		return err
	}
	reader, err := storage.NewReader()
	if err != nil {
		storage.Close()
		return err
	}
	if c.Request.Body != nil {
		c.Request.Body.Close()
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRawBodyStorage, storage)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = reader
	c.Request.ContentLength = storage.Size()
	c.Request.GetBody = storage.NewReader
	return nil
}
