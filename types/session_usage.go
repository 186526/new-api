package types

// SessionUsage is the committed snapshot exposed to one request. Cache
// counters describe subsets of InputTokens and are never added to it again.
type SessionUsage struct {
	Requests         int64   `json:"requests"`
	CostUSD          float64 `json:"costUsd"`
	Quota            int64   `json:"quota"`
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	TotalTokens      int64   `json:"totalTokens"`
	CacheReadTokens  int64   `json:"cacheReadTokens"`
	CacheWriteTokens int64   `json:"cacheWriteTokens"`
}
