package user_hook

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDefaults(t *testing.T) {
	got := Get()
	assert.False(t, got.Enabled)
	assert.Equal(t, 10, got.MaxScriptsPerUser)
	assert.Equal(t, 32768, got.MaxScriptBytes)
	assert.Equal(t, 100, got.TimeoutMs)
	assert.False(t, got.AllowModelRewrite)
	assert.True(t, got.AllowRespond)
	assert.False(t, got.AllowRoutingHints)
	assert.Empty(t, got.AllowedGroups)
	assert.Equal(t, 32768, MaxScriptBytes())
	assert.Equal(t, 100*time.Millisecond, Timeout())
}

func TestNormalizeClampsLimits(t *testing.T) {
	tests := []struct {
		name        string
		input       Setting
		wantScripts int
		wantBytes   int
		wantTimeout int
	}{
		{"zero falls back", Setting{}, 10, 32768, 100},
		{"bytes below floor", Setting{MaxScriptBytes: 10}, 10, MinScriptBytes, 100},
		{"bytes above ceiling", Setting{MaxScriptBytes: 1 << 20}, 10, DefaultMaxScriptBytes, 100},
		{"timeout below floor", Setting{TimeoutMs: 1}, 10, 32768, MinTimeoutMs},
		{"timeout above ceiling", Setting{TimeoutMs: 5000}, 10, 32768, MaxTimeoutMs},
		{"explicit count kept", Setting{MaxScriptsPerUser: 3}, 3, 32768, 100},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := normalize(tc.input)
			assert.Equal(t, tc.wantScripts, got.MaxScriptsPerUser)
			assert.Equal(t, tc.wantBytes, got.MaxScriptBytes)
			assert.Equal(t, tc.wantTimeout, got.TimeoutMs)
		})
	}
}

func TestAvailableFor(t *testing.T) {
	tests := []struct {
		name  string
		set   Setting
		group string
		want  bool
	}{
		{"disabled", Setting{Enabled: false}, "default", false},
		{"disabled with allowlist", Setting{Enabled: false, AllowedGroups: []string{"default"}}, "default", false},
		{"empty list admits all", Setting{Enabled: true}, "default", true},
		{"exact match", Setting{Enabled: true, AllowedGroups: []string{"pro", "vip"}}, "pro", true},
		{"no match", Setting{Enabled: true, AllowedGroups: []string{"pro"}}, "default", false},
		{"prefix is not a match", Setting{Enabled: true, AllowedGroups: []string{"pro"}}, "promo", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, available(tc.set, tc.group))
			assert.Equal(t, tc.want, tc.set.AvailableFor(tc.group))
		})
	}
}
