package relay

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	"github.com/186526/new-api/relaykit/types"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func responsesToolTypes(toolTypes ...string) map[string]struct{} {
	hosted := make(map[string]struct{}, len(toolTypes))
	for _, toolType := range toolTypes {
		hosted[toolType] = struct{}{}
	}
	return hosted
}

// stripUnsupportedResponsesHostedTools removes the tool definitions the
// upstream cannot be shown to accept. The native Responses lane forwards the
// body, so nothing upstream filters these types: a channel that rejects them
// fails every request, which the relay reports as every channel failing.
//
// Every tools[].type falls in exactly one of five buckets, and there is no
// sixth answer:
//
//   - function and custom are the client-run tools; they pass through untouched
//     (relay/server_search.go:147 treats custom exactly as function).
//   - namespace groups those client-run tools. It is not a tool the provider
//     executes, so it is decided by its own rule rather than by the hosted
//     vocabulary: a channel that declares it receives the container as the
//     client wrote it, and any other channel receives its members hoisted into
//     the top-level list (flattenResponsesNamespaceTool). The members are the
//     client's own functions, so dropping the container without them would take
//     the client's whole toolset away while the upstream reported nothing.
//   - hosted is a type on responsesHostedVocabulary: a tool the provider runs.
//     responsesHostedToolsFor decides per channel which of them the endpoint
//     accepts; the ones it does not name are removed as unsupported_hosted_tool.
//   - unknown is any other type. Nothing in this relay has a rule for it, so it
//     is removed as unsupported_tool_type.
//
// The unknown bucket used to be kept, on the report that a gateway accepted
// three namespace tools while rejecting web_search. namespace has a rule of its
// own now, which is what that report called for: the container is dissolved and
// its functions are forwarded. What remains in the unknown bucket is a type with
// no handler here, and forwarding it puts the whole request at risk on an
// upstream that answers an unrecognised tools[].type with an error — xAI answers
// 400.
//
// Surviving tools are spliced back as raw bytes rather than decoded and
// re-encoded, because a map round trip sorts object keys and rounds integers
// through float64; relaykit/dto/openai_request_tool.go:34-35 states the invariant
// that round trip would break.
//
// This runs on the native lane only. A request the bridge converts to Chat
// reaches the hosted-tool filter inside relaykit instead, which flattens the
// same container (toolconv.decodeOpenAIResponsesDefinitions)
// and strips every non-function type because Chat Completions has no entry for
// any of them.
//
// It returns the request to send along with the diagnostics, and the caller
// must send what it returns. A converter may answer by value, and such an
// answer cannot be modified through the interface: responsesRequestValue hands
// back a pointer to this function's own copy, so a rewrite applied in place is
// lost the moment the function returns. Returning the request makes the rewrite
// and the report travel together — a caller that reads the diagnostics but
// forwards the request it passed in has itself, not this function, to blame for
// a request that reports a strip it did not make.
func stripUnsupportedResponsesHostedTools(convertedRequest any, info *relaycommon.RelayInfo) (any, []types.ConversionDiagnostic) {
	if info == nil {
		return convertedRequest, nil
	}
	typed, ok := responsesRequestValue(convertedRequest)
	if !ok || len(typed.Tools) == 0 {
		return convertedRequest, nil
	}
	var tools []json.RawMessage
	if err := common.Unmarshal(typed.Tools, &tools); err != nil {
		// The converter produced something other than a tool list; leaving the
		// bytes alone is the only safe answer.
		return convertedRequest, nil
	}
	hosted := responsesHostedVocabulary()
	executed := responsesHostedToolsFor(info.GetChannelType())
	_, namespaceDeclared := executed[responsesToolTypeNamespace]
	var diagnostics []types.ConversionDiagnostic
	kept := make([]json.RawMessage, 0, len(tools))
	surviving := make(map[string]struct{}, len(tools))
	// A member hoisted out of a namespace must not take a name another tool on
	// the same wire already holds, and the top-level tools are decided later in
	// the loop below, so the names that will reach the wire are collected first.
	// Only a tool that survives the strip reserves its name: a stripped tool is
	// not on the wire and must not block a hoisted member.
	for _, tool := range tools {
		toolType := responsesToolTypeOf(tool)
		_, runs := executed[toolType]
		if toolType != "" && toolType != responsesToolTypeFunction && toolType != responsesToolTypeCustom && !runs {
			continue
		}
		if toolType == responsesToolTypeNamespace && !namespaceDeclared {
			continue
		}
		if name := strings.TrimSpace(gjson.GetBytes(tool, "name").String()); name != "" {
			surviving[name] = struct{}{}
		}
	}
	stripped := make(map[string]struct{}, len(tools))
	flattenedChoices := make(map[responsesNamespaceToolKey]string)
	rewritten := false
	for index, tool := range tools {
		toolType := responsesToolTypeOf(tool)
		if toolType == responsesToolTypeNamespace {
			if namespaceDeclared {
				// The endpoint parses the container, so it reaches the wire as
				// the client wrote it and its members are not rewritten.
				kept = append(kept, tool)
				continue
			}
			members, memberDiagnostics := flattenResponsesNamespaceTool(tool, index, surviving, flattenedChoices)
			kept = append(kept, members...)
			diagnostics = append(diagnostics, memberDiagnostics...)
			// The container itself is gone, so the list no longer matches the
			// client's bytes even when every member was hoisted.
			rewritten = true
			continue
		}
		if toolType == "" || toolType == responsesToolTypeFunction || toolType == responsesToolTypeCustom {
			kept = append(kept, tool)
			continue
		}
		_, isHosted := hosted[toolType]
		_, runs := executed[toolType]
		if isHosted && runs {
			kept = append(kept, tool)
			continue
		}
		stripped[toolType] = struct{}{}
		code, message := "unsupported_tool_type", responsesUnsupportedToolTypeMessage(toolType)
		if isHosted {
			code, message = "unsupported_hosted_tool", responsesHostedToolStrippedMessage(executed, toolType)
		}
		diagnostics = append(diagnostics, types.ConversionDiagnostic{
			Code:     code,
			Path:     fmt.Sprintf("tools[%d]", index),
			Message:  message,
			Severity: types.ConversionDiagnosticWarning,
			From:     types.RelayFormatOpenAIResponses,
			To:       types.RelayFormatOpenAIResponses,
		})
		rewritten = true
	}
	if !rewritten {
		// Nothing was removed and no name changed, so the client's tool bytes
		// are already the right ones: rewriting them would round trip a document
		// the upstream accepts as it stands.
		return convertedRequest, diagnostics
	}
	if len(kept) == 0 {
		typed.Tools = nil
	} else if encoded, err := common.Marshal(kept); err == nil {
		typed.Tools = encoded
	}
	stripDanglingResponsesToolControls(typed, len(kept), surviving, stripped, flattenedChoices)
	return typed, diagnostics
}

// responsesNamespaceToolKey names one member of a namespace container the way
// the client wrote it, so a tool_choice that referred to the member can be
// pointed at the name the member now travels under.
type responsesNamespaceToolKey struct {
	namespace string
	name      string
}

// flattenResponsesNamespaceTool dissolves a namespace container into the client
// tools it groups, for a channel whose endpoint cannot be shown to parse the
// container. Each member keeps its own definition and is hoisted into the
// top-level list under convmeta.NamespacedToolName, the name relaykit gives the
// same member on the bridged lane
// (toolconv.decodeOpenAIResponsesDefinitions); the container is
// removed.
//
// surviving holds every name already taken; a member whose flattened name is
// taken is dropped instead of shadowing it, and the drop is reported as
// namespaced_tool_dropped — the code relaykit reports for the same collision. A
// member that is not a client tool (a hosted type, an unknown type, or an object
// with no name) cannot be hoisted, and it is dropped and reported the same way:
// the container is gone, so nothing could refer to it any more.
func flattenResponsesNamespaceTool(tool json.RawMessage, index int, surviving map[string]struct{}, flattenedChoices map[responsesNamespaceToolKey]string) ([]json.RawMessage, []types.ConversionDiagnostic) {
	namespaceName := strings.TrimSpace(gjson.GetBytes(tool, "name").String())
	var diagnostics []types.ConversionDiagnostic
	kept := make([]json.RawMessage, 0, len(gjson.GetBytes(tool, "tools").Array()))
	for memberIndex, member := range gjson.GetBytes(tool, "tools").Array() {
		raw := json.RawMessage(member.Raw)
		memberType := responsesToolTypeOf(raw)
		name := strings.TrimSpace(gjson.GetBytes(raw, "name").String())
		path := fmt.Sprintf("tools[%d].tools[%d]", index, memberIndex)
		if (memberType != responsesToolTypeFunction && memberType != responsesToolTypeCustom) || name == "" {
			diagnostics = append(diagnostics, responsesNamespacedToolDropped(path,
				fmt.Sprintf("a namespace carries the client's own function and custom tools; this entry carries %s and could not be hoisted out of namespace %q",
					responsesToolTypeOrNone(memberType), namespaceName)))
			continue
		}
		flattenedName := convmeta.NamespacedToolName(namespaceName, name)
		if _, taken := surviving[flattenedName]; taken {
			diagnostics = append(diagnostics, responsesNamespacedToolDropped(path,
				fmt.Sprintf("tool %q from namespace %q is sent as %q, a name another tool already uses, so it was omitted", name, namespaceName, flattenedName)))
			continue
		}
		encoded, err := sjson.SetBytes(raw, "name", flattenedName)
		if err != nil {
			diagnostics = append(diagnostics, responsesNamespacedToolDropped(path,
				fmt.Sprintf("tool %q from namespace %q could not be renamed to %q, so it was omitted", name, namespaceName, flattenedName)))
			continue
		}
		surviving[flattenedName] = struct{}{}
		flattenedChoices[responsesNamespaceToolKey{namespace: namespaceName, name: name}] = flattenedName
		kept = append(kept, encoded)
	}
	// The container is gone, so the member list this function returns is what
	// the caller sends. The strip returns that request, so the rewrite needs no
	// report to travel through; this diagnostic states what happened to the
	// container and nothing else. It is emitted for every dissolved container,
	// the default namespace included, where it states that the members are now
	// top-level tools rather than claiming a name changed.
	if namespaceName == "" {
		diagnostics = append(diagnostics, responsesNamespaceFlattened(index,
			"the namespace carries no name of its own, so its tools are sent as top-level tools"))
	} else if namespaceName == convmeta.DefaultResponsesToolNamespace {
		diagnostics = append(diagnostics, responsesNamespaceFlattened(index,
			fmt.Sprintf("namespace %q groups the client's tools under the names they already have, so they are sent as top-level tools under those names", namespaceName)))
	} else {
		diagnostics = append(diagnostics, responsesNamespaceFlattened(index,
			fmt.Sprintf("tools in namespace %q are sent as functions named %q", namespaceName, convmeta.NamespacedToolName(namespaceName, "<name>"))))
	}
	return kept, diagnostics
}

// sortedToolTypes lists a declared set in a fixed order, so the same channel
// always words its message the same way and a test can assert the text.
func sortedToolTypes(toolTypes map[string]struct{}) []string {
	sorted := make([]string, 0, len(toolTypes))
	for toolType := range toolTypes {
		sorted = append(sorted, toolType)
	}
	sort.Strings(sorted)
	return sorted
}

// responsesToolTypeFunction is the tool type a Responses client declares for a
// tool it runs itself, and is the one type every upstream accepts.
const responsesToolTypeFunction = "function"

// responsesToolTypeCustom is the second tool type the client runs itself: a
// free-form tool whose arguments are a bare string rather than a JSON schema,
// carried back as custom_tool_call items. relay/server_search.go:147 treats it
// exactly as it treats function, so this layer knows it and must not report it
// as an unrecognised type.
const responsesToolTypeCustom = "custom"

// The three hosted members of the OpenAI Tool union that the Chat lane's list
// does not carry, plus the namespace container. Each is a real type, not a name
// this relay invented: computer is the union's computer-use tool and relaykit
// maps it to KindComputerUse
// (toolconv.kindFromNativeType); shell and
// tool_search are listed beside local_shell in the same union; and namespace is
// the container a client groups its own functions in, which relaykit flattens
// into the top-level list
// (toolconv.decodeOpenAIResponsesDefinitions). The first three
// run on the provider, namespace does not; the constants are named together
// because the classification has to tell all four apart from a type with no
// handler at all.
const (
	responsesToolTypeComputer   = "computer"
	responsesToolTypeShell      = "shell"
	responsesToolTypeToolSearch = "tool_search"
	responsesToolTypeNamespace  = "namespace"
)

// responsesToolTypeOf reads the one member the strip needs to decide on a tool.
// The rest of the object stays raw so its bytes reach the upstream unchanged.
func responsesToolTypeOf(tool json.RawMessage) string {
	return strings.TrimSpace(gjson.GetBytes(tool, "type").String())
}
