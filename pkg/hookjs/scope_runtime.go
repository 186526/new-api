package hookjs

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/186526/new-api/common"
)

// newScriptRuntimeForScope builds one runtime whose name and limits match the
// scope that owns the script. A user script runs in the smaller user runtime
// under a short call budget; an administrator script keeps the defaults.
func newScriptRuntimeForScope(ctx context.Context, source string, name string, field HookField, level ScopeLevel, compileOnly bool) (*Runtime, error) {
	config := newRuntimeConfig()
	if level == ScopeUser {
		config = Config{Timeout: UserTimeout, PoolSize: UserPoolSize, IdleTimeout: UserIdleTimeout}
	}
	limits, ok := ctx.Value(limitsKey{}).(Limits)
	if !ok {
		limits = activeLimits()
	}
	timeout, memory := limits.AdminTimeout, limits.AdminMemory
	if level == ScopeUser {
		timeout, memory = limits.UserTimeout, limits.UserMemory
	}
	if timeout > 0 {
		config.Timeout = time.Duration(timeout) * time.Millisecond
	}
	config.inputLimit, config.actions, config.memory = limits.Input, limits.Actions, memory
	runtime, err := newRuntimeAt(ctx, source, config, level, compileOnly)
	if err != nil {
		return nil, err
	}
	if compileOnly {
		if checker, ok := runtime.factory.(scriptCompiler); ok {
			if err := checker.checkScript(ctx, runtime.source); err != nil {
				_ = runtime.Close(ctx)
				return nil, err
			}
		}
	}
	if named, ok := runtime.factory.(scriptNamer); ok {
		runtime.factory = named.withScriptName(name)
	}
	return runtime, nil
}

// newRuntimeAt answers newRuntime with the payload of level's memory ceiling.
func newRuntimeAt(ctx context.Context, source string, config Config, level ScopeLevel, compileOnly bool) (*Runtime, error) {
	if strings.TrimSpace(source) == "" {
		return nil, errors.New("hookjs source is empty")
	}
	if level == ScopeUser && len(source) > UserScriptSourceLimit {
		return nil, fmt.Errorf("hookjs user script exceeds %d bytes", UserScriptSourceLimit)
	}
	normalized, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}
	bundle, err := loadRuntimeBundleAt(ctx, level)
	if err != nil {
		return nil, err
	}
	factory, err := bundle.factory(ctx)
	if err != nil {
		return nil, err
	}
	if normalized.memory != 0 {
		if limited, ok := factory.(interface {
			memoryFactory(context.Context, int) (runnerFactory, error)
		}); ok {
			factory, err = limited.memoryFactory(ctx, normalized.memory)
			if err != nil {
				return nil, err
			}
		}
	}
	if compileOnly {
		if asCompileOnly, ok := factory.(interface {
			withCompileOnly(bool) runnerFactory
		}); ok {
			factory = asCompileOnly.withCompileOnly(true)
		}
	}
	compiled, err := transformSource(source)
	if err != nil {
		return nil, err
	}
	return newRuntimeWithFactory(compiled, normalized, factory), nil
}

var (
	userBundle   *runtimeBundle
	userBundleMu sync.Mutex
)

func loadRuntimeBundleAt(ctx context.Context, level ScopeLevel) (*runtimeBundle, error) {
	if level != ScopeUser {
		return loadRuntimeBundle(ctx)
	}
	userBundleMu.Lock()
	defer userBundleMu.Unlock()
	if userBundle != nil {
		return userBundle, nil
	}
	bundle, err := bundledRuntimeAt(ctx, ScopeUser)
	if err != nil {
		if errors.Is(err, ErrRuntimeNotBundled) {
			return nil, ErrRuntimeNotBundled
		}
		return nil, fmt.Errorf("load hookjs user runtime: %w", err)
	}
	userBundle = bundle
	return userBundle, nil
}

// RunObserveScope offers a stream's terminal event to the script at scope. A
// user observation runs fail-open and its answer is returned so the caller can
// log it without touching the administrator's tags.
func RunObserveScope(ctx context.Context, scope Scope, input ObserveInput) (ObserveResult, bool) {
	if scope.IsUser() {
		input.ScopeLevel = ScopeUser
	}
	runtime, release, ok := acquireScope(ctx, scope)
	if !ok {
		return ObserveResult{}, false
	}
	defer release()
	result, err := runtime.Observe(ctx, input)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return ObserveResult{}, false
	}
	if err != nil {
		common.SysLog(fmt.Sprintf("hookjs stream observation %s failed: %s", scope.String(), err.Error()))
		return ObserveResult{}, false
	}
	return result, true
}

// RunRequestScope executes a request Hook at scope and answers the name of the
// runtime that ran. A user scope never falls back to another script; an
// administrator scope keeps the model and empty-key fallback.
func RunRequestScope(ctx context.Context, scope Scope, input RequestHookInput) (RequestHookResult, bool) {
	if scope.IsUser() {
		input.ScopeLevel = ScopeUser
	}
	runtime, release, ok := acquireScope(ctx, scope)
	if !ok {
		return RequestHookResult{}, false
	}
	defer release()
	result, err := runtime.Request(ctx, cloneRequestHookInput(input))
	if errors.Is(err, ErrRuntimeNotBundled) || errors.Is(err, ErrUserLimit) {
		return RequestHookResult{}, false
	}
	if err != nil {
		common.SysLog(fmt.Sprintf("hookjs request hook %s failed: %s", scope.String(), err.Error()))
		return RequestHookResult{}, false
	}
	return result, true
}

// RunResponseScope executes a response Hook at scope.
func RunResponseScope(ctx context.Context, scope Scope, input ResponseHookInput) (ResponseHookResult, bool) {
	ctx, cancel := context.WithTimeout(ctx, ScopeTimeout(scope))
	defer cancel()
	if scope.IsUser() {
		input.ScopeLevel = ScopeUser
	}
	runtime, release, ok := acquireScope(ctx, scope)
	if !ok {
		return ResponseHookResult{}, false
	}
	defer release()
	result, err := runtime.Response(ctx, cloneResponseHookInput(input))
	if errors.Is(err, ErrRuntimeNotBundled) {
		return ResponseHookResult{}, false
	}
	if err != nil {
		common.SysLog(fmt.Sprintf("hookjs response hook %s failed: %s", scope.String(), err.Error()))
		return ResponseHookResult{}, false
	}
	return result, true
}

// RunRedactScope offers the request strings to the redaction Hook. Redaction
// never falls back: the token named this script, so a missing one answers
// false and the caller blocks the request.
func RunRedactScope(ctx context.Context, scope Scope, input RedactHookInput) ([]RedactMatch, bool) {
	runtime, release, ok := acquireScope(ctx, scope)
	if !ok {
		return nil, false
	}
	defer release()
	result, err := runtime.Redact(ctx, input)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return nil, false
	}
	if err != nil {
		common.SysLog(fmt.Sprintf("hookjs redaction hook %s failed: %s", scope.String(), err.Error()))
		return nil, false
	}
	return result, true
}

// RunUpstreamRequest offers the request about to be sent to the script bound
// to channelId, then to the global fallback of the mode.
func RunUpstreamRequest(ctx context.Context, channelId int, input UpstreamRequestInput) (UpstreamRequestResult, bool) {
	runtime := ChannelUpstreamScript(channelId, ModeUpstreamRequest)
	if runtime == nil {
		runtime = GlobalUpstreamScript(ModeUpstreamRequest)
	}
	if runtime == nil {
		return UpstreamRequestResult{}, false
	}
	result, err := runtime.UpstreamRequest(ctx, input)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return UpstreamRequestResult{}, false
	}
	if err != nil {
		common.SysLog(fmt.Sprintf("hookjs upstream request hook for channel %d failed: %s", channelId, err.Error()))
		return UpstreamRequestResult{}, false
	}
	return result, true
}

// RunUpstreamError offers a failed attempt to the script bound to channelId,
// then to the global fallback of the mode.
func RunUpstreamError(ctx context.Context, channelId int, input UpstreamErrorInput) (UpstreamErrorResult, bool) {
	runtime := ChannelUpstreamScript(channelId, ModeUpstreamError)
	if runtime == nil {
		runtime = GlobalUpstreamScript(ModeUpstreamError)
	}
	if runtime == nil {
		return UpstreamErrorResult{}, false
	}
	result, err := runtime.UpstreamError(ctx, input)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return UpstreamErrorResult{}, false
	}
	if err != nil {
		common.SysLog(fmt.Sprintf("hookjs upstream error hook for channel %d failed: %s", channelId, err.Error()))
		return UpstreamErrorResult{}, false
	}
	return result, true
}

// acquireScope answers the runtime of scope and the release a user call must
// run before it returns. A user call holds one of the process's user slots
// until the context ends or a slot frees; an administrator call needs none.
func acquireScope(ctx context.Context, scope Scope) (*Runtime, func(), bool) {
	if !scope.IsUser() {
		runtime := runtimeForScope(scope)
		if runtime == nil {
			return nil, func() {}, false
		}
		return runtime, func() {}, true
	}
	registry := ProcessUserRegistry()
	if err := registry.Acquire(ctx); err != nil {
		return nil, func() {}, false
	}
	runtime := runtimeForScope(scope)
	if runtime == nil {
		registry.Release()
		return nil, func() {}, false
	}
	return runtime, registry.Release, true
}

// runtimeForScope answers the runtime of scope. A user scope is resolved by the
// active user registry; an administrator scope keeps the exact key, model and
// empty-key fallback RunRequest used.
func runtimeForScope(scope Scope) *Runtime {
	if scope.IsUser() {
		return userRuntimeFor(scope.Key)
	}
	return runtimeForKey(scope.Key)
}

// UserRegistry tracks the compiled user scripts alive in this process. It is a
// bounded LRU: evicting a script closes its idle instance, so a process with
// many users never holds more than UserActiveScriptLimit runtimes.
type UserRegistry struct {
	mu       sync.Mutex
	limit    int
	entries  map[int]*userEntry
	order    []int
	calls    chan struct{}
	bumpedAt time.Time
}

type userEntry struct {
	runtime    *Runtime
	sourcesKey string
	lastUsed   time.Time
}

var (
	processUserRegistry     = newUserRegistry(UserActiveScriptLimit, UserConcurrentCallLimit)
	processUserRegistryOnce sync.Once
)

func newUserRegistry(limit int, calls int) *UserRegistry {
	return &UserRegistry{limit: limit, entries: map[int]*userEntry{}, calls: make(chan struct{}, calls)}
}

// ProcessUserRegistry answers the registry the gateway shares across requests.
func ProcessUserRegistry() *UserRegistry {
	processUserRegistryOnce.Do(func() {})
	return processUserRegistry
}

// userRuntimeFor answers the runtime of a loaded user script, or nil.
func userRuntimeFor(key string) *Runtime {
	registry := ProcessUserRegistry()
	id, err := registry.keyID(key)
	if err != nil {
		return nil
	}
	return registry.current(id)
}

func (r *UserRegistry) keyID(key string) (int, error) {
	var id int
	_, err := fmt.Sscanf(strings.TrimSpace(key), "%d", &id)
	if err != nil || id <= 0 {
		return 0, ErrUserLimit
	}
	return id, nil
}

func (r *UserRegistry) current(id int) *Runtime {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[id]
	if !ok {
		return nil
	}
	entry.lastUsed = time.Now()
	return entry.runtime
}

// Holds reports whether the runtime of id already runs source. An edited
// script answers false, so the caller reloads it before the request uses it.
func (r *UserRegistry) Holds(id int, source string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[id]
	return ok && entry.sourcesKey == source
}

// Install compiles the user script's source and replaces the entry of id. It
// answers a compile error unchanged so a save can report the line.
func (r *UserRegistry) Install(ctx context.Context, id int, name string, source string) error {
	if id <= 0 {
		return ErrUserLimit
	}
	if len(source) > UserScriptSourceLimit {
		return fmt.Errorf("hookjs user script exceeds %d bytes", UserScriptSourceLimit)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime, err := newScriptRuntimeForScope(ctx, source, fmt.Sprintf("user:%d", id), HookField{Key: fmt.Sprintf("%d", id), Mode: ModeRequest}, ScopeUser, false)
	if err != nil {
		return err
	}
	if utilities, ok := runtime.factory.(interface {
		withUtilities(allowAdmin bool) runnerFactory
	}); ok {
		runtime.factory = utilities.withUtilities(false)
	}
	r.mu.Lock()
	if err := ctx.Err(); err != nil {
		r.mu.Unlock()
		_ = runtime.Close(ctx)
		return err
	}
	previous := r.entries[id]
	if previous == nil && len(r.entries) >= r.limit {
		previous = r.evictLocked()
	}
	r.entries[id] = &userEntry{runtime: runtime, sourcesKey: source, lastUsed: time.Now()}
	r.order = moveToEnd(r.order, id)
	r.mu.Unlock()
	if previous != nil {
		ctx, cancel := context.WithTimeout(context.Background(), scriptLoadTimeout)
		_ = previous.runtime.Close(ctx)
		cancel()
	}
	return nil
}

// Forget drops id from the registry, closing its idle instance.
func (r *UserRegistry) Forget(id int) {
	r.mu.Lock()
	entry, ok := r.entries[id]
	delete(r.entries, id)
	r.order = removeID(r.order, id)
	r.mu.Unlock()
	if ok {
		ctx, cancel := context.WithTimeout(context.Background(), scriptLoadTimeout)
		_ = entry.runtime.Close(ctx)
		cancel()
	}
}

// Loaded reports whether id has a compiled runtime in this process.
func (r *UserRegistry) Loaded(id int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.entries[id]
	return ok
}

// ActiveCount answers how many user scripts this process holds.
func (r *UserRegistry) ActiveCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

// Acquire takes one of the process's user call slots, waiting until the
// context ends. A full registry answers ErrUserLimit instead of queueing
// forever.
func (r *UserRegistry) Acquire(ctx context.Context) error {
	if r == nil || r.calls == nil {
		return nil
	}
	select {
	case r.calls <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		return ErrUserLimit
	}
}

// Release gives back a slot Acquire took.
func (r *UserRegistry) Release() {
	if r == nil || r.calls == nil {
		return
	}
	select {
	case <-r.calls:
	default:
	}
}

// Run executes a user script call while holding a process-wide user call slot.
func (r *UserRegistry) Run(ctx context.Context, id int, call func(runtime *Runtime) error) error {
	if err := r.Acquire(ctx); err != nil {
		return err
	}
	defer r.Release()
	runtime := r.current(id)
	if runtime == nil {
		return ErrUserLimit
	}
	return call(runtime)
}

// The caller closes the evicted runtime after releasing r.mu.
func (r *UserRegistry) evictLocked() *userEntry {
	var victim int
	var oldest time.Time
	for _, id := range r.order {
		entry, ok := r.entries[id]
		if !ok {
			continue
		}
		if victim == 0 || entry.lastUsed.Before(oldest) {
			victim, oldest = id, entry.lastUsed
		}
	}
	if victim == 0 {
		return nil
	}
	entry := r.entries[victim]
	delete(r.entries, victim)
	r.order = removeID(r.order, victim)
	return entry
}

// CloseAll drops every entry, which the user Hook sync calls when the
// administrator disables user scripts.
func (r *UserRegistry) CloseAll() {
	r.mu.Lock()
	entries := r.entries
	r.entries = map[int]*userEntry{}
	r.order = nil
	r.mu.Unlock()
	for _, entry := range entries {
		ctx, cancel := context.WithTimeout(context.Background(), scriptLoadTimeout)
		_ = entry.runtime.Close(ctx)
		cancel()
	}
}

func moveToEnd(order []int, id int) []int {
	order = removeID(order, id)
	return append(order, id)
}

func removeID(order []int, id int) []int {
	kept := order[:0]
	for _, existing := range order {
		if existing != id {
			kept = append(kept, existing)
		}
	}
	return kept
}

// SortedUserIDs answers the registry's ids in ascending order, for diagnostics.
func (r *UserRegistry) SortedUserIDs() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]int, 0, len(r.entries))
	for id := range r.entries {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}
