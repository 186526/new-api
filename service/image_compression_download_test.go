package service

import (
	"net/http"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestDecisionImageRedirectPolicy(t *testing.T) {
	protection, err := common.NewSSRFProtectionFromFetchSetting(false, true, false, []string{"images.example.org"}, nil, []string{"443"}, true)
	require.NoError(t, err)
	check := imageRedirectPolicy(protection)
	allowed, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://images.example.org/photo.png", nil)
	require.NoError(t, err)
	allowed.Header.Set("Referer", "https://images.example.org/source")
	require.NoError(t, check(allowed, []*http.Request{allowed}))
	require.Empty(t, allowed.Header.Get("Referer"))
	require.Error(t, check(allowed, make([]*http.Request, 5)))
	for _, destination := range []string{
		"http://images.example.org/photo.png",
		"https://images.example.org:8443/photo.png",
		"https://other.example.org/photo.png",
		"https://127.0.0.1/photo.png",
		"https://user@images.example.org/photo.png",
	} {
		next, err := http.NewRequestWithContext(t.Context(), http.MethodGet, destination, nil)
		require.NoError(t, err)
		require.Error(t, check(next, []*http.Request{allowed}), destination)
	}
}
