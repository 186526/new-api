package service

import (
	"context"
	"sync"

	"github.com/QuantumNous/new-api/model"
)

type pendingReceipt struct {
	event  model.SessionUsageEvent
	rootID string
}

type pendingUsage struct {
	mu       sync.Mutex
	count    int
	sessions map[string]map[string]pendingReceipt
}

var delayedUsage = pendingUsage{sessions: make(map[string]map[string]pendingReceipt)}

// This only retains accounting receipts across transient database errors.
// The operation is already funded and must never be run again.
func (pending *pendingUsage) keep(receipt pendingReceipt) bool {
	pending.mu.Lock()
	defer pending.mu.Unlock()
	key, operation := receipt.event.SessionKey, receipt.event.OperationID
	if _, exists := pending.sessions[key][operation]; exists {
		return true
	}
	if pending.count >= 4096 {
		return false
	}
	if pending.sessions[key] == nil {
		pending.sessions[key] = make(map[string]pendingReceipt)
	}
	pending.sessions[key][operation] = receipt
	pending.count++
	return true
}

func (pending *pendingUsage) forget(receipt pendingReceipt) {
	pending.mu.Lock()
	defer pending.mu.Unlock()
	key, operation := receipt.event.SessionKey, receipt.event.OperationID
	if _, ok := pending.sessions[key][operation]; !ok {
		return
	}
	delete(pending.sessions[key], operation)
	pending.count--
	if len(pending.sessions[key]) == 0 {
		delete(pending.sessions, key)
	}
}

// Never serve a partial snapshot while this process still holds unsaved
// receipts. Concurrent writers use the same database uniqueness constraint.
func (pending *pendingUsage) flush(ctx context.Context, store model.SessionUsageStore, key string) error {
	pending.mu.Lock()
	receipts := make([]pendingReceipt, 0, len(pending.sessions[key]))
	for _, receipt := range pending.sessions[key] {
		receipts = append(receipts, receipt)
	}
	pending.mu.Unlock()
	for _, receipt := range receipts {
		if err := store.Record(ctx, receipt.event, receipt.rootID); err != nil {
			return err
		}
		pending.forget(receipt)
	}
	return nil
}
