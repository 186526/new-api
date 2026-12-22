package relay

import (
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// claudeBillingHeaderPrefix names the line Claude Code prepends to a system
// prompt to tell Anthropic's billing which client sent the request. A gateway
// lane that is not Anthropic's own API has no such account, and the line reads
// as prompt text to the upstream, so it is removed there.
const claudeBillingHeaderPrefix = "x-anthropic-billing-header:"

// claudeDynamicSegment matches the per-request cch= segment some clients append
// to the same header line. Its value changes on every request, so a stable
// prefix cache cannot hold it.
var claudeDynamicSegment = regexp.MustCompile(`\bcch=[^;]*;?`)

// stripClaudeBillingHeader removes the billing header line and the dynamic cch
// segment from a Claude request's system prompt before it reaches an upstream
// that is not Anthropic's own API. A request without the line is left as it is.
func stripClaudeBillingHeader(request *dto.ClaudeRequest) {
	if request == nil {
		return
	}
	if request.IsStringSystem() {
		request.SetStringSystem(stripBillingHeaderText(request.GetStringSystem()))
		return
	}
	system := request.ParseSystem()
	if len(system) == 0 {
		return
	}
	changed := false
	for index := range system {
		if system[index].Type != dto.ContentTypeText || system[index].Text == nil {
			continue
		}
		text := *system[index].Text
		stripped := stripBillingHeaderText(text)
		if stripped != text {
			system[index].Text = &stripped
			changed = true
		}
	}
	if changed {
		request.System = system
	}
}

func stripBillingHeaderText(text string) string {
	if !strings.Contains(strings.ToLower(text), claudeBillingHeaderPrefix) {
		return text
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), claudeBillingHeaderPrefix) {
			continue
		}
		kept = append(kept, claudeDynamicSegment.ReplaceAllString(line, ""))
	}
	return strings.TrimLeft(strings.Join(kept, "\n"), "\n")
}
