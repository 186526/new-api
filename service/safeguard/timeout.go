package safeguard

import (
	"time"

	"github.com/QuantumNous/new-api/setting/safeguard_setting"
)

// timeoutFor answers the deadline of one judgement. An automatic judgement
// holds a relay request that is already waiting, so it uses AutoTimeout even
// when the manual Timeout is much longer.
func timeoutFor(policy safeguard_setting.Policy, auto bool) time.Duration {
	seconds := policy.Timeout
	if auto {
		seconds = policy.AutoTimeout
	}
	if seconds <= 0 {
		seconds = 5
	}
	return time.Duration(seconds) * time.Second
}
