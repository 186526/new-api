package router

import (
	"github.com/186526/new-api/controller"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerBatchReconciliation(apiRouter *gin.RouterGroup) {
	review := apiRouter.Group("/audit/batch-reconciliation", middleware.DisableCache())
	review.GET("", middleware.AdminAuth(), middleware.RequirePermission(authz.AuditRead), controller.ListBatchReviews)
	review.POST("", middleware.RootAuth(), requireQuotaReconciliationSession, middleware.RequirePermission(authz.AuditRead), controller.ReconcileBatch)
}
