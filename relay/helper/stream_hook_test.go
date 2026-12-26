package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestObserveStreamTerminalSkipsUnselectedHooks(t *testing.T) {
	c, _, info := setupStreamTest(t, strings.NewReader(""))
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"hello"}`))
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	info.StreamStatus = relaycommon.NewStreamStatus()
	observeStreamTerminal(c, info)
	_, stored := c.Get(common.KeyBodyStorage)
	require.False(t, stored)
}

type observedDiskBody struct {
	common.BodyStorage
	reads int
}

func (body *observedDiskBody) IsDisk() bool { return true }

func (body *observedDiskBody) Bytes() ([]byte, error) {
	body.reads++
	return body.BodyStorage.Bytes()
}

func TestObserveStreamTerminalSkipsDiskBody(t *testing.T) {
	c, _, info := setupStreamTest(t, strings.NewReader(""))
	storage, err := common.CreateBodyStorage([]byte(`{"input":"hello"}`))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, storage.Close()) })
	body := &observedDiskBody{BodyStorage: storage}
	c.Set(common.KeyBodyStorage, body)
	c.Set(hookjs.ContextKeyHookChain, []hookjs.Scope{{Level: hookjs.ScopeGlobal, Key: "chat"}})
	info.StreamStatus = relaycommon.NewStreamStatus()
	observeStreamTerminal(c, info)
	require.Zero(t, body.reads)
}
