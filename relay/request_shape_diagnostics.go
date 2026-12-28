package relay

import (
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/types"
)

// responsesNamespaceFlattened reports one dissolved namespace container. It says
// what this relay did with the container, not that anything was lost: a member
// that did not survive is reported separately as namespaced_tool_dropped.
func responsesNamespaceFlattened(index int, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{
		Code:     "tool_namespace_flattened",
		Path:     fmt.Sprintf("tools[%d]", index),
		Message:  message,
		Severity: types.ConversionDiagnosticWarning,
		From:     types.RelayFormatOpenAIResponses,
		To:       types.RelayFormatOpenAIResponses,
	}
}

// responsesToolTypeOrNone names a member's type for a diagnostic, so an entry
// with no type reads as that fact instead of as an empty string.
func responsesToolTypeOrNone(toolType string) string {
	if toolType == "" {
		return "no type"
	}
	return fmt.Sprintf("type %q", toolType)
}

// responsesNamespacedToolDropped reports one namespace member that did not
// survive the flatten, under the code relaykit already uses for a namespace
// member lost while flattening. It is a semantic loss in relaykit's vocabulary —
// the client offered a tool the upstream will never see — so it keeps that
// severity.
func responsesNamespacedToolDropped(path string, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{
		Code:     "namespaced_tool_dropped",
		Path:     path,
		Message:  message,
		Severity: types.ConversionDiagnosticError,
		From:     types.RelayFormatOpenAIResponses,
		To:       types.RelayFormatOpenAIResponses,
	}
}

// responsesUnsupportedToolTypeMessage names the reason a type outside every
// bucket's vocabulary was omitted. It must not claim this relay does not know
// the type: the relay knows the type by name and has no rule that can send it,
// which is a different and narrower statement.
func responsesUnsupportedToolTypeMessage(toolType string) string {
	return fmt.Sprintf("this relay has no rule for the tool type %q, so the tool was omitted", toolType)
}

// responsesHostedToolStrippedMessage names the reason a hosted tool was
// omitted. Two situations reach it, and neither supports a claim about what the
// upstream would have done with the tool.
//
// A channel that declares no hosted type has no evidence that its endpoint
// executes any of them, and no evidence that it refuses them either: the table
// is built from positive evidence alone, so an empty set is the absence of an
// entry, not an observation of refusal. The message therefore reports only what
// this relay did — it did not forward the tool — and names the reason, that the
// channel declares no hosted type.
//
// A channel that declares some other hosted type is the same case with a
// non-empty set. The absence of a type from that list is not evidence that the
// endpoint rejects it: no vendor document was consulted for this type either
// way. So the message prints the declared set, so an operator reads "we did not
// forward this" rather than "the upstream refused it".
func responsesHostedToolStrippedMessage(executed map[string]struct{}, toolType string) string {
	if len(executed) > 0 {
		return fmt.Sprintf("this relay does not forward the hosted tool %q on this channel; the channel's declared set is {%s}",
			toolType, strings.Join(sortedToolTypes(executed), ", "))
	}
	return fmt.Sprintf("this relay does not forward the hosted tool %q on this channel; no hosted tool is declared for it", toolType)
}
