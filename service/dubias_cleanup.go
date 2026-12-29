package service

import (
	"context"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
)

func StartDubiasCleanup() {
	if !common.RunsAdmin() {
		return
	}
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if err := cleanupDubiasRounds(); err != nil {
				common.SysError(common.LogText("failed to delete expired Dubias rounds: %s", err.Error()))
			}
		}
	}()
}

func cleanupDubiasRounds() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return model.CleanupDubiasRounds(ctx)
}
