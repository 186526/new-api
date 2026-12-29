package controller

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/pkg/dubias"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

var dubiasEngine = sync.OnceValue(func() *gin.Engine {
	engine := gin.New()
	engine.ForwardedByClientIP = false
	_ = engine.SetTrustedProxies(nil)
	group := engine.Group("/pg", middleware.PanicRecover(), middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup(),
		middleware.RouteTag("relay"), middleware.SystemPerformanceCheck(), middleware.SystemOneErrorShape(), middleware.DubiasSession,
		middleware.PlaygroundGroupMiddleware(), middleware.GatewayHook(), middleware.Distribute())
	RegisterPlaygroundText(group)
	return engine
})

type dubiasBuffer struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	overflow bool
}

func (buf *dubiasBuffer) Header() http.Header  { return buf.header }
func (buf *dubiasBuffer) WriteHeader(code int) { buf.status = code }
func (buf *dubiasBuffer) Write(data []byte) (int, error) {
	if buf.body.Len()+len(data) > 2<<20 {
		buf.overflow = true
		return 0, errors.New("fingerprint response too large")
	}
	return buf.body.Write(data)
}
func (buf *dubiasBuffer) Flush() {}

type dubiasReply struct {
	observation *service.DubiasObservation
	text        string
	usage       dubias.ProbeUsage
	status      string
}

func (run *dubiasRun) permit(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-run.drain:
		return errors.New("draining")
	default:
	}
	_, user, err := service.ValidateLoginSession(run.owner)
	if err != nil || !service.GroupInUserUsableGroups(user.Group, run.plan.Group) {
		run.stop(errDubiasAuth)
		return errDubiasAuth
	}
	checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	groups, err := run.plan.groups(checkCtx, user.Group)
	if err != nil {
		run.stop(errDubiasLease)
		return errDubiasLease
	}
	if !slices.Equal(groups, run.plan.Candidates) || run.plan.pricing(user.Group) != run.plan.Pricing {
		run.stop(errDubiasPrice)
		return errDubiasPrice
	}
	if err := run.lease.Check(checkCtx); err != nil {
		run.stop(errDubiasLease)
		return errDubiasLease
	}
	select {
	case <-run.drain:
		return errDubiasDrain
	default:
		return ctx.Err()
	}
}

func (run *dubiasRun) dispatch(parent context.Context, request dubias.Request) dubiasReply {
	ctx, cancel := context.WithTimeout(parent, 120*time.Second)
	defer cancel()
	ctx, collector := service.WithDubiasObservation(ctx, run.permit)
	reply := dubiasReply{observation: collector, status: "unsent"}
	if run.permit(ctx) != nil {
		return reply
	}
	ctx = middleware.WithDubiasSession(ctx, run.owner)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, request.Path, bytes.NewReader(request.Body))
	if err != nil {
		return reply
	}
	req.RemoteAddr = net.JoinHostPort(run.ip, "0")
	req.Header.Set("X-Playground-Group", run.plan.Group)
	for key, value := range run.plan.headers() {
		req.Header.Set(key, value)
	}
	buffer := &dubiasBuffer{status: 200, header: make(http.Header)}
	dubiasEngine().ServeHTTP(buffer, req)
	raw := buffer.body.Bytes()
	collector.ConfirmTier(raw)
	receipt, input := collector.Snapshot()
	if len(receipt.Attempts) > 0 {
		reply.status = "failed"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reply.status = "timeout"
		return reply
	}
	if buffer.status == 401 || buffer.status == 403 || buffer.status == 402 {
		run.stop(errDubiasAuth)
	}
	if buffer.status != http.StatusOK || buffer.overflow {
		return reply
	}
	reply.text = dubias.Answer(run.plan.Options.Protocol, raw)
	if reply.text != "" {
		reply.status = "success"
	}
	if len(receipt.Attempts) > 0 && gjson.ValidBytes(raw) {
		reply.usage = dubias.ProbeUsage{Input: input, Protocol: receipt.Attempts[len(receipt.Attempts)-1].Protocol, Model: gjson.GetBytes(raw, "model").Str}
		if reply.usage.Model == "" {
			reply.usage.Model = gjson.GetBytes(raw, "modelVersion").Str
		}
	}
	return reply
}
