package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// geminiModelsPayload keeps the model objects as raw JSON so a test can tell a
// field the handler never wrote (absent) from one it wrote as null. A typed
// []dto.GeminiModel would decode a null and an absent field the same way.
type geminiModelsPayload struct {
	Models []map[string]any `json:"models"`
}

func listGeminiModels(t *testing.T, servedModels []string) geminiModelsPayload {
	t.Helper()

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       2001,
		Username: "gemini-model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	abilities := make([]model.Ability, 0, len(servedModels))
	for _, name := range servedModels {
		abilities = append(abilities, model.Ability{Group: "default", Model: name, ChannelId: 1, Enabled: true})
	}
	require.NoError(t, db.Create(&abilities).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
	ctx.Set("id", 2001)

	ListModels(ctx, constant.ChannelTypeGemini)

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload geminiModelsPayload
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	return payload
}

func geminiModelByName(t *testing.T, payload geminiModelsPayload, name string) map[string]any {
	t.Helper()

	for _, entry := range payload.Models {
		if entry["name"] == name {
			return entry
		}
	}
	t.Fatalf("model %q is missing from the answer: %+v", name, payload.Models)
	return nil
}

// supportedGenerationMethods must name the methods the gateway actually
// answers for the model, which is what the client acts on.
func TestListModelsGeminiNamesTheMethodsEachModelServes(t *testing.T) {
	withSelfUseModeEnabled(t)

	payload := listGeminiModels(t, []string{
		"gemini-2.5-pro",
		"gemini-embedding-001",
		"imagen-4.0-generate-001",
	})

	cases := []struct {
		modelName string
		want      []any
	}{
		{"gemini-2.5-pro", []any{"generateContent", "streamGenerateContent"}},
		{"gemini-embedding-001", []any{"embedContent", "batchEmbedContents"}},
		{"imagen-4.0-generate-001", []any{}},
	}
	for _, tc := range cases {
		entry := geminiModelByName(t, payload, tc.modelName)
		assert.Equal(t, tc.want, entry["supportedGenerationMethods"], "%s methods", tc.modelName)
	}
}

// An Imagen model is served by no /v1beta path, so its method list is an empty
// array rather than a missing or null member: the client reads the empty list
// as "this gateway offers none of its methods here" and skips the model.
func TestListModelsGeminiAnswersImagenWithAnEmptyMethodList(t *testing.T) {
	withSelfUseModeEnabled(t)

	payload := listGeminiModels(t, []string{"imagen-4.0-generate-001"})
	entry := geminiModelByName(t, payload, "imagen-4.0-generate-001")

	methods, present := entry["supportedGenerationMethods"]
	require.True(t, present, "imagen must keep the supportedGenerationMethods member")
	require.NotNil(t, methods, "imagen must answer an empty list, not null")
	assert.Equal(t, []any{}, methods, "imagen must claim no method")
}

// Every text model the list offers is answered by generateContent, so its
// methods must never be absent and must keep that one name.
func TestListModelsGeminiAlwaysWritesAGenerationMethod(t *testing.T) {
	withSelfUseModeEnabled(t)

	payload := listGeminiModels(t, []string{"deepseek-v4.1-flash", "gemini-2.5-flash"})
	require.NotEmpty(t, payload.Models)

	for _, entry := range payload.Models {
		methods, present := entry["supportedGenerationMethods"]
		require.True(t, present, "%v is missing supportedGenerationMethods", entry["name"])
		require.NotNil(t, methods, "%v answered a null method list", entry["name"])
		assert.Contains(t, methods, "generateContent", "%v must keep generateContent", entry["name"])
	}
}

// The token limits stay null until the gateway has a real per-model source for
// them. This pins that decision: a number added here would be one the client
// sizes its context window from, so it may not be invented.
func TestListModelsGeminiLeavesTheTokenLimitsUnknown(t *testing.T) {
	withSelfUseModeEnabled(t)

	payload := listGeminiModels(t, []string{"gemini-2.5-pro", "deepseek-v4.1-flash"})
	require.NotEmpty(t, payload.Models)

	for _, entry := range payload.Models {
		for _, field := range []string{"inputTokenLimit", "outputTokenLimit"} {
			value, present := entry[field]
			require.True(t, present, "%v must keep the %s member", entry["name"], field)
			assert.Nil(t, value, "%v must not report a guessed %s", entry["name"], field)
		}
	}
}

// Fields the mission left alone keep answering what they answered before.
func TestListModelsGeminiKeepsTheUntouchedFields(t *testing.T) {
	withSelfUseModeEnabled(t)

	payload := listGeminiModels(t, []string{"gemini-2.5-pro"})
	entry := geminiModelByName(t, payload, "gemini-2.5-pro")

	assert.Equal(t, "gemini-2.5-pro", entry["displayName"])
	assert.Nil(t, entry["baseModelId"])
	assert.Nil(t, entry["version"])
	assert.Nil(t, entry["description"])
}
