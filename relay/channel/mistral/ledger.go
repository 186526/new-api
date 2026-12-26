package mistral

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

// mistralLedgerCooldown is how long a channel stays on the ledger it failed over
// to before its first choice is tried again. The upstream answers an exhausted
// allowance with a 402 that holds until that allowance is topped up or the plan
// resets, so the second ledger is kept without probing the first on every
// request; the window ends early enough that a top-up is noticed without a
// restart.
const mistralLedgerCooldown = 10 * time.Minute

// mistralLedgerState is the in-process record of one channel's auto ledger
// choice: the ledger it draws from now, and until when that choice holds.
type mistralLedgerState struct {
	Preferred dto.Ledger
	Until     time.Time
}

// mistralLedgerRegistry holds one mistralLedgerState per channel. The choice
// lives in the process rather than the database because it is re-derived from
// the upstream's answer per request; a restart starts every channel on its first
// choice again, which costs one refused request at worst.
type mistralLedgerRegistry struct {
	mu       sync.Mutex
	states   map[int]mistralLedgerState
	clock    func() time.Time
	cooldown time.Duration
}

// mistralLedgerStates is the process-wide registry the adaptor reads.
var mistralLedgerStates = &mistralLedgerRegistry{
	states:   make(map[int]mistralLedgerState),
	clock:    time.Now,
	cooldown: mistralLedgerCooldown,
}

// PassThroughRequest reports whether the body of this request reaches the
// upstream as the client wrote it, in which case the conversion does not run and
// the ledger never rewrites the client's metadata. Both switches do that: the
// global pass-through, and the per-channel one.
func PassThroughRequest(info *relaycommon.RelayInfo) bool {
	return model_setting.GetGlobalSettings().PassThroughRequestEnabled ||
		channelLedgerSettings(info).PassThroughBodyEnabled
}

var vibeRelease = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// A plan key identifies the account, not the client. Preserve the version
// declared by the caller. This is descriptive, not authentication.
func vibeClientVersion(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	agent := strings.TrimPrefix(c.Request.UserAgent(), "mistral-client-python/")
	version, ok := strings.CutPrefix(agent, constant.MistralVibeUserAgentPrefix)
	if !ok {
		return ""
	}
	if !vibeRelease.MatchString(version) {
		return ""
	}
	return version
}

func clientBodyLedger(c *gin.Context, info *relaycommon.RelayInfo) (bodyLedger, error) {
	ledger := requestBodyLedger(info)
	if ledger != bodyLedgerVibe || (!info.IsChannelTest && vibeClientVersion(c) != "") {
		return ledger, nil
	}
	if _, pinned := info.ChannelSetting.PinsLedger(); pinned {
		// A pinned channel must never spend the other allowance.
		return bodyLedgerUnchanged, types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayMistralVibeRequired)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return bodyLedgerAPI, nil
}

// GovernsBillingLedger reports whether the relay decides which allowance this
// request draws from. It is the one condition a ledger switch needs: a 402 can
// only be answered by asking again when the request body carries the ledger
// metadata the retry rewrites. A pass-through request and a channel saved with
// the older switch turned off both keep the client's own metadata, so asking
// again would resend the same body and get the same refusal.
func GovernsBillingLedger(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return requestBodyLedger(info) != bodyLedgerUnchanged && !info.IsChannelTest && vibeClientVersion(c) != ""
}

// requestBodyLedger is the ledger the request's metadata is written for. A
// request the relay does not govern keeps the client's own metadata: a
// pass-through request is forwarded as written, and a channel saved with the
// older switch turned off stays on the API allowance. Every other request is
// written for the ledger it draws from. The key is never read: both plan keys
// and API console keys carry the mstrl_ prefix, so only the channel's setting
// says which allowance the request is meant for.
func requestBodyLedger(info *relaycommon.RelayInfo) bodyLedger {
	if info == nil || info.ChannelMeta == nil {
		return bodyLedgerUnchanged
	}
	if PassThroughRequest(info) {
		return bodyLedgerUnchanged
	}
	// A channel saved before mistral_billing_ledger existed keeps the older
	// switch: turned off, it stays on the API allowance and its metadata is not
	// rewritten. An explicit auto value is the new setting and is written.
	if strings.TrimSpace(info.ChannelSetting.MistralBillingLedger) == "" && !info.ChannelSetting.UsesMistralVibeAttribution() {
		return bodyLedgerUnchanged
	}
	if LedgerDrawnFrom(info) == dto.LedgerVibe {
		return bodyLedgerVibe
	}
	return bodyLedgerAPI
}

// ForgetBillingLedger drops a channel's ledger window. The process state outlives
// a test, so a test that reads it clears the channel it uses first.
func ForgetBillingLedger(channelID int) {
	mistralLedgerStates.mu.Lock()
	defer mistralLedgerStates.mu.Unlock()
	delete(mistralLedgerStates.states, channelID)
}

// LedgerDrawnFrom is the ledger a request of this channel draws from. A channel
// pinned to one ledger answers it directly; an auto channel answers the ledger
// it failed over to while the window holds and its first choice otherwise. The
// choice is read per request: the upstream keeps its prompt cache across a
// ledger switch, so moving between the two does not cost a cache miss.
func LedgerDrawnFrom(info *relaycommon.RelayInfo) dto.Ledger {
	settings := channelLedgerSettings(info)
	if ledger, pinned := settings.PinsLedger(); pinned {
		return ledger
	}
	return mistralLedgerStates.preferred(channelIDOf(info))
}

// FailOverLedger records that the ledger the request drew from reported its
// allowance exhausted, and answers the other ledger to retry on. It reports
// false for a channel pinned to one ledger, for a failure on the second ledger,
// and for a channel already inside its window, so only the first failure writes
// the window and a second one cannot extend it. Nil and false mean the request
// keeps the ledger it used.
func FailOverLedger(info *relaycommon.RelayInfo) (dto.Ledger, bool) {
	if !channelLedgerSettings(info).IsMistralBillingLedgerAuto() {
		return "", false
	}
	return mistralLedgerStates.failOver(channelIDOf(info))
}

// preferred answers the ledger an auto channel draws from: its first choice
// unless the window holds after a failover. The first choice is the Vibe
// allowance, which is the one a plan spends first.
func (registry *mistralLedgerRegistry) preferred(channelID int) dto.Ledger {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if state, ok := registry.states[channelID]; ok && state.Until.After(registry.clock()) {
		return state.Preferred
	}
	return dto.LedgerVibe
}

// failOver writes the window and answers the second ledger. A channel already
// on the second ledger, or one whose window still holds, answers false.
func (registry *mistralLedgerRegistry) failOver(channelID int) (dto.Ledger, bool) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	now := registry.clock()
	if state, ok := registry.states[channelID]; ok && state.Until.After(now) {
		return "", false
	}
	registry.states[channelID] = mistralLedgerState{
		Preferred: dto.LedgerAPI,
		Until:     now.Add(registry.cooldown),
	}
	return dto.LedgerAPI, true
}

// channelLedgerSettings is the setting of the channel the request reached. A
// request without channel metadata has no ledger, and the older switch's
// default stands there.
func channelLedgerSettings(info *relaycommon.RelayInfo) dto.ChannelSettings {
	if info == nil || info.ChannelMeta == nil {
		return dto.ChannelSettings{}
	}
	return info.ChannelSetting
}

func channelIDOf(info *relaycommon.RelayInfo) int {
	if info == nil || info.ChannelMeta == nil {
		return 0
	}
	return info.ChannelId
}
