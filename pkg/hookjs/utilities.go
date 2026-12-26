package hookjs

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Host utilities. The host answers them so a script needs no crypto library;
// a user script sees only the hash and base64 functions.

const (
	utilityInputLimit = 64 << 10
	utilityUDPLimit   = 256
)

// sha256Hex answers the lowercase hex digest of text.
func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// hmacSHA256Hex answers the lowercase hex HMAC of text under key.
func hmacSHA256Hex(key, text string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(text))
	return hex.EncodeToString(mac.Sum(nil))
}

func base64Encode(text string) string {
	return base64.StdEncoding.EncodeToString([]byte(text))
}

func base64Decode(text string) (string, bool) {
	decoded, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(text)
		if err != nil {
			return "", false
		}
	}
	return string(decoded), true
}

func uuidV4() string {
	var bytes [16]byte
	_, _ = rand.Read(bytes[:])
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}

// hostUtility answers one utility call. It is exposed to a script as
// globalThis.__newapiUtil(name, argument, secondArgument).
type hostUtility struct {
	Allowed bool
	// scriptKey namespaces the key/value store per script. The factory fills it
	// in once the runtime knows which script key it serves.
	scriptKey string
}

func (u hostUtility) call(name string, first string, second string) (string, bool) {
	if !u.Allowed && (name == "hmac_sha256" || name == "uuid" || strings.HasPrefix(name, "kv_")) {
		return "", false
	}
	if len(first) > utilityInputLimit || len(second) > utilityInputLimit {
		return "", false
	}
	switch name {
	case "sha256":
		return sha256Hex(first), true
	case "hmac_sha256":
		return hmacSHA256Hex(second, first), true
	case "base64_encode":
		return base64Encode(first), true
	case "base64_decode":
		return base64Decode(first)
	case "uuid":
		return uuidV4(), true
	case "kv_get":
		return u.kvGet(first)
	case "kv_set":
		return u.kvSet(first, second)
	case "kv_delete":
		return strconv.FormatBool(processHookKV.Delete(u.scriptKey, first)), true
	default:
		return "", false
	}
}

func (u hostUtility) kvGet(key string) (string, bool) {
	value, found := processHookKV.Get(u.scriptKey, key)
	answer, err := json.Marshal(map[string]any{"found": found, "value": value})
	return string(answer), err == nil
}

// kvSet reads {key, value, ttl_ms}; a missing or zero ttl_ms asks for the
// store's maximum, which hookKVStore.Set applies.
func (u hostUtility) kvSet(key string, payload string) (string, bool) {
	var request struct {
		Value string `json:"value"`
		TTLMs int64  `json:"ttl_ms"`
	}
	if json.Unmarshal([]byte(payload), &request) != nil {
		return "false", true
	}
	stored := processHookKV.Set(u.scriptKey, key, request.Value, time.Duration(request.TTLMs)*time.Millisecond)
	return strconv.FormatBool(stored), true
}

// hookKVStore is the administrator-only bounded key-value store. It lives in
// the process, never synchronises between replicas and empties on restart,
// which the documentation states.
type hookKVStore struct {
	mu      sync.Mutex
	entries map[string]hookKVEntry
	order   []string
}

type hookKVEntry struct {
	value     string
	expiresAt time.Time
}

var processHookKV = &hookKVStore{entries: map[string]hookKVEntry{}}

func hookKVKey(scriptKey, key string) (string, bool) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > HookKVKeyLengthLimit {
		return "", false
	}
	return scriptKey + HookKVNamespaceSeparator + key, true
}

// Get answers a live value.
func (s *hookKVStore) Get(scriptKey, key string) (string, bool) {
	combined, ok := hookKVKey(scriptKey, key)
	if !ok {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, found := s.entries[combined]
	if !found {
		return "", false
	}
	if !entry.expiresAt.IsZero() && time.Now().After(entry.expiresAt) {
		delete(s.entries, combined)
		s.order = removeString(s.order, combined)
		return "", false
	}
	return entry.value, true
}

// Set, clamped to HookKVTTLLimit. The store keeps at
// most HookKVKeyLimit keys, dropping the oldest first.
func (s *hookKVStore) Set(scriptKey, key, value string, ttl time.Duration) bool {
	combined, ok := hookKVKey(scriptKey, key)
	if !ok || len(value) > HookKVValueLimit {
		return false
	}
	if ttl <= 0 || ttl > HookKVTTLLimit {
		ttl = HookKVTTLLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.entries[combined]; !exists {
		if len(s.entries) >= HookKVKeyLimit {
			for len(s.entries) >= HookKVKeyLimit && len(s.order) > 0 {
				oldest := s.order[0]
				s.order = s.order[1:]
				delete(s.entries, oldest)
			}
		}
		s.order = append(s.order, combined)
	}
	s.entries[combined] = hookKVEntry{value: value, expiresAt: time.Now().Add(ttl)}
	return true
}

// Delete removes one key, answering whether it existed.
func (s *hookKVStore) Delete(scriptKey, key string) bool {
	combined, ok := hookKVKey(scriptKey, key)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.entries[combined]; !found {
		return false
	}
	delete(s.entries, combined)
	s.order = removeString(s.order, combined)
	return true
}

// Len answers the stored key count, for tests.
func (s *hookKVStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func removeString(values []string, target string) []string {
	kept := values[:0]
	for _, value := range values {
		if value != target {
			kept = append(kept, value)
		}
	}
	return kept
}
