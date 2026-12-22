package openai

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

// recoverTextToolCalls turns tool calls a model wrote into its answer text into
// native ones. It runs only when the channel enabled the switch and the answer
// carries no native call, so a model that already answered natively is never
// rewritten. It reports whether the response changed.
func recoverTextToolCalls(info *relaycommon.RelayInfo, response *dto.OpenAITextResponse) bool {
	if info == nil {
		return false
	}
	policy := model_setting.GetGlobalSettings().TextToolCallRecovery
	if !policy.IsChannelEnabled(info.ChannelId, info.ChannelType) {
		return false
	}
	return relayconvert.RecoverChatToolCalls(response)
}
