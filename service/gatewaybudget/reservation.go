// Package gatewaybudget accounts for live holds and settled spend in quota units.
package gatewaybudget

import (
	"context"
	"errors"
	"time"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
)

type Limits struct {
	Round, Session int
	Rolling        *Windows `json:",omitempty"`
}

type Scope struct {
	Session, Round, Request string
	Limits                  Limits
}

var (
	ErrLimit       = errors.New("gateway budget exceeded")
	ErrConflict    = errors.New("gateway budget request already owned or completed")
	ErrUnavailable = errors.New("gateway budget unavailable")
)

// The round and session keys share a slot. Rolling scopes require the standalone
// primary Redis shared by all regions. The session total has no time-based
// reset. Only completed rounds age out of the request replay index. An owner
// distinguishes a transport retry from a second worker trying to debit the
// wallet for the same request.
var update = redis.NewScript(`
local request, owner, action = 'call:'..ARGV[1], ARGV[2], ARGV[3]
local amount, roundCap, sessionCap = tonumber(ARGV[4]), tonumber(ARGV[5]), tonumber(ARGV[6])
local state = redis.call('HMGET', KEYS[1], 'total', 'live', request, request..':owner', 'tracked', 'roundCap', 'sessionCap')
local total, live, prior = tonumber(state[1] or 0), tonumber(state[2] or 0), tonumber(state[3] or 0)
local function tighter(configured, stored)
  local old = tonumber(stored or 0)
  if configured == 0 then return old end
  if old == 0 then return configured end
  return math.min(configured, old)
end
roundCap = tighter(roundCap, state[6])
sessionCap = tighter(sessionCap, state[7])
if state[4] and state[4] ~= owner then return -2 end
if action == 'extend' and not state[4] then return -2 end
if prior < 0 then
  if action == 'finish' and -prior-1 == amount then return amount end
  return -2
end
if action == 'verify' then
  if not state[4] or prior < amount or total < prior then return -2 end
  if state[5] and tonumber(redis.call('GET', KEYS[2]) or -1) < total then return -2 end
  amount = prior
elseif action == 'finish' then
  if not state[4] or amount > prior then return -2 end
  live = live - 1
else
  if not state[4] then live = live + 1 end
  amount = math.max(amount, prior)
end
local delta = amount - prior
local session = tonumber(redis.call('GET', KEYS[2]) or 0)
local sessionDelta = delta
if not state[5] then sessionDelta = delta + total end
if total < prior or (state[5] and session < total) then return -2 end
if action ~= 'finish' and action ~= 'verify' and ((roundCap > 0 and total + delta > roundCap)
    or (sessionCap > 0 and session + sessionDelta > sessionCap)) then return -1 end
` + rollingScript + `
if action == 'verify' then return prior end
if state[5] or sessionCap > 0 then
  redis.call('INCRBY', KEYS[2], sessionDelta)
  redis.call('HSET', KEYS[1], 'tracked', 1)
end
local stored = amount
if action == 'finish' then stored = -amount-1 end
redis.call('HSET', KEYS[1], 'total', total+delta, 'live', live, request, stored, request..':owner', owner, 'roundCap', roundCap, 'sessionCap', sessionCap)
if live == 0 then redis.call('EXPIRE', KEYS[1], 86400) else redis.call('PERSIST', KEYS[1]) end
return amount
`)

type Reservation struct {
	client *redis.Client
	scope  Scope
	owner  string
}

func Resume(client *redis.Client, scope Scope, owner string) *Reservation {
	return &Reservation{client: client, scope: scope, owner: owner}
}

func New(client *redis.Client, scope Scope) *Reservation {
	return &Reservation{client: client, scope: scope, owner: common.GetUUID()}
}

func (r *Reservation) Reserve(ctx context.Context, amount int) (int, error) {
	return r.apply(ctx, "reserve", amount)
}

// Extend cannot recreate a lost round or claim another owner's hold.
func (r *Reservation) Extend(ctx context.Context, amount int) (int, error) {
	return r.apply(ctx, "extend", amount)
}

// Restrict includes a concrete auto-group selected after the first attempt.
func (r *Reservation) Restrict(limits Limits) {
	r.scope.Limits = r.scope.Limits.Intersect(limits)
}

func (l Limits) Intersect(other Limits) Limits {
	if other.Round > 0 && (l.Round == 0 || other.Round < l.Round) {
		l.Round = other.Round
	}
	if other.Session > 0 && (l.Session == 0 || other.Session < l.Session) {
		l.Session = other.Session
	}
	if other.Rolling != nil {
		for _, window := range *other.Rolling {
			l = l.WithWindow(window)
		}
	}
	return l
}

// Finish releases only unused quota, even after the client has disconnected.
func (r *Reservation) Finish(actual int) error {
	_, err := r.apply(context.Background(), "finish", actual)
	return err
}

// Reconcile repeats only the idempotent Redis operation. The caller has
// already decided the monetary outcome and must never repeat that debit.
func (r *Reservation) Reconcile(actual int) error {
	return r.retry("finish", actual, 7*time.Second)
}

// Verify never recreates a lost reservation. A worker must still own the
// hold before debiting the wallet beyond its original precharge.
func (r *Reservation) Verify(actual int) error {
	return r.retry("verify", actual, 4*time.Second)
}

func (r *Reservation) retry(action string, actual int, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for delay := 25 * time.Millisecond; ; delay = min(2*delay, time.Second) {
		_, err := r.apply(ctx, action, actual)
		if !errors.Is(err, ErrUnavailable) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
	}
}

func (r *Reservation) apply(parent context.Context, action string, amount int) (int, error) {
	s := r.scope
	if r.client == nil || s.Limits.Session > 0 && s.Session == "" || s.Round == "" || s.Request == "" ||
		amount < 0 || amount > common.MaxQuota || s.Limits.Round < 0 || s.Limits.Session < 0 {
		return 0, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	slot := s.Session
	if slot == "" {
		slot = "round:" + s.Round
	}
	base := "gateway:budget:v1:{" + slot + "}"
	keys := []string{base + ":round:" + s.Round, base + ":spent"}
	args := []any{s.Request, r.owner, action, amount, s.Limits.Round, s.Limits.Session}
	if s.Limits.Rolling != nil {
		for _, window := range *s.Limits.Rolling {
			name := window.key()
			keys = append(keys, name, name+":events")
			args = append(args, window.Seconds, window.Quota)
		}
	}
	result, err := update.Run(ctx, r.client, keys, args...).Int()
	if err != nil {
		return 0, ErrUnavailable
	}
	switch result {
	case -1:
		return 0, ErrLimit
	case -2:
		return 0, ErrConflict
	default:
		if result < 0 {
			return 0, ErrUnavailable
		}
		return result, nil
	}
}
