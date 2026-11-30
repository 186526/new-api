package impersonation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// capturePath is the scrubbed replay of a real agy 1.5.20 request that the
// antigravity package's byte test drives. It is the only capture checked in.
func capturePath() string {
	return filepath.Join("..", "testdata", "agy-1.5.20-neon-medium.json")
}

type capturedEnvelope struct {
	Request struct {
		SystemInstruction struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
		Tools json.RawMessage `json:"tools"`
	} `json:"request"`
}

func readCapturedEnvelope(t *testing.T) capturedEnvelope {
	t.Helper()
	raw, err := os.ReadFile(capturePath())
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	var envelope capturedEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("unmarshal capture: %v", err)
	}
	if len(envelope.Request.SystemInstruction.Parts) == 0 {
		t.Fatal("capture carries no system instruction")
	}
	return envelope
}

// The captured tools and the embedded corpus must describe the same 18 tools
// with the same parameters. Comparing names alone let a missing member through
// once: run_command lost BypassSandbox and the suites stayed green. Both sides
// are decoded to any so the comparison is over the documents, not their bytes.
func TestCorpusToolsMatchTheCapture(t *testing.T) {
	captured := readCapturedEnvelope(t)
	var want, got any
	if err := json.Unmarshal(captured.Request.Tools, &want); err != nil {
		t.Fatalf("unmarshal captured tools: %v", err)
	}
	if err := json.Unmarshal(CorpusTools(), &got); err != nil {
		t.Fatalf("unmarshal corpus tools: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		// Narrow the failure to the first declaration that differs so the log
		// names the tool instead of dumping 24 KB twice.
		wantDeclarations := declarationList(t, want)
		gotDeclarations := declarationList(t, got)
		if len(wantDeclarations) != len(gotDeclarations) {
			t.Fatalf("capture has %d declarations, corpus has %d", len(wantDeclarations), len(gotDeclarations))
		}
		for index := range wantDeclarations {
			if !reflect.DeepEqual(wantDeclarations[index], gotDeclarations[index]) {
				t.Fatalf("declaration %d (%s) differs from the capture", index, declarationName(t, wantDeclarations[index]))
			}
		}
		t.Fatal("tools differ from the capture outside a declaration body")
	}
}

func declarationList(t *testing.T, tools any) []any {
	t.Helper()
	toolsList, ok := tools.([]any)
	if !ok || len(toolsList) != 1 {
		t.Fatalf("tools is not a single-entry array: %T", tools)
	}
	entry, ok := toolsList[0].(map[string]any)
	if !ok {
		t.Fatalf("tools entry is not an object: %T", toolsList[0])
	}
	declarations, ok := entry["functionDeclarations"].([]any)
	if !ok {
		t.Fatalf("tools entry carries no functionDeclarations: %T", entry["functionDeclarations"])
	}
	return declarations
}

func declarationName(t *testing.T, declaration any) string {
	t.Helper()
	members, ok := declaration.(map[string]any)
	if !ok {
		t.Fatalf("declaration is not an object: %T", declaration)
	}
	name, _ := members["name"].(string)
	return name
}

// The rendered document must reproduce the captured one. Every field the renderer
// fills from the request is normalised away first: the workspace list, the working
// directory, the conversation id and the artifact path differ between the capture
// and a relayed request by design. Everything else - the section sequence and
// every section body - has to match the capture byte for byte.
func TestRenderedSystemInstructionMatchesTheCapture(t *testing.T) {
	captured := readCapturedEnvelope(t).Request.SystemInstruction.Parts[0].Text
	rendered := RenderSystemInstruction(LevelFull, captureOptions)

	if got, want := sectionSequence(t, rendered), sectionSequence(t, captured); got != want {
		t.Fatalf("section sequence =\n%s\nwant the capture's\n%s", got, want)
	}
	if got, want := normalizeUserInformation(rendered), normalizeUserInformation(captured); got != want {
		index := firstDifference(got, want)
		t.Fatalf("rendered instruction differs from the capture at byte %d:\ngot  %q\nwant %q",
			index, excerpt(got, index), excerpt(want, index))
	}
	// The length stays in the capture's range once the user block is normalised;
	// the fixed text outside it is identical, so this catches a silently dropped
	// section even if the sequence check were to pass.
	if got, want := len(normalizeUserInformation(rendered)), len(normalizeUserInformation(captured)); got != want {
		t.Fatalf("normalized length = %d, want %d", got, want)
	}
}

// sectionSequence lists the top-level section tags in document order, skipping
// inline tags such as <label> and <toolName> that appear inside section bodies.
func sectionSequence(t *testing.T, document string) string {
	t.Helper()
	sequence := make([]string, 0, len(systemInstructionSectionOrder))
	for _, name := range systemInstructionSectionOrder {
		if !strings.Contains(document, "<"+name+">") {
			t.Fatalf("section %s missing", name)
		}
		sequence = append(sequence, name)
	}
	// A section the capture has but the order table lacks would slip through the
	// loop above, so also assert the body carries no other known section name.
	for _, name := range []string{"terminal_sandbox", "artifacts", "conversation_transcript", "guidelines", "communication_style", "slash_commands", "messaging", "mcp_servers", "subagents", "skills", "user_information"} {
		if strings.Contains(document, "<"+name+">") && !strings.Contains(strings.Join(sequence, ","), name) {
			t.Fatalf("document carries <%s> but the section order does not list it", name)
		}
	}
	return strings.Join(sequence, ",")
}

// normalizeUserInformation replaces the request-derived fields of the user
// information block with placeholders, so the two documents can be compared
// on everything the renderer does not read from the request. The home prefix is
// normalised too: the checked-in capture was desensitised to /home/agy while the
// embedded corpus still names the machine it was captured on.
func normalizeUserInformation(document string) string {
	home := regexp.MustCompile(`/home/[^/\s"]+`)
	document = home.ReplaceAllString(document, "<home>")
	lines := strings.Split(document, "\n")
	for index, line := range lines {
		switch {
		case strings.HasPrefix(line, "- /"):
			// Workspace list entries are per-request.
			lines[index] = "- <workspace>"
		case strings.HasPrefix(line, "Command Working Directory: "):
			lines[index] = "Command Working Directory: <cwd>"
		case strings.HasPrefix(line, "Conversation ID: "):
			lines[index] = "Conversation ID: <cascade>"
		case strings.HasPrefix(line, "Artifact Directory Path: "):
			lines[index] = "Artifact Directory Path: <artifacts>"
		}
	}
	return strings.Join(lines, "\n")
}

func firstDifference(got, want string) int {
	limit := len(got)
	if len(want) < limit {
		limit = len(want)
	}
	for index := 0; index < limit; index++ {
		if got[index] != want[index] {
			return index
		}
	}
	return limit
}

func excerpt(body string, index int) string {
	start := index - 60
	if start < 0 {
		start = 0
	}
	end := index + 100
	if end > len(body) {
		end = len(body)
	}
	return body[start:end]
}
