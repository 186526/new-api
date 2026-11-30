package antigravity

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
)

func decodeLabels(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var envelope struct {
		Request struct {
			Labels map[string]string `json:"labels"`
		} `json:"request"`
	}
	if err := common.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Request.Labels
}

func modelEnumTestRequest() *dto.GeminiChatRequest {
	return &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{
		{Role: "user", Parts: []dto.GeminiPart{{Text: "hello"}}},
	}}
}

// 缓存里有服务端下发的线上编号时，model_enum 取该值，而不是静态表里的 M467。
func TestRequestBodyTakesModelEnumFromCache(t *testing.T) {
	channelID := 41001
	service.StoreAntigravityModelEnums(channelID, map[string]string{
		"gemini-4-neon-high": "MODEL_PLACEHOLDER_M532",
	})
	t.Cleanup(func() { service.ResetAntigravityModelCatalog(channelID) })

	body, err := buildRequestBody("gemini-4-neon-high", "project", modelEnumTestRequest(), requestOptions{seed: requestSeed{channelID: channelID}})
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeLabels(t, body)["model_enum"]; got != "MODEL_PLACEHOLDER_M532" {
		t.Errorf("model_enum = %q, want MODEL_PLACEHOLDER_M532", got)
	}
}

// 缓存缺失、渠道 models 字段里也没有手写编号时，整个 model_enum 键省略。
func TestRequestBodyOmitsModelEnumWhenUnknown(t *testing.T) {
	body, err := buildRequestBody("gemini-4-neon-high", "project", modelEnumTestRequest(), requestOptions{seed: requestSeed{channelID: 41002}})
	if err != nil {
		t.Fatal(err)
	}
	labels := decodeLabels(t, body)
	if _, present := labels["model_enum"]; present {
		t.Errorf("model_enum present for an unknown model: %q", labels["model_enum"])
	}
	if _, present := labels["cascade_id"]; !present {
		t.Error("unrelated labels disappeared")
	}
}

// 管理员在渠道 models 字段里直接写 M 编号时原样透传。
func TestRequestBodyPassesThroughHandwrittenModelEnum(t *testing.T) {
	body, err := buildRequestBody("M532", "project", modelEnumTestRequest(), requestOptions{seed: requestSeed{channelID: 41003}})
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeLabels(t, body)["model_enum"]; got != "MODEL_PLACEHOLDER_M532" {
		t.Errorf("model_enum = %q, want MODEL_PLACEHOLDER_M532", got)
	}
}

// 请求模型名本身就是合法 M 编号、缓存里也有该名对应的值时，取缓存值而不是透传手写值。
func TestRequestBodyPrefersCacheOverHandwritten(t *testing.T) {
	channelID := 41004
	service.StoreAntigravityModelEnums(channelID, map[string]string{
		"M532": "MODEL_PLACEHOLDER_M999",
	})
	t.Cleanup(func() { service.ResetAntigravityModelCatalog(channelID) })

	body, err := buildRequestBody("M532", "project", modelEnumTestRequest(), requestOptions{seed: requestSeed{channelID: channelID}})
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeLabels(t, body)["model_enum"]; got != "MODEL_PLACEHOLDER_M999" {
		t.Errorf("model_enum = %q, want the cached MODEL_PLACEHOLDER_M999 rather than the handwritten M532", got)
	}
}

// 静态表与线上编号无关：同一模型在缓存为空时不会回落到 M467。
func TestRequestBodyDoesNotFallBackToStaticCatalog(t *testing.T) {
	body, err := buildRequestBody(modelname.Resolve("gemini-4-neon", "high"), "project", modelEnumTestRequest(), requestOptions{seed: requestSeed{channelID: 41005}})
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeLabels(t, body)["model_enum"]; got != "" {
		t.Errorf("model_enum = %q, want the key to be omitted", got)
	}
}
