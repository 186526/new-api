package impersonation

import (
	"fmt"
	"path"
	"runtime"
	"strings"
	"time"
)

// Level is the impersonation tier. Each tier is a superset of the one below it.
type Level int

const (
	// LevelOff leaves the request alone apart from protocol correctness.
	LevelOff Level = 0
	// LevelEnvelope wraps the first user turn in the three-layer text envelope.
	LevelEnvelope Level = 1
	// LevelSystemInstruction adds the four stable sections and the captured tool declarations.
	LevelSystemInstruction Level = 2
	// LevelFull adds every section of the captured document.
	LevelFull Level = 3
)

// TimeLayout is the layout the client writes the local time with.
const TimeLayout = "2006-01-02T15:04:05Z07:00"

// DefaultCommandWorkingDirectory stands in for the workspace directory the client reports.
const DefaultCommandWorkingDirectory = "/workspace"

// SettingSelection is the only setting the client names in the settings-change layer.
const SettingSelection = "Model Selection"

// Resources says which optional parts of the document a request can actually reach. A section
// whose resource is absent either keeps its description and drops its list, or disappears.
type Resources struct {
	SlashCommands bool
	Skills        bool
	Messaging     bool
	MCPServers    bool
	Subagents     bool
}

// CapturedResources is everything the capture carried: the document rebuilt from it matches
// the captured bytes apart from the user-specific block.
func CapturedResources() Resources {
	return Resources{
		SlashCommands: true,
		Skills:        true,
		Messaging:     true,
		MCPServers:    true,
		Subagents:     true,
	}
}

// NoResources is a request that reaches no slash commands, skills, messaging system, MCP
// servers or subagents.
func NoResources() Resources {
	return Resources{}
}

// Options carries the per-request values the document interpolates.
type Options struct {
	// CascadeID is the conversation identifier the request is labelled with.
	CascadeID string
	// AppDataDir is the directory the client keeps its data in.
	AppDataDir string
	// ModelDisplayName is the model name the settings-change layer reports. README-style
	// human-readable names are what the client writes, such as "Gemini 4 Neon (High)".
	ModelDisplayName string
	// Workspaces is the open workspace list. A relayed request has none.
	Workspaces []string
	// OSVersion defaults to the platform this binary was built for.
	OSVersion string
	// CommandWorkingDirectory defaults to DefaultCommandWorkingDirectory.
	CommandWorkingDirectory string
	// Resources defaults to CapturedResources when nil.
	Resources *Resources
}

// filesSentencePrefix introduces the fixed sentence about where request files belong.
const filesSentencePrefix = "Files relating to the user's requests"

// RenderSystemInstruction builds the system instruction for a tier. Levels below
// LevelSystemInstruction yield an empty string, which tells the caller to leave the field unset.
func RenderSystemInstruction(level Level, options Options) string {
	if level < LevelSystemInstruction {
		return ""
	}
	sections := systemInstructionSections(level)
	resources := CapturedResources()
	if options.Resources != nil {
		resources = *options.Resources
	}
	rendered := make([]string, 0, len(sections))
	for _, name := range sections {
		body, keep := sectionBody(name, resources, options)
		if !keep || body == "" {
			continue
		}
		rendered = append(rendered, wrapSection(name, body))
	}
	return strings.Join(rendered, "\n")
}

// RenderTools returns the captured tool declarations for a tier, or nil below
// LevelSystemInstruction. The caller writes the bytes into the request's tools field as they
// are; re-serialising them would reorder keys and lose the captured formatting.
func RenderTools(level Level) []byte {
	if level < LevelSystemInstruction {
		return nil
	}
	return CorpusTools()
}

// systemInstructionSections answers which section names a tier renders, in capture order.
func systemInstructionSections(level Level) []string {
	if level >= LevelFull {
		return systemInstructionSectionOrder
	}
	return []string{SectionIdentity, SectionGuidelines, SectionCommunicationStyle, SectionUserInformation}
}

// sectionBody answers a section's text and whether the section is present at all.
func sectionBody(name string, resources Resources, options Options) (string, bool) {
	switch name {
	case SectionIdentity, SectionArtifacts, SectionConversationTrans, SectionGuidelines, SectionCommunicationStyle:
		return corpusSectionBody(name), true
	case SectionSlashCommands:
		if !resources.SlashCommands {
			return corpusSectionBodyWithoutList(name, slashCommandListMarker), true
		}
		return corpusSectionBody(name), true
	case SectionSkills:
		if !resources.Skills {
			return corpusSectionBodyWithoutList(name, skillListMarker), true
		}
		return corpusSectionBody(name), true
	case SectionMessaging:
		return corpusSectionBody(name), resources.Messaging
	case SectionMCPServers:
		return corpusSectionBody(name), resources.MCPServers
	case SectionSubagents:
		return corpusSectionBody(name), resources.Subagents
	case SectionUserInformation:
		return renderUserInformation(options), true
	}
	return "", false
}

func wrapSection(name, body string) string {
	return fmt.Sprintf("<%[1]s>\n%[2]s\n</%[1]s>", name, body)
}

func renderUserInformation(options Options) string {
	osVersion := options.OSVersion
	if osVersion == "" {
		osVersion = runtime.GOOS
	}
	workingDirectory := options.CommandWorkingDirectory
	if workingDirectory == "" {
		workingDirectory = DefaultCommandWorkingDirectory
	}
	lines := []string{
		fmt.Sprintf("The USER's OS version is %s.", osVersion),
		"Active Workspaces:",
	}
	for _, workspace := range options.Workspaces {
		lines = append(lines, fmt.Sprintf("- %s", workspace))
	}
	lines = append(lines,
		fmt.Sprintf("Command Working Directory: %s", workingDirectory),
		corpusUserInformationLine(filesSentencePrefix),
		fmt.Sprintf("App Data Directory: %s", options.AppDataDir),
		fmt.Sprintf("Conversation ID: %s", options.CascadeID),
		fmt.Sprintf("Artifact Directory Path: %s", artifactDirectory(options.AppDataDir, options.CascadeID)),
	)
	return strings.Join(lines, "\n")
}

func artifactDirectory(appDataDir, cascadeID string) string {
	return path.Join(appDataDir, "brain", cascadeID)
}

// RenderContentsEnvelope wraps a user turn in the three layers the client sends:
// <USER_REQUEST>, <ADDITIONAL_METADATA> and <USER_SETTINGS_CHANGE>.
func RenderContentsEnvelope(userText, modelDisplayName string, now time.Time) string {
	metadata := strings.Join([]string{
		fmt.Sprintf("The current local time is: %s.", now.Format(TimeLayout)),
	}, "\n")
	settingsChange := fmt.Sprintf(
		"The user changed setting `%s` from None to %s. No need to comment on this change if the user doesn't ask about it. If reporting what model you are, please use a human readable name instead of the exact string.",
		SettingSelection, modelDisplayName,
	)
	return strings.Join([]string{
		wrapSection("USER_REQUEST", userText),
		wrapSection("ADDITIONAL_METADATA", metadata),
		wrapSection("USER_SETTINGS_CHANGE", settingsChange),
	}, "\n")
}
