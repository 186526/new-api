package middleware

import (
	"context"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

type dubiasIdentityKey struct{}

func WithDubiasSession(ctx context.Context, identity service.AuthIdentity) context.Context {
	return context.WithValue(ctx, dubiasIdentityKey{}, identity)
}

func DubiasSession(c *gin.Context) {
	identity, ok := c.Request.Context().Value(dubiasIdentityKey{}).(service.AuthIdentity)
	if !ok {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	_, user, err := service.ValidateLoginSession(identity)
	if err != nil || user.Role < common.RoleCommonUser || !validUserInfo(user.Username, user.Role) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	setDashboardAuthContext(c, user, identity, false)
	c.Next()
}
