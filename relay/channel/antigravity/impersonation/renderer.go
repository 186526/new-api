package impersonation

import (
	"fmt"
	"path"
	"runtime"
	"strings"
	"time"
	// Embed the zone database so the envelope's named zone resolves even in a distroless
	// host image, instead of silently falling back when /usr/share/zoneinfo is absent.
	_ "time/tzdata"

	"github.com/QuantumNous/new-api/common"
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

// DefaultEnvelopeTimeZone is the zone the captured client's +08:00 local time is reported in.
// Every envelope is rendered in this zone, so the output is `2026-11-29T02:07:18+08:00`
// whatever the pod's TZ is set to.
const DefaultEnvelopeTimeZone = "Asia/Taipei"

// EnvelopeTimeZoneEnv names the environment variable that overrides DefaultEnvelopeTimeZone.
const EnvelopeTimeZoneEnv = "ANTIGRAVITY_IMPERSONATION_TIMEZONE"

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
	case SectionIdentity, SectionTerminalSandbox, SectionArtifacts, SectionConversationTrans, SectionGuidelines, SectionCommunicationStyle:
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
//
// The metadata timestamp is rendered in the configured envelope zone rather than the zone
// `now` was taken in: `time.Now()` carries the process zone, and a relayed gateway runs under
// TZ: UTC, so formatting it in place would emit `...Z` where the captured client wrote
// `+08:00`. A caller that pinned an explicit zone other than UTC or Local keeps that zone.
func RenderContentsEnvelope(userText, modelDisplayName string, now time.Time) string {
	metadata := strings.Join([]string{
		fmt.Sprintf("The current local time is: %s.", envelopeTimestamp(now).Format(TimeLayout)),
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

// envelopeTimestamp maps `now` onto the zone its timestamp is written in. A UTC or process-local
// zone is the caller's unspecified default and is replaced by the configured envelope zone; any
// other zone the caller set explicitly is kept, so an explicit offset still renders as itself.
func envelopeTimestamp(now time.Time) time.Time {
	zone := now.Location()
	if zone == time.UTC || zone == time.Local {
		return now.In(envelopeTimeZone())
	}
	return now
}

// envelopeTimeZone resolves the zone the metadata timestamp falls back to. The override is read
// on every call so a test or a redeploy can change it without restarting; a name that does not
// resolve falls back to the default rather than failing the request.
func envelopeTimeZone() *time.Location {
	name := common.GetEnvOrDefaultString(EnvelopeTimeZoneEnv, DefaultEnvelopeTimeZone)
	if location, err := time.LoadLocation(name); err == nil {
		return location
	}
	if location, err := time.LoadLocation(DefaultEnvelopeTimeZone); err == nil {
		return location
	}
	// The named database failed even with time/tzdata embedded; keep the captured +08:00
	// offset rather than silently emitting a trailing Z.
	return time.FixedZone(DefaultEnvelopeTimeZone, 8*60*60)
}
