package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The tool endpoint filter reads the observation a tool route writes and the
// per-call list a relay loop writes, so a request that searched inside its own
// loop is found beside one that called the tool endpoint directly.
func TestToolContractFilterReadsTheLoopsToolCalls(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	previous := LOG_DB
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = previous })
	require.NoError(t, db.AutoMigrate(&Log{}, &QuotaRefundReceipt{}))

	logs := []Log{
		{RequestId: "loop-search", Other: `{"server_tool_calls":[{"tool":"web_search","contract":"tools/search","outcome":"success"}]}`},
		{RequestId: "loop-fetch", Other: `{"server_tool_calls":[{"tool":"web_search","contract":"tools/search"},{"tool":"web_fetch","contract":"tools/fetch","outcome":"empty"}]}`},
		{RequestId: "route-fetch", Other: `{"tool_execution":{"contract":"tools/fetch","outcome":"success"}}`},
		{RequestId: "model-only", Other: `{"model_ratio":1}`},
		{RequestId: "malformed", Other: `not json`},
	}
	for index := range logs {
		logs[index].Type = LogTypeConsume
		logs[index].CreatedAt = int64(1000 + index)
		logs[index].UserId = 1
		require.NoError(t, db.Create(&logs[index]).Error)
	}

	for _, test := range []struct {
		contract string
		want     []string
	}{
		{"tools/search", []string{"loop-search", "loop-fetch"}},
		{"tools/fetch", []string{"loop-fetch", "route-fetch"}},
		{"alpha/search", nil},
	} {
		found, _, err := GetAllLogs(LogFilter{Type: LogTypeConsume, ToolContract: test.contract}, 0, 50)
		require.NoError(t, err)
		ids := make([]string, 0, len(found))
		for _, entry := range found {
			ids = append(ids, entry.RequestId)
		}
		require.ElementsMatch(t, test.want, ids, "contract %s", test.contract)
	}
}
