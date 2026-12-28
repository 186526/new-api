package requestplugin

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pluginkit"
	"github.com/gin-gonic/gin"
)

type reportCall struct {
	plugin *pluginkit.LoadedPlugin
	call   pluginkit.TransformContext
}
type report struct {
	calls  []reportCall
	record json.RawMessage
}

var reportQueue = make(chan report, 256)
var startWorkers sync.Once
var droppedReports atomic.Uint64
var failedReports atomic.Uint64

// Report only queues bounded metadata. No Gin context, credentials, request
// body, upstream error text or response content survives the handler.
func Report(ctx *gin.Context) {
	current := of(ctx)
	if current == nil || len(current.reports) == 0 {
		return
	}
	record := gin.H{
		"requestId":  ctx.GetString(common.RequestIdKey),
		"startedAt":  current.started.UnixMilli(),
		"durationMs": time.Since(current.started).Milliseconds(),
		"request":    gin.H{"body": nil},
		"response": gin.H{"status": ctx.Writer.Status(), "bytes": max(ctx.Writer.Size(), 0), "contentType": ctx.Writer.Header().Get("Content-Type"),
			"stream": current.root != nil && current.root.IsStream, "truncated": ctx.Writer.Size() > 0},
	}
	if info := current.root; info != nil {
		tokens := info.SessionTokens
		record["usage"] = gin.H{"promptTokens": tokens.InputTokens, "completionTokens": tokens.OutputTokens, "cacheTokens": tokens.CacheReadTokens, "cacheWriteTokens": tokens.CacheWriteTokens}
	}
	raw, err := json.Marshal(record)
	if err != nil || len(raw) > 1<<16 {
		droppedReports.Add(1)
		return
	}
	job := report{record: raw}
	for _, instance := range current.reports {
		job.calls = append(job.calls, reportCall{instance.Plugin, current.contextFor(instance, pluginkit.ReportHook)})
	}
	startWorkers.Do(func() {
		for range 8 {
			go reportWorker()
		}
	})
	select {
	case reportQueue <- job:
	default:
		droppedReports.Add(1)
	}
}

func reportWorker() {
	for job := range reportQueue {
		for _, target := range job.calls {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := target.plugin.CallReport(ctx, target.call, job.record)
			cancel()
			if err != nil {
				failedReports.Add(1)
			}
		}
	}
}
