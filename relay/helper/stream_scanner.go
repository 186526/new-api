package helper

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/upstreamhealth"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
)

const (
	InitialScannerBufferSize    = 64 << 10  // 64KB (64*1024)
	DefaultMaxScannerBufferSize = 128 << 20 // 64MB (64*1024*1024) default SSE buffer size
	DefaultPingInterval         = 5 * time.Second
	// streamWriteTimeout bounds a write blocked on a client that stopped
	// reading so the unconditional wg.Wait() in cleanup can always finish.
	// Without it, a connected client with a full TCP buffer (no server
	// WriteTimeout) could hang the handler forever. StreamWriteBudget adds the
	// time a client reading at streamMinClientRate needs for the data.
	streamWriteTimeout  = 30 * time.Second
	streamMinClientRate = 8 << 10 // bytes per second
)

func getScannerBufferSize() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return DefaultMaxScannerBufferSize
}

// NewStreamScanner shares relay scanner configuration. Callers buffering bounded
// task state may additionally cap a line without increasing the configured limit.
func NewStreamScanner(reader io.Reader, maxBytes ...int) *bufio.Scanner {
	limit := getScannerBufferSize()
	if len(maxBytes) > 0 && maxBytes[0] > 0 {
		limit = min(limit, maxBytes[0])
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, min(InitialScannerBufferSize, limit)), limit)
	return scanner
}

// CopyUpstreamStreamHeaders publishes the upstream headers the relay forwards to
// the client. It must run before the keepalive commits the response headers.
func CopyUpstreamStreamHeaders(c *gin.Context, resp *http.Response) {
	copyCodexSSEHeaders(c, resp)
}

func copyCodexSSEHeaders(c *gin.Context, resp *http.Response) {
	if c == nil || c.Writer == nil || resp == nil {
		return
	}
	// codex
	for _, name := range []string{"X-Reasoning-Included", "X-Codex-Turn-State"} {
		values := resp.Header.Values(name)
		if !service.ShouldCopyUpstreamHeader(c, name, values) {
			continue
		}
		for _, value := range values {
			if value != "" {
				c.Writer.Header().Add(name, value)
			}
		}
	}
}

// StreamWriteBudget gives the writes of one stream a deadline of
// streamWriteTimeout past the time a client reading at streamMinClientRate
// needs for everything written so far. A fixed deadline per write cut slow
// clients off in the middle of a multi-megabyte image event, and the timeout
// looked like a client disconnect. The budget carries over between writes
// because the kernel can still hold megabytes of earlier writes and wakes a
// blocked writer only after a large part of them drains. A client that stops
// reading is still cut off once the budget runs out. Callers serialize writes.
type StreamWriteBudget struct {
	drainBy time.Time
}

// Deadline returns the write deadline for n more bytes written at now.
func (b *StreamWriteBudget) Deadline(now time.Time, n int) time.Time {
	if b.drainBy.Before(now) {
		b.drainBy = now
	}
	b.drainBy = b.drainBy.Add(time.Duration(n) * time.Second / streamMinClientRate)
	return b.drainBy.Add(streamWriteTimeout)
}

// streamResponseWriter sets the connection write deadline from its budget
// before every write. Writers that don't support deadlines (e.g. httptest
// recorders) are silently ignored.
type streamResponseWriter struct {
	gin.ResponseWriter
	budget StreamWriteBudget
}

func (w *streamResponseWriter) Write(p []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(w.budget.Deadline(time.Now(), len(p)))
	return w.ResponseWriter.Write(p)
}

func (w *streamResponseWriter) WriteString(s string) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(w.budget.Deadline(time.Now(), len(s)))
	return w.ResponseWriter.WriteString(s)
}

// Unwrap lets http.ResponseController reach the connection.
func (w *streamResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// StreamScannerOption customizes StreamScannerHandler behavior.
type StreamScannerOption func(*streamScannerConfig)

type streamScannerConfig struct {
	isFirstResponse         func(data string) bool
	requireProtocolTerminal bool
	expectTerminal          bool
}

// WithFirstResponsePredicate delays info.SetFirstResponseTime until a
// non-[DONE] SSE data frame satisfies pred. A nil predicate preserves the
// default behavior of recording the first non-[DONE] data frame.
func WithFirstResponsePredicate(pred func(data string) bool) StreamScannerOption {
	return func(cfg *streamScannerConfig) {
		cfg.isFirstResponse = pred
	}
}

// WithProtocolTerminalRequired declares, before the stream starts, that this
// protocol always ends with a typed terminal event. The requirement is set on
// the status the scanner creates, so an empty stream, or one that only saw the
// chat [DONE] marker, is missing its terminal from the first frame on and the
// scanner's own end log is correct without any adapter declaring it later.
func WithProtocolTerminalRequired() StreamScannerOption {
	return func(cfg *streamScannerConfig) {
		cfg.requireProtocolTerminal = true
	}
}

// WithTerminalExpected declares, before the stream starts, the loose chat
// expectation: the upstream is expected to end the stream, with no typed
// terminal frame required. Setting it on the status the scanner creates keeps
// the scanner's own end log on the same verdict the consume log, the request
// policy and the performance metrics take.
func WithTerminalExpected() StreamScannerOption {
	return func(cfg *streamScannerConfig) {
		cfg.expectTerminal = true
	}
}

func StreamScannerHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, dataHandler func(data string, sr *StreamResult), opts ...StreamScannerOption) {

	if resp == nil || dataHandler == nil {
		return
	}

	var cfg streamScannerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	// Finish the request keepalive before changing headers. The scanner owns
	// subsequent ping and data writes through its shared write mutex.
	if writer, ok := c.Writer.(*streamKeepAliveWriter); ok {
		writer.stop()
	}

	// 无条件新建 StreamStatus，并在启动任何协程之前完成本请求的严格终态声明，
	// 避免上一次请求或重试遗留的状态影响本次判定。
	info.StreamStatus = relaycommon.NewStreamStatus()
	if cfg.requireProtocolTerminal {
		info.StreamStatus.RequireProtocolTerminal()
	}
	if cfg.expectTerminal {
		info.StreamStatus.RequireTerminal()
	}
	// Publish the status before the first frame so the write helpers reach it
	// through the context, and so a controller that reads it after a failure
	// sees the same object the scanner fills in.
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	status := info.StreamStatus
	// Wrap the body so the observation counts what the upstream actually sent,
	// independent of the lines the scanner keeps.
	countingBody := &countingReadCloser{ReadCloser: resp.Body}
	resp.Body = countingBody

	ctx, cancel := context.WithCancel(context.Background())

	streamingTimeout := time.Duration(constant.StreamingTimeout) * time.Second

	var (
		stopChan    = make(chan bool, 3) // 增加缓冲区避免阻塞
		scanner     = NewStreamScanner(resp.Body)
		ticker      = time.NewTicker(streamingTimeout)
		pingTicker  *time.Ticker
		writeMutex  sync.Mutex     // Mutex to protect concurrent writes
		wg          sync.WaitGroup // 用于等待所有 goroutine 退出
		cleanupOnce sync.Once
		stopOnce    sync.Once
	)

	stop := func() {
		stopOnce.Do(func() {
			close(stopChan)
		})
	}

	generalSettings := operation_setting.GetGeneralSetting()
	pingEnabled := generalSettings.PingIntervalEnabled && !info.DisablePing
	pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
	if pingInterval <= 0 {
		pingInterval = DefaultPingInterval
	}

	if pingEnabled {
		pingTicker = time.NewTicker(pingInterval)
	}

	logger.LogDebug(c, "relay timeout seconds: %d", common.RelayTimeout)
	logger.LogDebug(c, "relay max idle conns: %d", common.RelayMaxIdleConns)
	logger.LogDebug(c, "relay max idle conns per host: %d", common.RelayMaxIdleConnsPerHost)
	logger.LogDebug(c, "streaming timeout seconds: %d", int64(streamingTimeout.Seconds()))
	logger.LogDebug(c, "ping interval seconds: %d", int64(pingInterval.Seconds()))

	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			stop()
			if resp.Body != nil {
				_ = resp.Body.Close()
			}

			ticker.Stop()
			if pingTicker != nil {
				pingTicker.Stop()
			}

			// Join every goroutine before snapshotting the counter: a Read
			// unblocked by Close returns its bytes after the snapshot would have
			// been taken.
			wg.Wait()
			status.ObserveReceivedBytes(countingBody.counted())
		})
	}
	// Ensure gin.Context is not returned to Gin's pool while any stream goroutine can still use it.
	defer cleanup()

	scanner.Split(bufio.ScanLines)
	// The headers are already committed by the keepalive that started once the
	// upstream accepted the request; setting them again here would only race
	// with the first write.
	SetEventStreamHeaders(c)

	ctx = context.WithValue(ctx, "stop_chan", stopChan)

	// Handle ping data sending with improved error handling
	if pingEnabled && pingTicker != nil {
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					logger.LogError(c, common.LogText("ping goroutine panic: %v", r))
					info.StreamStatus.MarkHandlingFailed()
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("ping panic: %v", r))
					stop()
				}
				logger.LogDebug(c, "ping goroutine exited")
				wg.Done()
			}()

			// 添加超时保护，防止 goroutine 无限运行
			maxPingDuration := 30 * time.Minute // 最大 ping 持续时间
			pingTimeout := time.NewTimer(maxPingDuration)
			defer pingTimeout.Stop()

			for {
				select {
				case <-pingTicker.C:
					var err error
					func() {
						writeMutex.Lock()
						defer writeMutex.Unlock()
						err = PingData(c)
					}()
					if err != nil {
						logger.LogError(c, common.LogText("ping data error: %s", err.Error()))
						info.StreamStatus.MarkHandlingFailed()
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
						info.StreamStatus.SetCancelSource(relaycommon.StreamCancelSourcePingFailure)
						// Stop the stream now: the client connection is no longer
						// writable, so waiting for the main loop's timeout or the
						// client to leave would keep reading an upstream nobody can
						// receive.
						stop()
						return
					}
					logger.LogDebug(c, "ping data sent")
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				case <-c.Request.Context().Done():
					// 监听客户端断开连接
					return
				case <-pingTimeout.C:
					logger.LogError(c, common.LogText("ping goroutine max duration reached"))
					return
				}
			}
		})
	}

	dataChan := make(chan string, 10)
	sr := newStreamResult(info.StreamStatus)

	wg.Add(1)
	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				logger.LogError(c, common.LogText("data handler goroutine panic: %v", r))
				// The handler may have already recorded a normal end before it
				// panicked. A panic is its own failure fact, so it is recorded
				// separately from the first-wins end reason.
				info.StreamStatus.MarkHandlingFailed()
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("handler panic: %v", r))
			}
			stop()
			wg.Done()
		}()
		for data := range dataChan {
			sr.reset()
			func() {
				writeMutex.Lock()
				defer writeMutex.Unlock()
				dataHandler(data, sr)
			}()
			if sr.IsStopped() {
				return
			}
		}
	})

	// Scanner goroutine with improved error handling
	observeOutput := upstreamhealth.StreamObserver(c)
	wg.Add(1)
	common.RelayCtxGo(ctx, func() {
		defer func() {
			close(dataChan)
			if r := recover(); r != nil {
				logger.LogError(c, common.LogText("scanner goroutine panic: %v", r))
				info.StreamStatus.MarkHandlingFailed()
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("scanner panic: %v", r))
			}
			stop()
			logger.LogDebug(c, "scanner goroutine exited")
			wg.Done()
		}()

		for scanner.Scan() {
			// 检查是否需要停止
			select {
			case <-stopChan:
				return
			case <-ctx.Done():
				return
			default:
			}

			ticker.Reset(streamingTimeout)
			data := scanner.Text()
			logger.LogDebug(c, "stream scanner data: %s", data)

			data, hasDataPrefix := strings.CutPrefix(data, "data:")
			data = strings.TrimSpace(data)
			if !hasDataPrefix && data != "[DONE]" {
				continue
			}
			if data == "" {
				continue
			}
			// One pass over the frame feeds both observations: the event name and
			// whether the upstream billed usage. Parsing twice would scan a large
			// frame twice.
			status.ObserveFrame(data)
			if data != "[DONE]" {
				if observeOutput != nil {
					observeOutput(data)
				}
				if info.IsFirstResponsePending() && (cfg.isFirstResponse == nil || cfg.isFirstResponse(data)) {
					info.SetFirstResponseTime()
				}
				info.ReceivedResponseCount++

				select {
				case dataChan <- data:
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				}
			} else {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				logger.LogDebug(c, "received [DONE], stopping scanner")
				return
			}
		}

		// Closing the upstream body is part of stopping the scanner. Its EOF or
		// read error must not replace the actual stop reason or add a false error.
		if ctx.Err() != nil {
			return
		}
		if err := scanner.Err(); err != nil {
			if err != io.EOF {
				logger.LogError(c, common.LogText("scanner error: %s", err.Error()))
				info.StreamStatus.MarkHandlingFailed()
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, err)
				return
			}
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	})

	// 主循环等待完成或超时
	select {
	case <-ticker.C:
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, nil)
		info.StreamStatus.SetCancelSource(relaycommon.StreamCancelSourceServerTimeout)
	case <-stopChan:
		// EndReason already set by the goroutine that triggered stopChan
	case <-c.Request.Context().Done():
		// 客户端断开：立即 cleanup 关闭上游 resp.Body，解除 scanner 阻塞并让上游停止生成，
		// 避免为已放弃的请求继续消费上游 token。
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
		info.StreamStatus.SetCancelSource(relaycommon.StreamCancelSourceClientContext)
	}

	cleanup()
	// All stream goroutines have joined, so both the end reason and the sticky
	// handling failure are final. Done from a successfully delivered protocol
	// completion can now correct a cancellation that won while its callback was
	// still running. Whether the terminal frame reached the client is part of
	// the method's own decision, so only the handler's signal stays here: a
	// stream whose terminal write failed, or whose frame never flushed, is never
	// corrected to done.
	if sr.done {
		info.StreamStatus.ResolveClientCancelAsDone()
	}
	// The response Hook sees the parsed end once, after the end reason is final.
	// It may only annotate the consume log; the bytes already reached the client.
	observeStreamTerminal(c, info)
	// IncompleteEnd is the one predicate the consume log, the request policy and
	// the performance metrics read, so this line cannot call a stream a failure
	// the three of them call a success or the other way round.
	if info.StreamStatus.IncompleteEnd() {
		logger.LogError(c, common.LogText("stream ended: %s, received=%d", info.StreamStatus.Summary(), info.ReceivedResponseCount))
	} else {
		logger.LogInfo(c, common.LogText("stream ended: %s", info.StreamStatus.Summary()))
	}
}

// streamObserveTimeout bounds the response Hook that runs after the last frame
// reached the client. The bytes are already delivered, so a slow author script
// may not hold the connection open; a timeout only loses the annotation.
const streamObserveTimeout = 100 * time.Millisecond

// observeStreamTerminal hands the final stream status to the response Hook of
// the key the gateway Hook middleware selected. Only a script's annotate note is
// kept; a timeout, a passing answer or an invalid one changes nothing. When the
// middleware recorded a chain of scopes, every one runs: the administrator's
// scopes fill the observation the request log keeps, and a user script's note is
// logged alone so it cannot write the administrator's tags.
func observeStreamTerminal(c *gin.Context, info *relaycommon.RelayInfo) {
	status := info.StreamStatus
	observation := status.Observation()
	terminalError := ""
	if endErr := status.EndError(); endErr != nil && !status.IsNormalEnd() {
		terminalError = endErr.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), streamObserveTimeout)
	defer cancel()
	hookInfo := hookjs.HookInfo{
		Model:     info.OriginModelName,
		Group:     info.UsingGroup,
		Path:      info.RequestURLPath,
		Method:    http.MethodPost,
		Stream:    true,
		RequestID: c.GetString(common.RequestIdKey),
	}
	hookInfo.TokenGroup = c.GetString(string(constant.ContextKeyUserGroup))
	hookInfo.TokenID = c.GetInt(string(constant.ContextKeyTokenId))
	if storage, err := common.GetBodyStorage(c); err == nil {
		if body, err := storage.Bytes(); err == nil {
			hookInfo.HasTools, hookInfo.ContextChars = hookjs.BodyFacts(body)
		}
	}
	input := hookjs.ObserveInput{
		Info: hookInfo,
		Terminal: hookjs.ObserveTerminal{
			Format:       string(info.GetFinalRequestRelayFormat()),
			Status:       c.Writer.Status(),
			FinishReason: string(status.EndReason()),
			Truncated:    status.IncompleteEnd(),
			Error:        terminalError,
			Usage: map[string]any{
				"upstream": observation.UpstreamTerminal,
				"reported": observation.UpstreamUsage,
				"source":   observation.UsageSource,
				"last":     observation.LastEvent,
			},
		},
	}
	if scopes, ok := c.Get(hookjs.ContextKeyHookChain); ok {
		if chain, ok := scopes.([]hookjs.Scope); ok {
			if observed := observeStreamScopes(ctx, chain, input); observed != nil {
				if observed.note != "" {
					c.Set(hookjs.ContextKeyObservation, observed.note)
				}
				if len(observed.tags) > 0 {
					c.Set(hookjs.ContextKeyObservationTags, observed.tags)
				}
			}
			return
		}
	}
	key, found := c.Get(hookjs.ContextKeyHookKey)
	if !found {
		return
	}
	hookKey, ok := key.(string)
	if !ok || !hookjs.Loaded(hookKey) {
		return
	}
	result, called := hookjs.RunObserve(ctx, hookKey, input)
	if !called || result.Action != hookjs.ResponseActionAnnotate {
		return
	}
	if result.Note != "" {
		c.Set(hookjs.ContextKeyObservation, result.Note)
	}
	if len(result.Tags) > 0 {
		c.Set(hookjs.ContextKeyObservationTags, result.Tags)
	}
}

// scopeObservation is the note and tags one run of scopes wrote.
type scopeObservation struct {
	note string
	tags map[string]string
}

// observeStreamScopes runs every scope in order and answers the first
// administrator annotation. A user script's note is logged and never returned,
// so it cannot reach the request log's observation keys.
func observeStreamScopes(ctx context.Context, chain []hookjs.Scope, input hookjs.ObserveInput) *scopeObservation {
	var observed *scopeObservation
	for _, scope := range chain {
		result, called := hookjs.RunObserveScope(ctx, scope, input)
		if !called || result.Action != hookjs.ResponseActionAnnotate {
			continue
		}
		if scope.IsUser() {
			if result.Note != "" {
				common.SysLog("user hook observation " + scope.String() + ": " + result.Note)
			}
			continue
		}
		if observed == nil {
			observed = &scopeObservation{note: result.Note, tags: result.Tags}
		}
	}
	return observed
}

// countingReadCloser counts the bytes read through it. The scanner wraps the
// upstream body so the observation reports what the upstream sent even when
// the scanner stops before reading the rest of the body.
type countingReadCloser struct {
	io.ReadCloser
	mu       sync.Mutex
	received int64
}

func (r *countingReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.mu.Lock()
	r.received += int64(n)
	r.mu.Unlock()
	return n, err
}

func (r *countingReadCloser) counted() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.received
}
