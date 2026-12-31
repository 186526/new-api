package decision

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMediaOrder(t *testing.T) {
	source := `{"model":"alias","state":"first <a> second <a>","assets":{"<a>":{"type":"image","format":"png","data_base64":"AQID"}},"questions":{"q":{"type":"noul","instructions":"urgent?"}}}`
	request := parsed(t, SystemOne, source)
	_, err := Convert(request, DecisionCapabilities{Protocol: OpenAI, MaxImages: 1})
	require.ErrorContains(t, err, "Total number of images")
	for _, format := range []string{OpenAI, Gemini} {
		converted, err := Convert(request, DecisionCapabilities{Protocol: format, MaxImages: 2})
		require.NoError(t, err)
		path := "input"
		if format == OpenAI {
			path += ".0.content"
		}
		parts := gjson.GetBytes(converted.Body, path).Array()
		require.Len(t, parts, 4)
		require.Equal(t, "first ", parts[0].Get("text").Str)
		require.Contains(t, parts[1].Raw, "AQID")
		require.Equal(t, " second ", parts[2].Get("text").Str)
		require.Contains(t, parts[3].Raw, "AQID")
	}
	target := DecisionCapabilities{Protocol: SystemOne, Provider: "cloudflare", Model: "clef-2"}
	_, err = Convert(request, target)
	require.ErrorContains(t, err, "allow_image_reordering")
	target.Loss = []string{"allow_image_reordering"}
	converted, err := Convert(request, target)
	require.NoError(t, err)
	require.Len(t, gjson.GetBytes(converted.Body, "images").Array(), 2)
	require.Len(t, converted.Diagnostics, 1)
}

func TestImageInQuestion(t *testing.T) {
	request := parsed(t, OpenAI, strings.Replace(requests[OpenAI], `"urgent?"`, `[{"type":"input_text","text":"urgent?"},{"type":"input_image","image_url":"https://example.com/1.jpg"}]`, 1))
	converted, err := Convert(request, DecisionCapabilities{Protocol: SystemOne})
	require.NoError(t, err)
	doc := gjson.ParseBytes(converted.Body)
	assets := doc.Get("assets").Map()
	require.Len(t, assets, 1)
	for name, asset := range assets {
		require.Equal(t, "https://example.com/1.jpg", asset.Get("url").Str)
		require.Equal(t, "urgent?"+name, doc.Get("questions.urgent.instructions").Str)
	}
	_, err = Convert(request, DecisionCapabilities{Protocol: Gemini})
	require.ErrorContains(t, err, "instructions")
}

func TestQuestionMediaPosition(t *testing.T) {
	request := parsed(t, SystemOne, `{"model":"alias","state":"<img>","assets":{"<img>":{"type":"image","format":"png","data_base64":"AQID"}},"questions":{"q":{"type":"noul","instructions":"See <img>"}}}`)
	_, err := Convert(request, DecisionCapabilities{Protocol: SystemOne, Provider: "cloudflare", Model: "clef-2", Loss: []string{"allow_image_reordering"}})
	require.Error(t, err)
	request = parsed(t, SystemOne, `{"model":"alias","state":"noul","assets":{"noul":{"type":"image","format":"png","data_base64":"AQID"}},"questions":{"q":{"type":"noul","instructions":"See?"}}}`)
	_, err = Convert(request, DecisionCapabilities{Protocol: SystemOne, MaxImages: 1})
	require.NoError(t, err)
}

func TestExplicitMediaGrants(t *testing.T) {
	const remote = "https://files.example.com/opaque"
	openAI := parsed(t, OpenAI, strings.Replace(requests[OpenAI], `"input":"order"`, `"input":[{"role":"user","content":[{"type":"input_image","image_url":"`+remote+`"}]}]`, 1))
	for _, protocol := range []string{OpenAI, Gemini, SystemOne} {
		target := DecisionCapabilities{Protocol: protocol, Media: []string{"image"}}
		_, err := Convert(openAI, target)
		require.ErrorContains(t, err, "remote")
		target.Media = append(target.Media, "remote")
		_, err = Convert(openAI, target)
		require.NoError(t, err)
	}
	gemini := parsed(t, Gemini, strings.Replace(requests[Gemini], `"input":"order"`, `"input":[{"type":"image","url":"`+remote+`","mime_type":"image/png"}]`, 1))
	_, err := Convert(gemini, DecisionCapabilities{Protocol: Gemini, Media: []string{"image"}})
	require.ErrorContains(t, err, "remote")
	request := parsed(t, SystemOne, strings.Replace(requests[SystemOne], `"state":"order"`, `"state":[{"type":"image_url","image_url":{"url":"`+remote+`"}}]`, 1))
	_, err = Convert(request, DecisionCapabilities{Provider: "perplexity", Protocol: SystemOne, Media: []string{"image"}})
	require.ErrorContains(t, err, "remote")
}

func TestStructuredInputCannotChangeMediaSemantics(t *testing.T) {
	const image = `{"type":"image_url","image_url":{"url":"https://img.example.com/example.png"}}`
	plain := parsed(t, OpenAI, strings.Replace(requests[OpenAI], `"input":"order"`, `"input":[{"role":"user","content":[{"type":"input_json","data":`+image+`}]}]`, 1))
	_, err := Convert(plain, DecisionCapabilities{Protocol: SystemOne, Provider: "perplexity", Media: []string{"remote", "image"}})
	require.Error(t, err)
	embedded := parsed(t, SystemOne, strings.Replace(requests[SystemOne], `"state":"order"`, `"state":[`+image+`]`, 1))
	_, err = Convert(embedded, DecisionCapabilities{Protocol: OpenAI, Loss: []string{"stringify_structured_input"}})
	require.Error(t, err)
}

func TestClefAllowsNativeDataObjects(t *testing.T) {
	request := parsed(t, SystemOne, strings.Replace(requests[SystemOne], `"state":"order"`, `"state":"order","images":[{"content_type":"image/png","base64":"AQID"}]`, 1))
	target := DecisionCapabilities{Protocol: SystemOne, Provider: "cloudflare", Model: "clef-2"}
	converted, err := Convert(request, target)
	require.NoError(t, err)
	require.JSONEq(t, strings.Replace(string(request.Raw), "alias", "clef-2", 1), string(converted.Body))
}
