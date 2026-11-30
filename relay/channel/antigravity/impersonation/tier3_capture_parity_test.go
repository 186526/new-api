package impersonation

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// captureUserText, captureDisplayName and captureInstant are the three inputs the checked-in
// capture's envelope was built from. The capture is the agy 1.5.20 request that testdata carries;
// the timestamp it wrote was 2026-11-29T02:07:18+08:00, which is 2026-11-28T18:07:18Z.
const (
	captureUserText    = "reply with the single word: pong"
	captureDisplayName = "Gemini 4 Neon (Medium)"
)

// captureEnvelope is the capture's request.contents[0].parts[0].text, byte for byte. The
// checked-in testdata scrubbed this timestamp to `...Z`, so the expectation is taken from the
// real capture the finding is about: only the +08:00 offset distinguishes the two.
func captureEnvelope() string {
	return "<USER_REQUEST>\n" + captureUserText + "\n</USER_REQUEST>\n" +
		"<ADDITIONAL_METADATA>\n" +
		"The current local time is: 2026-11-29T02:07:18+08:00.\n" +
		"</ADDITIONAL_METADATA>\n" +
		"<USER_SETTINGS_CHANGE>\n" +
		"The user changed setting `Model Selection` from None to " + captureDisplayName + ". No need to comment on this change if the user doesn't ask about it. If reporting what model you are, please use a human readable name instead of the exact string.\n" +
		"</USER_SETTINGS_CHANGE>"
}

// The tier renders the capture's envelope byte for byte when handed the capture's instant as
// UTC, which is what time.Now() yields under the pod's TZ: UTC. This is the regression guard for
// the timezone fix: reverting the fixed-zone rendering makes the metadata line end in `Z` and
// this comparison fails.
func TestTier3RenderedEnvelopeMatchesTheCapture(t *testing.T) {
	instant := time.Date(2026, 11, 28, 18, 7, 18, 0, time.UTC)
	got := RenderContentsEnvelope(captureUserText, captureDisplayName, instant)
	if got != captureEnvelope() {
		index := firstDifference(got, captureEnvelope())
		t.Fatalf("envelope differs from the capture at byte %d:\ngot  %q\nwant %q",
			index, excerpt(got, index), excerpt(captureEnvelope(), index))
	}
}

// The same instant expressed in the capture's own +08:00 zone must render identically: an
// explicit zone is kept, and formatting it in place already carries the right offset.
func TestTier3RenderedEnvelopeMatchesTheCaptureInItsOwnZone(t *testing.T) {
	instant := time.Date(2026, 11, 29, 2, 7, 18, 0, time.FixedZone("CST", 8*60*60))
	if got := RenderContentsEnvelope(captureUserText, captureDisplayName, instant); got != captureEnvelope() {
		t.Fatalf("envelope rendered in the capture's own zone differs from the capture:\n%q", got)
	}
}

// captureOptionsForRealRequest names the request-derived values the real capture's system
// instruction carried, so the tier-3 renderer reproduces that document from its own inputs.
var captureOptionsForRealRequest = Options{
	CascadeID:               "101d3c98-8188-4dbe-aaf9-29f8f576a185",
	AppDataDir:              "/home/real186/.gemini/antigravity-cli",
	Workspaces:              []string{"/tmp/agy-cap"},
	OSVersion:               "linux",
	CommandWorkingDirectory: "/tmp/agy-cap",
}

// The tier-3 system instruction, rendered from the capture's own inputs, must equal the captured
// document with only the runtime fields normalised (home prefix, workspace, working directory,
// conversation id, artifact path). Everything else is compared byte for byte.
func TestTier3RenderedSystemInstructionMatchesTheCapture(t *testing.T) {
	captured := readCapturedEnvelope(t).Request.SystemInstruction.Parts[0].Text
	rendered := RenderSystemInstruction(LevelFull, captureOptionsForRealRequest)

	if got, want := normalizeUserInformation(rendered), normalizeUserInformation(captured); got != want {
		index := firstDifference(got, want)
		t.Fatalf("rendered instruction differs from the capture at byte %d:\ngot  %q\nwant %q",
			index, excerpt(got, index), excerpt(want, index))
	}
}

// The tier-3 tools, rendered from the embedded corpus, must equal the capture's tool document.
// Both sides are decoded so the comparison is over the declarations, not the wire separators.
func TestTier3RenderedToolsMatchTheCapture(t *testing.T) {
	captured := readCapturedEnvelope(t)
	var want, got any
	if err := json.Unmarshal(captured.Request.Tools, &want); err != nil {
		t.Fatalf("unmarshal captured tools: %v", err)
	}
	if err := json.Unmarshal(RenderTools(LevelFull), &got); err != nil {
		t.Fatalf("unmarshal rendered tools: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatal("tier-3 rendered tools differ from the capture")
	}
}
