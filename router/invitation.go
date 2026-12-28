package router

import (
	"github.com/186526/new-api/controller"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerInvitations(api *gin.RouterGroup) {
	public := api.Group("/invite", middleware.DisableCache(), middleware.AnonymousRequestBodyLimit(), middleware.CriticalRateLimit(), controller.RequireInvitation)
	public.POST("/resolve", controller.ResolveInvitation)
	public.POST("/send-code", middleware.EmailVerificationRateLimit(), controller.SendInvitationCode)
	public.POST("/verify", controller.VerifyInvitation)
	public.POST("/claim", middleware.TurnstileCheck(), controller.ClaimInvitation)
	public.POST("/status", controller.InvitationStatus)
	admin := api.Group("", middleware.AdminAuth(), middleware.DisableCache(), middleware.RequirePermission(authz.InvitationManage))
	admin.GET("/account-templates", controller.ListAccountTemplates)
	admin.POST("/account-templates", controller.SaveAccountTemplate)
	admin.GET("/pre-registrations", controller.ListRegistrations)
	admin.POST("/pre-registrations", controller.ImportRegistrations)
	admin.GET("/invitations", controller.ListInvitations)
	admin.POST("/invitations", controller.IssueInvitation)
	admin.PUT("/invitations", controller.UpdateInvitation)
	admin.GET("/invitation-applications", controller.ListInvitationApplications)
	admin.POST("/invitation-applications", controller.ReviewInvitations)
}
