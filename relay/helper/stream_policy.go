package helper

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Keep the original event type, usage, tool arguments and terminal markers.
func frameTextPaths(event gjson.Result) []string {
	switch event.Get("type").String() {
	case "response.output_text.delta":
		return []string{"delta"}
	case "content_block_delta":
		if event.Get("delta.type").String() == "text_delta" {
			return []string{"delta.text"}
		}
	}
	var paths []string
	event.Get("choices").ForEach(func(index, _ gjson.Result) bool {
		paths = append(paths, "choices."+index.String()+".delta.content")
		return true
	})
	event.Get("candidates").ForEach(func(index, candidate gjson.Result) bool {
		candidate.Get("content.parts").ForEach(func(position, part gjson.Result) bool {
			if !part.Get("thought").Bool() {
				paths = append(paths, "candidates."+index.String()+".content.parts."+position.String()+".text")
			}
			return true
		})
		return true
	})
	return paths
}

type framePolicy struct {
	Model    string `json:"model"`
	Group    string `json:"group"`
	Previous string `json:"previous"`
	Text     string `json:"text"`
}

func newFramePolicy(info *relaycommon.RelayInfo) *framePolicy {
	if !hookjs.Enabled("streamFrame") {
		return nil
	}
	return &framePolicy{Model: info.OriginModelName, Group: info.UsingGroup}
}

func (policy *framePolicy) filter(ctx *gin.Context, data string) (string, error) {
	event := gjson.Parse(data)
	for _, path := range frameTextPaths(event) {
		value := event.Get(path)
		if value.Type != gjson.String {
			continue
		}
		policy.Text = value.String()
		var decision struct {
			Action string
			Text   *string
		}
		apply, err := hookjs.Decide(ctx, "streamFrame", policy, func(raw json.RawMessage) error {
			if err := json.Unmarshal(raw, &decision); err != nil {
				return err
			}
			if decision.Action == "default" || decision.Action == "skip" || decision.Action == "apply" && decision.Text != nil {
				return nil
			}
			return hookjs.ErrInvalidResult
		})
		if err != nil {
			return "", err
		}
		if apply && decision.Action == "apply" {
			data, err = sjson.Set(data, path, *decision.Text)
			if err != nil {
				return "", err
			}
		}
		policy.Previous = policy.Text
		if len(policy.Previous) > 4096 {
			policy.Previous = policy.Previous[len(policy.Previous)-4096:]
			for !utf8.RuneStart(policy.Previous[0]) {
				policy.Previous = policy.Previous[1:]
			}
		}
	}
	return data, nil
}
