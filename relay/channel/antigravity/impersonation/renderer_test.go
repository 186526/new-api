package impersonation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var captureOptions = Options{
	CascadeID:               "bcf221ed-1b92-4814-b8a2-6ec99c7e9ec1",
	AppDataDir:              "/home/real186/.gemini/antigravity-cli",
	Workspaces:              []string{"/tmp/agycap"},
	OSVersion:               "linux",
	CommandWorkingDirectory: "/tmp/agycap",
}

func TestCorpusMatchesCapture(t *testing.T) {
	if got := len(CorpusSystemInstruction()); got != 33649 {
		t.Fatalf("system instruction length = %d, want 33649", got)
	}
	tools := CorpusTools()
	var declarations []struct {
		FunctionDeclarations []struct {
			Name string `json:"name"`
		} `json:"functionDeclarations"`
	}
	if err := json.Unmarshal(tools, &declarations); err != nil {
		t.Fatalf("unmarshal tools: %v", err)
	}
	if len(declarations) != 1 || len(declarations[0].FunctionDeclarations) != 18 {
		t.Fatalf("tools shape = %d entries / %d declarations, want 1 / 18", len(declarations), len(declarations[0].FunctionDeclarations))
	}
	want := []string{
		"read_file", "run_command", "manage_task", "update_steps", "send_message", "schedule",
		"invoke_subagent", "define_subagent", "manage_subagents", "write_file", "edit_file",
		"search_web", "run_workflow", "swarm", "ask_question", "call_mcp_tool", "list_resources",
		"read_resource",
	}
	for index, declaration := range declarations[0].FunctionDeclarations {
		if declaration.Name != want[index] {
			t.Errorf("declaration %d = %q, want %q", index, declaration.Name, want[index])
		}
	}
}

func TestRenderFullLevelReproducesCapture(t *testing.T) {
	got := RenderSystemInstruction(LevelFull, captureOptions)
	if len(got) != 33649 {
		t.Fatalf("length = %d, want 33649", len(got))
	}
	if got != CorpusSystemInstruction() {
		t.Fatal("level 3 rendering differs from the captured document")
	}
}

func TestRenderSectionOrder(t *testing.T) {
	rendered := RenderSystemInstruction(LevelFull, captureOptions)
	previous := -1
	for _, name := range systemInstructionSectionOrder {
		tag := "<" + name + ">"
		index := strings.Index(rendered, tag)
		if index < 0 {
			t.Fatalf("section %s missing", name)
		}
		if index < previous {
			t.Fatalf("section %s out of order", name)
		}
		if strings.Count(rendered, tag) != 1 {
			t.Fatalf("section %s appears %d times", name, strings.Count(rendered, tag))
		}
		previous = index
	}
	if len(systemInstructionSectionOrder) != 12 {
		t.Fatalf("section order lists %d sections, want 12", len(systemInstructionSectionOrder))
	}
}

func TestRenderSystemInstructionLevel(t *testing.T) {
	for _, level := range []Level{LevelOff, LevelEnvelope} {
		if got := RenderSystemInstruction(level, captureOptions); got != "" {
			t.Errorf("level %d rendered %d bytes, want empty", level, len(got))
		}
		if got := RenderTools(level); got != nil {
			t.Errorf("level %d rendered tools, want nil", level)
		}
	}
	rendered := RenderSystemInstruction(LevelSystemInstruction, captureOptions)
	want := []string{"identity", "guidelines", "communication_style", "user_information"}
	for _, name := range want {
		if !strings.Contains(rendered, "<"+name+">") {
			t.Errorf("level 2 missing section %s", name)
		}
	}
	for _, name := range []string{"artifacts", "conversation_transcript", "slash_commands", "messaging", "mcp_servers", "subagents", "skills"} {
		if strings.Contains(rendered, "<"+name+">") {
			t.Errorf("level 2 carries section %s", name)
		}
	}
	if !strings.HasPrefix(rendered, "<identity>\n") {
		t.Error("level 2 does not start with the identity section")
	}
}

func TestRenderSkipsWholeSectionsWithoutResources(t *testing.T) {
	rendered := RenderSystemInstruction(LevelFull, Options{
		CascadeID:  "cascade",
		AppDataDir: "/app",
		Resources:  resourcesPointer(NoResources()),
	})
	for _, name := range []string{"messaging", "mcp_servers", "subagents"} {
		if strings.Contains(rendered, "<"+name+">") {
			t.Errorf("section %s survived without its resource", name)
		}
	}
}

func TestRenderKeepsDescriptionWithoutList(t *testing.T) {
	rendered := RenderSystemInstruction(LevelFull, Options{
		CascadeID:  "cascade",
		AppDataDir: "/app",
		Resources:  resourcesPointer(NoResources()),
	})
	for _, pair := range []struct{ name, marker string }{
		{"slash_commands", slashCommandListMarker},
		{"skills", skillListMarker},
	} {
		full := corpusSectionBody(pair.name)
		body := sectionOf(t, rendered, pair.name)
		description := strings.TrimRight(full[:strings.Index(full, pair.marker)], "\n")
		if body != description {
			t.Errorf("section %s = %q, want the description alone %q", pair.name, body, description)
		}
		if strings.Contains(body, pair.marker) {
			t.Errorf("section %s kept its list marker", pair.name)
		}
		if strings.HasSuffix(body, "\n") {
			t.Errorf("section %s ends with a stray newline", pair.name)
		}
	}
}

func TestRenderUserInformation(t *testing.T) {
	rendered := RenderSystemInstruction(LevelSystemInstruction, Options{
		CascadeID:  "abc-123",
		AppDataDir: "/data/app",
	})
	body := sectionOf(t, rendered, "user_information")
	lines := strings.Split(body, "\n")
	want := []string{
		"The USER's OS version is linux.",
		"Active Workspaces:",
		"Command Working Directory: " + DefaultCommandWorkingDirectory,
		corpusUserInformationLine(filesSentencePrefix),
		"App Data Directory: /data/app",
		"Conversation ID: abc-123",
		"Artifact Directory Path: /data/app/brain/abc-123",
	}
	if len(lines) != len(want) {
		t.Fatalf("user information has %d lines, want %d: %q", len(lines), len(want), body)
	}
	for index, line := range lines {
		if line != want[index] {
			t.Errorf("line %d = %q, want %q", index, line, want[index])
		}
	}
	if strings.Contains(body, "\n- ") {
		t.Error("empty workspace list rendered an item")
	}
}

func TestRenderContentsEnvelope(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 47, 25, 0, time.FixedZone("CST", 8*3600))
	got := RenderContentsEnvelope("reply with the single word: ok", "Gemini 4 Neon (High)", now)
	want := "<USER_REQUEST>\nreply with the single word: ok\n</USER_REQUEST>\n" +
		"<ADDITIONAL_METADATA>\nThe current local time is: 2026-11-30T08:47:25+08:00.\n</ADDITIONAL_METADATA>\n" +
		"<USER_SETTINGS_CHANGE>\nThe user changed setting `Model Selection` from None to Gemini 4 Neon (High). No need to comment on this change if the user doesn't ask about it. If reporting what model you are, please use a human readable name instead of the exact string.\n</USER_SETTINGS_CHANGE>"
	if got != want {
		t.Fatalf("envelope =\n%s\nwant\n%s", got, want)
	}
}

// metadataLine returns the ADDITIONAL_METADATA line the envelope wrote the timestamp on.
func metadataLine(t *testing.T, envelope string) string {
	t.Helper()
	return sectionOf(t, envelope, "ADDITIONAL_METADATA")
}

// A UTC instant, which is what time.Now carries under the pod's TZ: UTC, must render in the
// configured +08:00 zone rather than as a trailing Z.
func TestEnvelopeRendersUTCInTheConfiguredZone(t *testing.T) {
	now := time.Date(2026, 11, 28, 18, 7, 18, 0, time.UTC)
	line := metadataLine(t, RenderContentsEnvelope("reply with the single word: pong", "Gemini 4 Neon (Medium)", now))
	want := "The current local time is: 2026-11-29T02:07:18+08:00."
	if line != want {
		t.Fatalf("metadata line = %q, want %q", line, want)
	}
}

// A process-local time is the same unspecified default as UTC: it is replaced by the
// configured zone, so the output does not depend on the pod's TZ.
func TestEnvelopeRendersLocalInTheConfiguredZone(t *testing.T) {
	now := time.Date(2026, 11, 28, 18, 7, 18, 0, time.UTC).In(time.Local)
	line := metadataLine(t, RenderContentsEnvelope("x", "Gemini 4 Neon (Medium)", now))
	want := "The current local time is: 2026-11-29T02:07:18+08:00."
	if line != want {
		t.Fatalf("metadata line = %q, want %q", line, want)
	}
}

// An explicit non-UTC, non-local zone the caller pinned is kept and rendered with its own
// offset: only an unspecified zone falls back to the configured one.
func TestEnvelopeKeepsExplicitZone(t *testing.T) {
	tokyo := time.FixedZone("JST", 9*3600)
	now := time.Date(2026, 11, 29, 10, 7, 18, 0, tokyo)
	line := metadataLine(t, RenderContentsEnvelope("x", "Gemini 4 Neon (Medium)", now))
	want := "The current local time is: 2026-11-29T10:07:18+09:00."
	if line != want {
		t.Fatalf("metadata line = %q, want %q", line, want)
	}
}

// The environment variable renames the fallback zone, so a UTC instant renders with the
// override's offset.
func TestEnvelopeTimeZoneEnvOverride(t *testing.T) {
	t.Setenv(EnvelopeTimeZoneEnv, "America/New_York")
	now := time.Date(2026, 11, 28, 18, 7, 18, 0, time.UTC)
	line := metadataLine(t, RenderContentsEnvelope("x", "Gemini 4 Neon (Medium)", now))
	want := "The current local time is: 2026-11-28T13:07:18-05:00."
	if line != want {
		t.Fatalf("metadata line with override = %q, want %q", line, want)
	}
}

// A name the zone database cannot resolve must not break the request: it falls back to the
// default +08:00 zone.
func TestEnvelopeTimeZoneUnknownNameFallsBack(t *testing.T) {
	t.Setenv(EnvelopeTimeZoneEnv, "Nowhere/Atlantis")
	now := time.Date(2026, 11, 28, 18, 7, 18, 0, time.UTC)
	line := metadataLine(t, RenderContentsEnvelope("x", "Gemini 4 Neon (Medium)", now))
	want := "The current local time is: 2026-11-29T02:07:18+08:00."
	if line != want {
		t.Fatalf("metadata line with unknown zone = %q, want %q", line, want)
	}
}

func sectionOf(t *testing.T, document, name string) string {
	t.Helper()
	open := "<" + name + ">\n"
	start := strings.Index(document, open)
	if start < 0 {
		t.Fatalf("section %s missing", name)
	}
	start += len(open)
	end := strings.Index(document[start:], "\n</"+name+">")
	if end < 0 {
		t.Fatalf("section %s unclosed", name)
	}
	return document[start : start+end]
}

func resourcesPointer(resources Resources) *Resources {
	return &resources
}
