package router

import (
	"strings"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/controller"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/relay"
	"github.com/186526/new-api/relay/modelpath"
	"github.com/186526/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

func SetRelayRouter(router *gin.Engine) {
	router.Use(middleware.CORS())
	router.Use(middleware.DecompressRequestMiddleware())
	router.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	router.Use(middleware.StatsMiddleware())
	// https://platform.openai.com/docs/api-reference/introduction
	modelsRouter := router.Group("/v1/models")
	modelsRouter.Use(middleware.RouteTag("relay"))
	modelsRouter.Use(middleware.TokenAuth())
	{
		modelsRouter.GET("", func(c *gin.Context) {
			switch {
			case c.GetHeader("x-api-key") != "" && c.GetHeader("anthropic-version") != "":
				controller.ListModels(c, constant.ChannelTypeAnthropic)
			case c.GetHeader("x-goog-api-key") != "" || c.Query("key") != "": // 单独的适配
				controller.ListModels(c, constant.ChannelTypeGemini)
			default:
				controller.ListModels(c, constant.ChannelTypeOpenAI)
			}
		})

		modelsRouter.GET("/:model", func(c *gin.Context) {
			switch {
			case c.GetHeader("x-api-key") != "" && c.GetHeader("anthropic-version") != "":
				controller.RetrieveModel(c, constant.ChannelTypeAnthropic)
			default:
				controller.RetrieveModel(c, constant.ChannelTypeOpenAI)
			}
		})
	}

	geminiRouter := router.Group("/v1beta/models")
	geminiRouter.Use(middleware.RouteTag("relay"))
	geminiRouter.Use(middleware.TokenAuth())
	{
		geminiRouter.GET("", func(c *gin.Context) {
			controller.ListModels(c, constant.ChannelTypeGemini)
		})
	}

	geminiCompatibleRouter := router.Group("/v1beta/openai/models")
	geminiCompatibleRouter.Use(middleware.RouteTag("relay"))
	geminiCompatibleRouter.Use(middleware.TokenAuth())
	{
		geminiCompatibleRouter.GET("", func(c *gin.Context) {
			controller.ListModels(c, constant.ChannelTypeOpenAI)
		})
	}

	// Tokenize and CountClaudeTokens answer from the request alone: they
	// select no channel beyond the one Distribute names for the model, take
	// the request limit themselves and run no Hook. This group is registered
	// before the Gemini fallback of the Hook group, so gin gives a count only
	// this chain.
	countRouter := router.Group("/v1")
	countRouter.Use(middleware.RouteTag("relay"))
	countRouter.Use(middleware.SystemPerformanceCheck())
	countRouter.Use(middleware.TokenAuth())
	countRouter.Use(middleware.ModelRequestRateLimit())
	countRouter.Use(middleware.Distribute())
	{
		countRouter.POST("/tokenize", controller.Tokenize)
		countRouter.POST("/messages/count_tokens", controller.CountClaudeTokens)
	}

	relayV1Router := router.Group("/v1")
	relayV1Router.Use(middleware.RouteTag("relay"))
	relayV1Router.Use(middleware.SystemPerformanceCheck())
	// The legacy /v1/systemone alias answers the System One contract too, so its
	// errors are shaped before authentication can refuse the request. Every
	// other path on this group keeps the OpenAI family.
	relayV1Router.Use(middleware.SystemOneErrorShape())
	relayV1Router.Use(middleware.TokenAuth())
	{
		// Responses WebSocket route. Channel selection happens after the first
		// response.create event; each event runs the ordinary request limiter.
		relayV1Router.GET("/responses", controller.ResponsesWebSocket)
	}
	{
		// WebSocket 路由（统一到 Relay）
		wsRouter := relayV1Router.Group("")
		// The parent group no longer limits requests, and these two routes name
		// their work in the query rather than a model, so they take one limit here.
		wsRouter.Use(middleware.GatewayHook(), middleware.ModelRequestRateLimit())
		wsRouter.Use(middleware.Distribute())
		wsRouter.GET("/realtime", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIRealtime)
		})
		// A translation session carries audio in and transcripts out; the
		// relay upgrades it and relays it like a realtime session.
		wsRouter.GET("/realtime/translations", controller.RelayTranslations)
	}
	{
		//http router
		httpRouter := relayV1Router.Group("")
		// The System One checks act on the contract paths only and pass every
		// other request through; they run before channel selection because a
		// model the contract does not serve would otherwise be reported as a
		// capacity failure.
		httpRouter.Use(middleware.SystemOneBodyLimit())
		// The request Hook runs before the distributor, so a script may change
		// the model the request is routed with; the response Hook buffers the
		// answer of a non-streaming request. The System One guard and the request
		// limit follow the Hook, so both read the model the request finally uses.
		httpRouter.Use(middleware.GatewayHook())
		httpRouter.Use(middleware.SystemOneModelGuard())
		httpRouter.Use(middleware.ModelRequestRateLimit())
		httpRouter.Use(middleware.Distribute())

		// claude related routes
		httpRouter.POST("/messages", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatClaude)
		})

		// chat related routes
		httpRouter.POST("/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})
		httpRouter.POST("/chat/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})

		// response related routes
		httpRouter.POST("/responses/compact", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIResponsesCompaction)
		})
		// A stored response is read back and deleted on the channel that kept
		// it; the id names that channel (see service/upstreamobject).
		// The id parameter is spelled :response_id because the task plugin
		// store and the upstream proxy share this path, and gin allows one
		// name per path segment.
		httpRouter.GET("/responses/:response_id", controller.RetrieveResponsesObject)
		httpRouter.DELETE("/responses/:response_id", controller.ProxyResponsesObject)

		// alpha search related routes (Codex standalone web search)
		httpRouter.POST("/alpha/search", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAlphaSearch)
		})

		// TypeSafe decision model. The legacy alias answers the same contract as
		// /systemone/v1/systemone, error family included, so a client that moved
		// to the new prefix reads one shape on both.
		httpRouter.POST("/systemone", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatSystemOne)
		})

		// The three tool routes share authentication and the request limit. A
		// safeguard judgement selects its saved judge model inside the service,
		// so only search and fetch run the caller-model distributor.
		toolRouter := relayV1Router.Group("")
		toolRouter.Use(middleware.GatewayHook(), middleware.ModelRequestRateLimit())
		toolRouter.POST("/tools/safeguard", controller.HandleSafeguardClassifier)
		toolRouter.Use(middleware.Distribute())
		toolRouter.POST("/tools/search", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatDeepSeekTools)
		})
		toolRouter.POST("/tools/fetch", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatDeepSeekTools)
		})

		// image related routes. /images/generations and /images/edits are
		// host protocol endpoints (openai_image) registered by
		// SetTaskPluginProtocolRouter; unclaimed models fall back to Relay.
		httpRouter.POST("/edits", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		})

		// embedding related routes
		httpRouter.POST("/embeddings", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatEmbedding)
		})

		// audio related routes
		httpRouter.POST("/audio/transcriptions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})
		httpRouter.POST("/audio/translations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})
		httpRouter.POST("/audio/speech", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})

		// rerank related routes
		httpRouter.POST("/rerank", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatRerank)
		})

		// gemini relay routes
		httpRouter.POST("/engines/:model/embeddings", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatGemini)
		})
		httpRouter.POST("/models/*path", func(c *gin.Context) {
			if geminiCountTokensAnswered(c) {
				return
			}
			controller.Relay(c, types.RelayFormatGemini)
		})

		// other relay routes
		httpRouter.POST("/moderations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})

		// files and batches are forwarded to the channel that serves them; the
		// gateway stores neither the bytes nor the job (see
		// docs/endpoint-coverage.md).
		httpRouter.GET("/files", controller.ProxyFiles)
		httpRouter.POST("/files", controller.ProxyFiles)
		httpRouter.GET("/files/:id", controller.ProxyFiles)
		httpRouter.DELETE("/files/:id", controller.ProxyFiles)
		httpRouter.GET("/files/:id/content", controller.ProxyFiles)
		httpRouter.GET("/batches", controller.ProxyBatches)
		httpRouter.POST("/batches", controller.ProxyBatches)
		httpRouter.GET("/batches/:id", controller.ProxyBatches)
		httpRouter.POST("/batches/:id/cancel", controller.ProxyBatches)
		httpRouter.GET("/batches/:id/output", controller.ProxyBatches)
		// The Assistants API is retired; 410 tells an SDK to stop retrying.
		httpRouter.GET("/assistants", controller.ProxyAssistants)
		httpRouter.POST("/assistants", controller.ProxyAssistants)
		httpRouter.DELETE("/assistants", controller.ProxyAssistants)

		// not implemented
		httpRouter.POST("/images/variations", controller.RelayNotImplemented)
		httpRouter.POST("/fine-tunes", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes/:id", controller.RelayNotImplemented)
		httpRouter.POST("/fine-tunes/:id/cancel", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes/:id/events", controller.RelayNotImplemented)
		httpRouter.DELETE("/models/:model", controller.RelayNotImplemented)
	}

	relayMjRouter := router.Group("/mj")
	relayMjRouter.Use(middleware.RouteTag("relay"))
	relayMjRouter.Use(middleware.SystemPerformanceCheck())
	registerMjRouterGroup(relayMjRouter)

	relayMjModeRouter := router.Group("/:mode/mj")
	relayMjModeRouter.Use(middleware.RouteTag("relay"))
	relayMjModeRouter.Use(middleware.SystemPerformanceCheck())
	registerMjRouterGroup(relayMjModeRouter)
	//relayMjRouter.Use()

	relayGeminiRouter := router.Group("/v1beta")
	relayGeminiRouter.Use(middleware.RouteTag("relay"))
	relayGeminiRouter.Use(middleware.SystemPerformanceCheck())
	relayGeminiRouter.Use(middleware.TokenAuth())
	// countTokens answers from the request alone: it counts locally and never
	// reaches a channel, so it is answered before Distribute would select one
	// for a model it does not need. Distribute's channel-independent checks —
	// the token's model grants and whether any group serves the model — are
	// therefore repeated inside the controller. It cannot be a route beside
	// /models/*path, because that handler relays every path it matches to
	// generateContent (#7283).
	relayGeminiRouter.Use(func(c *gin.Context) {
		if strings.HasSuffix(c.Request.URL.Path, ":countTokens") {
			// The count takes the request limit itself, because the group's
			// limit runs after this branch; a refused count never reads the
			// body. It measures the chain this branch answers for only: a
			// generation handler of the shared path measures its own.
			c.Set("gemini_count_tokens_answered", true)
			admits, settle := middleware.ModelRequestLimitAdmits(c, middleware.ModelRequestSucceeded)
			if !admits {
				c.Abort()
				return
			}
			controller.CountGeminiTokens(c)
			settle()
			c.Abort()
			return
		}
		c.Next()
	})
	// The request Hook rewrites the model the path names as well, so the
	// distributor and the request limit that follows it read the final model.
	relayGeminiRouter.Use(middleware.GatewayHook(), modelpath.RewriteGeminiPath)
	relayGeminiRouter.Use(middleware.ModelRequestRateLimit())
	relayGeminiRouter.Use(middleware.Distribute())
	{
		// Gemini API 路径格式: /v1beta/models/{model_name}:{action}
		relayGeminiRouter.POST("/models/*path", func(c *gin.Context) {
			if geminiCountTokensAnswered(c) {
				return
			}
			controller.Relay(c, types.RelayFormatGemini)
		})
	}
}

// geminiCountTokensAnswered reports whether the countTokens branch answered
// the path the running generation handler was registered for.
func geminiCountTokensAnswered(c *gin.Context) bool {
	answered, found := c.Get("gemini_count_tokens_answered")
	return found && answered == true
}

func registerMjRouterGroup(relayMjRouter *gin.RouterGroup) {
	relayMjRouter.GET("/image/:id", relay.RelayMidjourneyImage)
	relayMjRouter.Use(middleware.TokenAuth(), middleware.GatewayHook(), middleware.Distribute())
	{
		relayMjRouter.POST("/submit/action", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/shorten", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/modal", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/imagine", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/change", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/simple-change", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/describe", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/blend", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/edits", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/video", controller.RelayMidjourney)
		//relayMjRouter.POST("/notify", controller.RelayMidjourney)
		relayMjRouter.GET("/task/:id/fetch", controller.RelayMidjourney)
		relayMjRouter.GET("/task/:id/image-seed", controller.RelayMidjourney)
		relayMjRouter.POST("/task/list-by-condition", controller.RelayMidjourney)
		relayMjRouter.POST("/insight-face/swap", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/upload-discord-images", controller.RelayMidjourney)
	}
}

// SetPlaygroundRouter serves the console playground. It authenticates with the
// dashboard session rather than an API token on relay instances.
// The group the request relays under is
// resolved here, once, for every path; the System One sub-group answers in its
// own document family, so its errors are shaped before authentication can refuse
// the request.
func SetPlaygroundRouter(router *gin.Engine) {
	playgroundRouter := router.Group("/pg")
	playgroundRouter.Use(middleware.RouteTag("relay"))
	playgroundRouter.Use(middleware.SystemPerformanceCheck())
	playgroundRouter.Use(middleware.SystemOneErrorShape())
	playgroundRouter.Use(middleware.UserAuth())
	playgroundRouter.POST("/hookjs/test", controller.TestUserHookJs)
	fingerprints := playgroundRouter.Group("/dubias", middleware.PlaygroundGroupMiddleware())
	fingerprints.POST("/challenges", middleware.UserCriticalRateLimit("dubias-challenges"), controller.PlaygroundDubiasChallenges)
	fingerprints.POST("/analyze", middleware.UserCriticalRateLimit("dubias-analyze"), controller.PlaygroundDubiasAnalyze)
	{
		relay := playgroundRouter.Group("")
		relay.Use(middleware.PlaygroundGroupMiddleware(), middleware.GatewayHook(), middleware.Distribute())
		relay.POST("/chat/completions", controller.Playground)
		relay.POST("/responses", func(c *gin.Context) { controller.PlaygroundRelay(c, types.RelayFormatOpenAIResponses) })
		relay.POST("/messages", func(c *gin.Context) { controller.PlaygroundRelay(c, types.RelayFormatClaude) })
		relay.POST("/v1beta/models/*path", func(c *gin.Context) {
			path := c.Request.URL.Path
			if !strings.HasSuffix(path, ":generateContent") && !strings.HasSuffix(path, ":streamGenerateContent") {
				c.AbortWithStatus(404)
				return
			}
			controller.PlaygroundRelay(c, types.RelayFormatGemini)
		})
		relay.POST("/tools/search", func(c *gin.Context) {
			controller.PlaygroundRelay(c, types.RelayFormatDeepSeekTools)
		})
		relay.POST("/tools/fetch", func(c *gin.Context) {
			controller.PlaygroundRelay(c, types.RelayFormatDeepSeekTools)
		})
		relay.POST("/alpha/search", func(c *gin.Context) {
			controller.PlaygroundRelay(c, types.RelayFormatOpenAIAlphaSearch)
		})
		relay.POST("/moonshot.service/v1/search", func(c *gin.Context) {
			controller.PlaygroundRelay(c, types.RelayFormatMoonshotService)
		})
		relay.POST("/moonshot.service/v1/fetch", func(c *gin.Context) {
			controller.PlaygroundRelay(c, types.RelayFormatMoonshotService)
		})
	}

	// The System One model list carries no body and selects no channel, so it
	// answers without the distributor; the guard and the body limit act on the
	// decision request only. It still names the group it lists, which the same
	// resolver writes to the context.
	systemOne := playgroundRouter.Group("/systemone/v1")
	systemOne.GET("/models", middleware.PlaygroundGroupMiddleware(), controller.PlaygroundSystemOneModels)
	decision := systemOne.Group("")
	decision.Use(middleware.SystemOneBodyLimit())
	decision.Use(middleware.PlaygroundGroupMiddleware(), middleware.GatewayHook(), middleware.SystemOneModelGuard())
	decision.Use(middleware.Distribute())
	{
		decision.POST("/systemone", func(c *gin.Context) {
			controller.PlaygroundRelay(c, types.RelayFormatSystemOne)
		})
	}
}
