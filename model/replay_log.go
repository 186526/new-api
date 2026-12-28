package model

import (
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

type ReplayLog struct {
	log      *Log
	metadata *LogOther
}

func (other *LogOther) AwaitReplay() *ReplayLog {
	pending := &ReplayLog{metadata: other}
	other.replay = pending
	return pending
}

func persistObservedLog(ctx *gin.Context, entry *Log, other *LogOther) {
	if other != nil && other.replay != nil && other.replay.log == nil {
		other.replay.log = entry
		return
	}
	if err := createLog(entry); err != nil {
		logger.LogError(ctx, common.LogText("failed to record log: %s", err.Error()))
	}
}

func (pending *ReplayLog) Flush(ctx *gin.Context, id string) {
	pending.metadata.replay = nil
	if id != "" {
		pending.metadata.SetAdmin("replay_id", id)
	}
	entry := pending.log
	pending.log = nil
	if entry == nil {
		return
	}
	if id != "" {
		if linked, err := sjson.Set(entry.Other, "admin_info.replay_id", id); err == nil {
			entry.Other = linked
		}
	}
	persistObservedLog(ctx, entry, nil)
}
