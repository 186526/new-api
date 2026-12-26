package service

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service/cachebreakdiff"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	sessionPrincipalKey = "gateway_session_principal"
	sessionUsageKey     = "gateway_session_usage"
	sessionSnapshotKey  = "gateway_session_snapshot"
	sessionStoreTimeout = time.Second
)

type sessionPrincipal struct {
	user, token int
	group       string
}

// CaptureSessionPrincipal runs before routing can change the effective group.
// It does not touch the request body or allocate an accounting record.
func CaptureSessionPrincipal(c *gin.Context) {
	if _, exists := c.Get(sessionPrincipalKey); exists {
		return
	}
	c.Set(sessionPrincipalKey, originalSessionPrincipal(c))
}

func originalSessionPrincipal(c *gin.Context) sessionPrincipal {
	if value, exists := c.Get(sessionPrincipalKey); exists {
		return value.(sessionPrincipal)
	}
	group := cmp.Or(c.GetString(string(constant.ContextKeyTokenGroup)),
		c.GetString(string(constant.ContextKeyUsingGroup)), c.GetString(string(constant.ContextKeyUserGroup)))
	return sessionPrincipal{user: c.GetInt("id"), token: c.GetInt("token_id"), group: group}
}

func (principal sessionPrincipal) scope(id string) string {
	if id == "" {
		return ""
	}
	return common.GenerateHMAC(fmt.Sprintf("gateway:%d:%d:%s:%s", principal.user, principal.token, principal.group, id))
}

func sessionIdentifier(c *gin.Context) string {
	headers := c.Request.Header
	if media := c.ContentType(); media != "" && !strings.Contains(media, "json") {
		return cachebreakdiff.Identity(headers, nil)
	}
	for _, key := range []string{common.KeyRawBodyStorage, common.KeyBodyStorage} {
		value, ok := c.Get(key)
		if !ok {
			continue
		}
		if body, ok := value.(common.BodyStorage); ok {
			return storedSessionIdentifier(c, body)
		}
		return cachebreakdiff.Identity(headers, nil)
	}
	if c.Request.Body == nil || c.Request.ContentLength == 0 {
		return cachebreakdiff.Identity(headers, nil)
	}
	if c.Request.GetBody != nil {
		return readSessionIdentifier(c, c.Request.GetBody)
	}
	// Use the same bounded storage that the distributor and relay consume.
	// Never inspect a multipart upload or materialize a spilled body.
	body, err := common.GetBodyStorage(c)
	if err != nil {
		return cachebreakdiff.Identity(headers, nil)
	}
	c.Request.Body = io.NopCloser(body)
	return storedSessionIdentifier(c, body)
}

func storedSessionIdentifier(c *gin.Context, body common.BodyStorage) string {
	if body.IsDisk() {
		return readSessionIdentifier(c, body.NewReader)
	}
	raw, err := body.Bytes()
	if err != nil {
		return cachebreakdiff.Identity(c.Request.Header, nil)
	}
	return cachebreakdiff.Identity(c.Request.Header, raw)
}

func readSessionIdentifier(c *gin.Context, open func() (io.ReadCloser, error)) string {
	reader, err := open()
	if err != nil {
		return cachebreakdiff.Identity(c.Request.Header, nil)
	}
	defer reader.Close()
	return cachebreakdiff.ReaderIdentity(c.Request.Header, reader)
}

// CaptureSessionUsage freezes both positive and negative identity decisions:
// neither a later script nor a copied child request can redirect accounting.
func CaptureSessionUsage(c *gin.Context) {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return
	}
	if _, exists := c.Get(sessionUsageKey); exists {
		return
	}
	value, cached := c.Get("gateway_scoped_session")
	key, _ := value.(string)
	if cached && key == "" {
		c.Set(sessionUsageKey, nil)
		return
	}
	principal := originalSessionPrincipal(c)
	if principal.user <= 0 || (principal.token <= 0 && !relayconstant.IsPlaygroundPath(c.Request.URL.Path)) {
		return
	}
	if !cached {
		key = principal.scope(sessionIdentifier(c))
		c.Set("gateway_scoped_session", key)
		if key == "" {
			c.Set(sessionUsageKey, nil)
			return
		}
	}
	request := c.GetString(common.RequestIdKey)
	if request == "" {
		request = common.NewRequestId()
		c.Set(common.RequestIdKey, request)
	}
	c.Set(sessionUsageKey, relaycommon.SessionAttribution{
		Key: key, RootID: common.GenerateHMAC(key + ":" + request), QuotaPerUnit: common.QuotaPerUnit,
	})
}

func sessionIdentity(c *gin.Context) relaycommon.SessionAttribution {
	if c == nil {
		return relaycommon.SessionAttribution{}
	}
	CaptureSessionUsage(c)
	value, _ := c.Get(sessionUsageKey)
	identity, _ := value.(relaycommon.SessionAttribution)
	return identity
}

// BindSessionUsage joins an independently settled charge to its root request.
func BindSessionUsage(c *gin.Context, info *relaycommon.RelayInfo) {
	if info == nil || info.IsChannelTest || info.SessionAttribution != nil {
		return
	}
	identity := sessionIdentity(c)
	if identity.Key == "" {
		return
	}
	identity.OperationID = common.GenerateHMAC(identity.Key + ":" + cmp.Or(info.RequestId, c.GetString(common.RequestIdKey)))
	info.SessionAttribution = &identity
}

// ReadSessionUsage returns a copy of the first committed snapshot seen by
// this request. No identity or unavailable storage is distinct from zero.
func ReadSessionUsage(c *gin.Context) *types.SessionUsage {
	identity := sessionIdentity(c)
	if identity.Key == "" {
		return nil
	}
	if cached, ok := c.Get(sessionSnapshotKey); ok {
		if snapshot, ok := cached.(types.SessionUsage); ok {
			return &snapshot
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), sessionStoreTimeout)
	defer cancel()
	store := model.NewSessionUsageStore()
	if err := delayedUsage.flush(ctx, store, identity.Key); err != nil {
		c.Set(sessionSnapshotKey, nil)
		return nil
	}
	totals, err := store.Read(ctx, identity.Key)
	if err != nil {
		c.Set(sessionSnapshotKey, nil)
		return nil
	}
	snapshot := types.SessionUsage{
		Requests: totals.Requests, Quota: totals.Quota, CostUSD: totals.CostUSD.Round(12).InexactFloat64(),
		InputTokens: totals.InputTokens, OutputTokens: totals.OutputTokens, TotalTokens: totals.InputTokens + totals.OutputTokens,
		CacheReadTokens: totals.CacheReadTokens, CacheWriteTokens: totals.CacheWriteTokens,
	}
	c.Set(sessionSnapshotKey, snapshot)
	return &snapshot
}
