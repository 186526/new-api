package router

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessTokenExemptRoutes are /api routes that never reach dashboard
// authentication, so a personal access token has no rule to satisfy there.
var accessTokenExemptRoutes = []string{
	// Anonymous pages and setup.
	"GET /api/setup",
	"POST /api/setup",
	"GET /api/status",
	"GET /api/uptime/status",
	"GET /api/notice",
	"GET /api/user-agreement",
	"GET /api/privacy-policy",
	"GET /api/about",
	"GET /api/home_page_content",
	"GET /api/ratio_config",
	"GET /api/user/groups",

	// Anonymous account entry points.
	"GET /api/verification",
	"GET /api/reset_password",
	"POST /api/user/reset",
	"POST /api/user/register",
	"POST /api/invite/resolve",
	"POST /api/invite/send-code",
	"POST /api/invite/verify",
	"POST /api/invite/claim",
	"POST /api/invite/status",
	"GET /api/user/login/encryption-key",
	"POST /api/user/login",
	"POST /api/user/login/2fa",
	"POST /api/user/login/verify",
	"POST /api/user/login/passkey/begin",
	"POST /api/user/login/passkey/finish",
	"POST /api/user/passkey/login/begin",
	"POST /api/user/passkey/login/finish",
	"GET /api/oauth/wechat",
	"GET /api/oauth/telegram/login",
	"GET /api/oauth/telegram/bind/:flow_token",

	// Browser session cookie endpoints.
	"POST /api/user/auth/refresh",
	"POST /api/user/auth/logout",

	// Payment callbacks.
	"POST /api/stripe/webhook",
	"POST /api/creem/webhook",
	"POST /api/waffo/webhook",
	"POST /api/waffo-pancake/webhook/:env",
	"GET /api/user/epay/notify",
	"POST /api/user/epay/notify",
	"GET /api/subscription/epay/notify",
	"POST /api/subscription/epay/notify",
	"GET /api/subscription/epay/return",
	"POST /api/subscription/epay/return",

	// API key authentication (TokenAuthReadOnly).
	"GET /api/usage/token/",
}

// accessTokenHelperRoutes are declared through handlePermissionRoute outside
// channelPermissionRoutes.
var accessTokenHelperRoutes = map[string]authz.Permission{
	"GET /api/task_plugin_options":                         authz.TaskPluginBind,
	"GET /api/audit":                                       authz.AuditRead,
	"GET /api/channel/:id/custom_tools":                    authz.ChannelRead,
	"PUT /api/channel/:id/custom_tools/:operation":         authz.ChannelSensitiveWrite,
	"POST /api/channel/:id/custom_tools/:operation/verify": authz.ChannelWrite,
}

func newAccessTokenScopeTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// A permission route that is also in the static table panics here.
	require.NotPanics(t, func() {
		SetApiRouter(engine)
		SetDashboardRouter(engine)
		SetPlaygroundRouter(engine)
		SetRelayRouter(engine)
		SetTaskPluginProtocolRouter(engine)
		SetVideoRouter(engine)
		SetTaskRouter(engine)
	})
	return engine
}

// Gin registers a group declared at "/hooks/" as a tree node "/hooks" that
// holds GET "" and POST "", so a prefix entry declares that group.
var accessTokenGroupRoutes = []string{
	"GET /api/user/hooks",
	"POST /api/user/hooks",
	"POST /pg/hookjs/test",
}

func TestAccessTokenRouteRulesCoverEveryDashboardRoute(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	exempt := map[string]bool{}
	for _, key := range accessTokenExemptRoutes {
		exempt[key] = true
	}
	registered := map[string]bool{}
	panel := map[string]bool{}
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") && !strings.HasPrefix(route.Path, "/pg/") {
			continue
		}

		key := route.Method + " " + route.Path
		registered[key] = true
		if !exempt[key] {
			panel[key] = true
		}
		for _, group := range accessTokenGroupRoutes {
			if key == group {
				panel[group] = true
			}
		}
	}
	for _, key := range accessTokenExemptRoutes {
		assert.True(t, registered[key], "exempt route %s is no longer registered", key)
	}

	declared := map[string]int{}
	for _, key := range middleware.AccessTokenRouteRuleKeys() {
		declared[key]++
	}
	for key := range panel {
		assert.Equal(t, 1, declared[key], "panel route %s must be declared exactly once", key)
	}
	for key := range declared {
		assert.True(t, panel[key], "declared route %s is not a registered panel route", key)
	}

	permissionRoutes := map[string]authz.Permission{}
	for _, route := range channelPermissionRoutes {
		permissionRoutes[route.method+" "+joinPaths("/api/channel", route.path)] = route.permission
	}
	for key, permission := range accessTokenHelperRoutes {
		permissionRoutes[key] = permission
	}
	for key, permission := range permissionRoutes {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, service.AccessTokenScopeOf(permission), rule.Scope(), key)
	}

	const batchRedactionRoute = "PUT /api/token/redaction/batch"
	rule, ok := middleware.AccessTokenRouteRule(batchRedactionRoute)
	require.True(t, ok, batchRedactionRoute)
	assert.Equal(t, "scope", rule.Kind(), batchRedactionRoute)
	assert.Equal(t, "api_key:write", rule.Scope(), batchRedactionRoute)
}

func TestExpiredSystemInstanceCleanupUsesDedicatedWriteRoute(t *testing.T) {
	const cleanupRoute = "/api/system-info/expired-instances"
	for _, route := range newAccessTokenScopeTestEngine(t).Routes() {
		if route.Method == "DELETE" && route.Path == cleanupRoute {
			require.True(t, strings.HasSuffix(route.Handler, ".DeleteExpiredSystemInstances"), route.Handler)
			rule, ok := middleware.AccessTokenRouteRule("DELETE " + cleanupRoute)
			require.True(t, ok)
			assert.Equal(t, "scope", rule.Kind())
			assert.Equal(t, "ops:write", rule.Scope())
			return
		}
	}
	t.Fatal("the dedicated expired instance cleanup route is not registered")
}

func TestAccessTokenCatalogCoversEveryPermission(t *testing.T) {
	catalog := service.AccessTokenCatalog(1, common.RoleRootUser)
	scopes := map[string]bool{}
	resources := map[string]int{}
	for _, group := range catalog {
		for _, resource := range group.Resources {
			resources[resource.Resource]++
			for _, action := range resource.Actions {
				scopes[resource.Resource+":"+action.Action] = true
			}
		}
	}
	for _, permission := range authz.AllPermissions() {
		assert.True(t, scopes[service.AccessTokenScopeOf(permission)], "root catalog lacks %s", service.AccessTokenScopeOf(permission))
	}
	for resource, count := range resources {
		assert.Equal(t, 1, count, "resource %s appears in more than one catalog entry", resource)
	}
}

func TestAccessTokenVerificationScopesAreAllListed(t *testing.T) {
	files, err := filepath.Glob("../service/*.go")
	require.NoError(t, err)
	fileSet := token.NewFileSet()
	var scopes []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, file, nil, 0)
		require.NoError(t, err)
		for _, declaration := range parsed.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if !strings.HasPrefix(name.Name, "VerificationScope") || i >= len(value.Values) {
						continue
					}
					literal, ok := value.Values[i].(*ast.BasicLit)
					require.True(t, ok, name.Name)
					scope, err := strconv.Unquote(literal.Value)
					require.NoError(t, err)
					scopes = append(scopes, scope)
				}
			}
		}
	}
	require.NotEmpty(t, scopes)
	for _, scope := range scopes {
		_, listed := service.AccessTokenVerificationScope(scope)
		assert.True(t, listed, "verification scope %s has no access token rule", scope)
	}
}

func dashboardScopedToken(t *testing.T, user model.User, scopes ...string) string {
	t.Helper()
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	raw := model.AccessTokenPrefix + suffix
	personal := model.UserAccessToken{Name: user.Username, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
	require.NoError(t, personal.SetScopes(scopes))
	require.NoError(t, model.CreateUserAccessToken(user.Id, &personal, service.AccessTokenMaxPerUser))
	return raw
}

func TestDashboardPerfMetricsRequiresAdminReadAccess(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.PerfMetric{}, &model.QuotaRefundReceipt{}, &model.PerfMetricDistributionRow{}))
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		name, scope string
		role, want  int
	}{
		{"guest", "", 0, http.StatusUnauthorized},
		{"member", "log:read", common.RoleCommonUser, http.StatusForbidden},
		{"admin-profile", "profile:read", common.RoleAdminUser, http.StatusForbidden},
		{"admin-log", "log:read", common.RoleAdminUser, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/data/perf-metrics/summary", nil)
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, model.DB.Create(&user).Error)
				req.Header.Set("Authorization", "Bearer "+dashboardScopedToken(t, user, tc.scope))
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, tc.want, recorder.Code)
			assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
		})
	}
}

func setupChannelScopeTest(t *testing.T) (model.User, model.Channel) {
	t.Helper()
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.UserSession{}, &model.AuditLog{}, &model.Channel{}, &model.Option{}))
	user := model.User{Username: "channel-review", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&user).Error)
	channel := model.Channel{
		Type: 1, Name: "channel", Group: "default", Models: "example", Tag: new("review"),
		Key: "first\nsecond", ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
		HeaderOverride: new(`{"X-Route":"private-header"}`),
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	return user, channel
}

func TestChannelSensitiveAccessTokenScope(t *testing.T) {
	user, channel := setupChannelScopeTest(t)
	engine := gin.New()
	SetApiRouter(engine)
	request := func(bearer, method, path, body string) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/channel/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)
		require.Equal(t, http.StatusOK, recorder.Code)
		return recorder.Body.String()
	}
	id := strconv.Itoa(channel.Id)
	reader := dashboardScopedToken(t, user, "channel:read")
	writer := dashboardScopedToken(t, user, "channel:write")
	operator := dashboardScopedToken(t, user, "channel:operate")
	full := dashboardScopedToken(t, user, "channel:read", "channel:write", "channel:sensitive_write")
	session, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "channel-test")
	require.NoError(t, err)
	read := request(reader, http.MethodGet, id, "")
	require.Contains(t, read, `"success":true`)
	assert.NotContains(t, read, "private-header")
	assert.Contains(t, request(full, http.MethodGet, id, ""), "private-header")
	assert.Contains(t, request(session.AccessToken, http.MethodGet, id, ""), "private-header")
	rename := request(writer, http.MethodPut, "", `{"id":`+id+`,"name":"renamed"}`)
	require.Contains(t, rename, `"success":true`)
	assert.NotContains(t, rename, "private-header")
	update := `{"id":` + id + `,"header_override":"{}"}`
	assert.Contains(t, request(writer, http.MethodPut, "", update), `"success":false`)
	assert.Contains(t, request(writer, http.MethodPut, "tag", `{"tag":"review","header_override":"{}"}`), `"success":false`)
	assert.Contains(t, request(operator, http.MethodPost, "multi_key/manage", `{"channel_id":`+id+`,"action":"delete_key","key_index":0}`), `"success":false`)
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "renamed", stored.Name)
	assert.Equal(t, channel.HeaderOverride, stored.HeaderOverride)
	assert.Equal(t, channel.Key, stored.Key)
	assert.Contains(t, request(full, http.MethodPut, "", update), `"success":true`)
}
