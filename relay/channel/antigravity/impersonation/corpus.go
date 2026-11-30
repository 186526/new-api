// Package impersonation rebuilds the agy CLI's system instruction and request envelope from
// the prompt and tool declarations captured from the real client. The corpus is embedded so a
// running gateway never reads it from disk.
package impersonation

import (
	_ "embed"
	"strings"
)

//go:embed system_instruction.txt
var systemInstructionCorpus string

//go:embed tools.json
var toolsCorpus []byte

// System instruction section names, in the order the captured document carries them.
const (
	SectionIdentity           = "identity"
	SectionTerminalSandbox    = "terminal_sandbox"
	SectionArtifacts          = "artifacts"
	SectionConversationTrans  = "conversation_transcript"
	SectionGuidelines         = "guidelines"
	SectionCommunicationStyle = "communication_style"
	SectionSlashCommands      = "slash_commands"
	SectionMessaging          = "messaging"
	SectionMCPServers         = "mcp_servers"
	SectionSubagents          = "subagents"
	SectionSkills             = "skills"
	SectionUserInformation    = "user_information"
)

// Section order in the capture. Sections are matched by name rather than by a generic tag
// pattern because the document body also carries `<label>` and `<toolName>` placeholders.
var systemInstructionSectionOrder = []string{
	SectionIdentity,
	SectionTerminalSandbox,
	SectionArtifacts,
	SectionConversationTrans,
	SectionGuidelines,
	SectionCommunicationStyle,
	SectionSlashCommands,
	SectionMessaging,
	SectionMCPServers,
	SectionSubagents,
	SectionSkills,
	SectionUserInformation,
}

// List markers: the text a list section keeps when its list is omitted.
const (
	slashCommandListMarker = "Available slash commands you can recommend to the user:"
	skillListMarker        = "Available skills:"
)

// CorpusSystemInstruction returns the captured document exactly as embedded.
func CorpusSystemInstruction() string {
	return systemInstructionCorpus
}

// CorpusTools returns the captured tool declarations exactly as embedded. The document is a
// one-element array whose single entry carries `functionDeclarations`.
func CorpusTools() []byte {
	tools := make([]byte, len(toolsCorpus))
	copy(tools, toolsCorpus)
	return tools
}

// corpusSectionBody returns the text between a section's tags, without the single newline
// that separates each tag from its text.
func corpusSectionBody(name string) string {
	open := "<" + name + ">\n"
	close := "\n</" + name + ">"
	start := strings.Index(systemInstructionCorpus, open)
	if start < 0 {
		return ""
	}
	start += len(open)
	end := strings.Index(systemInstructionCorpus[start:], close)
	if end < 0 {
		return ""
	}
	return systemInstructionCorpus[start : start+end]
}

// corpusSectionBodyWithoutList keeps a list section's description and drops the list, which
// names resources a relayed request does not have.
func corpusSectionBodyWithoutList(name, marker string) string {
	body := corpusSectionBody(name)
	index := strings.Index(body, marker)
	if index < 0 {
		return body
	}
	return strings.TrimRight(body[:index], "\n")
}

// corpusUserInformationLine returns the one fixed sentence of the user information block that
// is neither a labelled value nor a list item.
func corpusUserInformationLine(prefix string) string {
	for _, line := range strings.Split(corpusSectionBody(SectionUserInformation), "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}
