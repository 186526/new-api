package model

import "github.com/shopspring/decimal"

// SessionUsageSummary holds per-caller totals, independent of the log database.
type SessionUsageSummary struct {
	SessionKey      string `gorm:"type:varchar(128);primaryKey"`
	SessionCounters `gorm:"embedded"`
}

type SessionCounters struct {
	Requests         int64
	Quota            int64
	CostUSD          decimal.Decimal `gorm:"type:decimal(38,12);not null"`
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
}

type SessionUsageEvent struct {
	OperationID     string `gorm:"type:varchar(191);primaryKey"`
	SessionKey      string `gorm:"type:varchar(128);index:idx_session_usage_pending,priority:1;not null"`
	SessionCounters `gorm:"embedded"`
	Applied         bool `gorm:"index:idx_session_usage_pending,priority:2;not null;default:false"`
	CreatedAt       int64
}

// SessionUsageBatch tracks usage only when the operator has disabled batch
// billing or Redis is absent. Never store credentials or request bodies here.
type SessionUsageBatch struct {
	OperationID  string `gorm:"type:varchar(128);primaryKey"`
	SessionKey   string `gorm:"type:varchar(128);not null"`
	RootID       string `gorm:"type:varchar(128);not null"`
	QuotaPerUnit float64
	BatchID      string `gorm:"type:text;not null"`
	ChannelID    int
	NextPoll     int64 `gorm:"index"`
	CreatedAt    int64
}
