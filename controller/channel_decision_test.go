package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDecisionChannelDiscovery(t *testing.T) {
	for _, kind := range []int{constant.ChannelTypeTypeSafe, constant.ChannelTypeSystemOneCompatible} {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			assert.Equal(t, http.MethodGet, request.Method)
			assert.Equal(t, "/v1/models", request.URL.Path)
			if kind == constant.ChannelTypeTypeSafe {
				assert.Equal(t, "Bearer test", request.Header.Get("Authorization"))
				_, _ = io.WriteString(writer, `{"models":[{"name":"jev-latest"},{"name":"jev-latest"}]}`)
				return
			}
			assert.Empty(t, request.Header.Get("Authorization"))
			assert.Equal(t, "test", request.Header.Get("api-key"))
			_, _ = io.WriteString(writer, `{"data":[{"id":"jev-latest"}]}`)
		}))
		t.Cleanup(server.Close)
		channel := &model.Channel{Type: kind, Key: "test", BaseURL: common.GetPointer(server.URL + "/")}
		if kind == constant.ChannelTypeSystemOneCompatible {
			channel.SetSetting(dto.ChannelSettings{Decision: &dto.DecisionSettings{Auth: "api-key"}})
		}
		models, err := fetchChannelUpstreamModelIDs(channel)
		require.NoError(t, err)
		require.Equal(t, []string{"jev-latest"}, models)
		for _, raw := range []string{`{}`, `{"models":[]}`, `{"models":[{"name":" "}]}`, `{"models":[{"name":"a,b"}]}`} {
			_, err := parseDecisionModelIDs(kind, []byte(raw))
			require.Error(t, err)
		}
	}
}

func TestDecisionChannelValidation(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeSystemOneCompatible, Key: "test"}
	require.Error(t, validateChannel(channel, true))
	channel.SetSetting(dto.ChannelSettings{Decision: &dto.DecisionSettings{Provider: "liquid"}})
	require.NoError(t, validateChannel(channel, true))
	channel.BaseURL = common.GetPointer("https://example.invalid")
	for _, config := range []string{
		`{"path":"//redirect"}`, `{"path":"/%2E%2E/x"}`, `{"protocol":"unknown"}`, `{"provider":"missing"}`, `{"loss":["drop_inputs"]}`, `{"auth":"unknown"}`, `{"media":["foo"]}`, `{"models":{"a":{"max_images":-1}}}`, `{"allow_web":true}`,
	} {
		channel.Setting = common.GetPointer(`{"decision":` + config + `}`)
		require.Error(t, validateChannel(channel, true), config)
	}
}

func TestDecisionChannelEditRequiresConversion(t *testing.T) {
	old := &model.Channel{Type: constant.ChannelTypeOpenAI}
	dedicated := &model.Channel{Type: constant.ChannelTypeTypeSafe}
	require.Error(t, validateChannelEdit(old, dedicated))
	require.Error(t, validateChannelEdit(dedicated, old))
	compatible := &model.Channel{Type: constant.ChannelTypeSystemOneCompatible, BaseURL: common.GetPointer("https://example.invalid")}
	patch := &model.Channel{}
	patch.SetSetting(dto.ChannelSettings{Decision: &dto.DecisionSettings{Provider: "dynamo"}})
	require.NoError(t, validateChannelEdit(patch, compatible))
	require.Nil(t, patch.BaseURL)
	require.Zero(t, patch.Type)
}

func TestDecisionChannelDiscoveryDoesNotFollowRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/models" {
			t.Error("unexpected redirected request")
		}
		http.Redirect(writer, request, "/other", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)
	channel := &model.Channel{Type: constant.ChannelTypeSystemOneCompatible, BaseURL: &server.URL, Key: "test"}
	channel.SetSetting(dto.ChannelSettings{Decision: &dto.DecisionSettings{Auth: "api-key"}})
	_, err := fetchChannelUpstreamModelIDs(channel)
	require.ErrorContains(t, err, "307")
}

func TestDecisionChannelProbe(t *testing.T) {
	userID := setupChannelCreateTest(t)
	for _, kind := range []int{constant.ChannelTypeTypeSafe, constant.ChannelTypeSystemOneCompatible} {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			assert.Equal(t, "/v1/systemone", request.URL.Path)
			assert.Equal(t, "Bearer test", request.Header.Get("Authorization"))
			raw, err := io.ReadAll(request.Body)
			assert.NoError(t, err)
			assert.Equal(t, "jev-latest", gjson.GetBytes(raw, "model").String())
			assert.Equal(t, "noul", gjson.GetBytes(raw, "questions.test.type").Str)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"answers":{"test":{"type":"noul","noul":0.98}}}`)
		}))
		t.Cleanup(server.Close)
		channel := &model.Channel{Type: kind, Key: "test", Models: "jev-latest", BaseURL: &server.URL}
		result := testChannel(t.Context(), channel, userID, "", "", false)
		require.NoError(t, result.localErr)
		require.Nil(t, result.newAPIError)
	}
}
