package service

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// fetchConfig lives on a different host from the :fetchAvailableModels family:
// the CLI GETs https://aicode.googleapis.com/v1alpha:fetchConfig while every
// model call goes to daily-cloudcode-pa.googleapis.com. The channel base URL
// names the latter, so the fetchConfig host is derived from it.
var antigravityFetchConfigHosts = map[string]string{
	"daily-cloudcode-pa.googleapis.com":            "aicode.googleapis.com",
	"autopush-cloudcode-pa.sandbox.googleapis.com": "autopush-aicode.sandbox.googleapis.com",
}

// antigravityFetchConfigURL derives the fetchConfig endpoint from a channel base
// URL. An unrecognised base is kept, so a mirror that serves both paths works.
func antigravityFetchConfigURL(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	for upstream, fetchHost := range antigravityFetchConfigHosts {
		if strings.Contains(trimmed, upstream) {
			trimmed = strings.Replace(trimmed, upstream, fetchHost, 1)
			break
		}
	}
	return trimmed + "/v1alpha:fetchConfig"
}

// fetchAntigravityFetchConfigEntries reads the enum and display name of every
// experience fetchConfig publishes, keyed by the experience name.
//
// The experience name is the key because one upstream model id serves several
// experiences with different enums: the capture lists gemini-3.8-flash as
// high/medium/low/tiered with M318/M319/M320/M322, and gemini-3.5-flash-lite six
// times with six different enums.
//
// Any failure returns nil. fetchConfig is the fallback of :fetchAvailableModels;
// a request must keep working when this endpoint is unreachable, unparsable or
// returns a partial document, and the caller simply leaves the key out.
func fetchAntigravityFetchConfigEntries(ctx context.Context, client *http.Client, credential *AntigravityCredential) map[string]AntigravityModelEntry {
	if client == nil || credential == nil {
		return nil
	}
	body, status, err := antigravityGet(ctx, client, antigravityFetchConfigURL(credential.BaseURL), credential.AccessToken)
	if err != nil || status < 200 || status >= 300 {
		return nil
	}
	return parseAntigravityFetchConfig(body)
}

// antigravityGet issues one authenticated GET. The response is bounded because
// fetchConfig is 136 KB on the wire but the relaying process must not trust that.
func antigravityGet(ctx context.Context, client *http.Client, url, accessToken string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", currentAntigravityUserAgent())
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// antigravityFetchConfigPayload is the part of the fetchConfig response the
// relay reads: every experience carries its enum under surfaceConfig, one level
// below the top-level array.
//
// agySurfaceConfig is deliberately not decoded. The mission names it, so the
// reason for leaving it out: it is a reverse index over the same experience
// names (8 surfaces, each {"experienceNames": [...]}) and carries no enum and no
// display name of its own, so keying by it produces exactly the keys
// availableExperiences already gives. It also cannot serve as an availability
// filter: agentExperiences lists the disabled gemini-4-carbon-disabled,
// audioTranscriptionExperiences names models/proactive-observer-v10, which
// availableExperiences does not contain, and five real experiences
// (gemini-3.1-flash-lite, gemini-2.5-flash, gemini-2.5-flash-lite, gemini-3-flash,
// gemini-2.5-flash-thinking) appear in no surface list at all.
type antigravityFetchConfigPayload struct {
	AvailableExperiences []antigravityFetchConfigExperience `json:"availableExperiences"`
}

type antigravityFetchConfigExperience struct {
	Name          string                        `json:"name"`
	Model         antigravityFetchConfigModel   `json:"model"`
	SurfaceConfig antigravityFetchConfigSurface `json:"surfaceConfig"`
}

type antigravityFetchConfigModel struct {
	DisplayName      string `json:"displayName"`
	DisplayNameSnake string `json:"display_name"`
}

type antigravityFetchConfigSurface struct {
	ClientModelEnumName      string `json:"clientModelEnumName"`
	ClientModelEnumNameSnake string `json:"client_model_enum_name"`
	Disabled                 *bool  `json:"disabled"`
}

// parseAntigravityFetchConfig builds the experience-name keyed table.
//
// An entry with neither an enum nor a display name is dropped, so a malformed
// response yields no keys rather than empty ones. An experience the upstream
// marks surfaceConfig.disabled is dropped too: the capture lists
// gemini-4-carbon-disabled under agentExperiences, and the same rule already
// drops disabled records in fetchAvailableModels.
func parseAntigravityFetchConfig(body []byte) map[string]AntigravityModelEntry {
	if len(body) == 0 {
		return nil
	}
	var payload antigravityFetchConfigPayload
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil
	}
	entries := make(map[string]AntigravityModelEntry, len(payload.AvailableExperiences))
	for _, experience := range payload.AvailableExperiences {
		name := strings.TrimSpace(experience.Name)
		if name == "" || experience.SurfaceConfig.disabled() {
			continue
		}
		entry := AntigravityModelEntry{
			Enum: firstNonEmpty(experience.SurfaceConfig.ClientModelEnumName,
				experience.SurfaceConfig.ClientModelEnumNameSnake),
			DisplayName: firstNonEmpty(experience.Model.DisplayName,
				experience.Model.DisplayNameSnake),
		}
		if entry.empty() {
			continue
		}
		entries[name] = entry
	}
	if len(entries) == 0 {
		return nil
	}
	return entries
}

func (surface antigravityFetchConfigSurface) disabled() bool {
	return surface.Disabled != nil && *surface.Disabled
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
