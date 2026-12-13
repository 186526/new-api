package logger

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

// lockedBuffer receives the gin writers while logHelper runs from several
// goroutines at once.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func replaceWriters(t *testing.T) (info, errOut *lockedBuffer) {
	t.Helper()
	info, errOut = &lockedBuffer{}, &lockedBuffer{}
	previousInfo, previousErr := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter = info
	gin.DefaultErrorWriter = errOut
	t.Cleanup(func() {
		gin.DefaultWriter = previousInfo
		gin.DefaultErrorWriter = previousErr
	})
	previousLogCount := logCount.Load()
	logCount.Store(0)
	t.Cleanup(func() { logCount.Store(previousLogCount) })
	return info, errOut
}

func linePattern(level, id, msg string) *regexp.Regexp {
	return regexp.MustCompile("^\\[" + level + "\\] \\d{4}/\\d{2}/\\d{2} - \\d{2}:\\d{2}:\\d{2} \\| " + id + " \\| " + msg + " \\n$")
}

// lines splits a writer's output back into whole lines, trailing newline kept.
func lines(output string) []string {
	if output == "" {
		return nil
	}
	split := strings.SplitAfter(output, "\n")
	return split[:len(split)-1]
}

func requireLines(t *testing.T, label, output string, want ...*regexp.Regexp) {
	t.Helper()
	got := lines(output)
	if len(got) != len(want) {
		t.Fatalf("%s writer got %d lines, want %d: %q", label, len(got), len(want), output)
	}
	for index, pattern := range want {
		if !pattern.MatchString(got[index]) {
			t.Fatalf("%s line %d = %q, want %s", label, index, got[index], pattern)
		}
	}
}

func TestLogHelperWritesEachLevelToItsWriter(t *testing.T) {
	info, errOut := replaceWriters(t)
	ctx := context.WithValue(context.Background(), common.RequestIdKey, "req-1")

	LogInfo(ctx, "info line")
	LogWarn(ctx, "warn %d", 2)
	LogError(ctx, "error line")

	requireLines(t, "info", info.String(), linePattern("INFO", "req-1", "info line"))
	requireLines(t, "error", errOut.String(),
		linePattern("WARN", "req-1", "warn 2"),
		linePattern("ERR", "req-1", "error line"),
	)
}

func TestLogHelperUsesSystemIDWithoutRequestID(t *testing.T) {
	info, _ := replaceWriters(t)

	LogInfo(nil, "no context")

	requireLines(t, "info", info.String(), linePattern("INFO", "SYSTEM", "no context"))
}

func TestLogDebugWritesOnlyWhenEnabled(t *testing.T) {
	_, errOut := replaceWriters(t)
	previousDebug := common.DebugEnabled
	t.Cleanup(func() { common.DebugEnabled = previousDebug })

	common.DebugEnabled = false
	LogDebug(context.Background(), "hidden %d", 1)
	if errOut.String() != "" {
		t.Fatalf("debug line written while debug is off: %q", errOut.String())
	}

	common.DebugEnabled = true
	LogDebug(context.Background(), "shown %d", 1)
	requireLines(t, "error", errOut.String(), linePattern("DEBUG", "SYSTEM", "shown 1"))
}

func TestLogHelperConcurrentLinesDoNotRace(t *testing.T) {
	info, errOut := replaceWriters(t)

	const goroutines, linesPerGoroutine = 32, 32
	var wg sync.WaitGroup
	for worker := 0; worker < goroutines; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for line := 0; line < linesPerGoroutine; line++ {
				if line%2 == 0 {
					LogInfo(context.Background(), fmt.Sprintf("w%d l%d", worker, line))
					continue
				}
				LogError(context.Background(), fmt.Sprintf("w%d l%d", worker, line))
			}
		}(worker)
	}
	wg.Wait()

	wantLines := goroutines * linesPerGoroutine / 2
	for name, buffer := range map[string]*lockedBuffer{"info": info, "error": errOut} {
		if got := strings.Count(buffer.String(), "\n"); got != wantLines {
			t.Fatalf("%s writer got %d lines, want %d", name, got, wantLines)
		}
	}
	if got := logCount.Load(); got != int64(goroutines*linesPerGoroutine) {
		t.Fatalf("logCount = %d, want %d", got, goroutines*linesPerGoroutine)
	}
}

func TestLogHelperResetsCountBelowThreshold(t *testing.T) {
	replaceWriters(t)

	LogInfo(context.Background(), "first line")
	LogInfo(context.Background(), "second line")

	if got := logCount.Load(); got != 2 {
		t.Fatalf("logCount = %d after two lines, want 2", got)
	}
	if setupLogWorking.Load() {
		t.Fatal("setupLogWorking is set below the threshold")
	}
}

func TestLogHelperRotatesOnceAtThreshold(t *testing.T) {
	replaceWriters(t)
	logDir := t.TempDir()
	previousLogDir := *common.LogDir
	currentLogPathMu.Lock()
	previousPath, previousFile := currentLogPath, currentLogFile
	currentLogPath, currentLogFile = "", nil
	currentLogPathMu.Unlock()
	*common.LogDir = logDir
	t.Cleanup(func() {
		*common.LogDir = previousLogDir
		currentLogPathMu.Lock()
		rotatedFile := currentLogFile
		currentLogPath, currentLogFile = previousPath, previousFile
		currentLogPathMu.Unlock()
		if rotatedFile != nil {
			_ = rotatedFile.Close()
		}
	})

	logCount.Store(maxLogCount)
	LogInfo(context.Background(), "line above the threshold")

	if got := logCount.Load(); got != 0 {
		t.Fatalf("logCount = %d after crossing the threshold, want 0", got)
	}
	// SetupLogger runs on a pool goroutine; wait for it to clear the flag.
	deadline := time.Now().Add(5 * time.Second)
	for setupLogWorking.Load() {
		if time.Now().After(deadline) {
			t.Fatal("setupLogWorking stayed set after rotation")
		}
		time.Sleep(time.Millisecond)
	}
	if got := GetCurrentLogPath(); !strings.HasPrefix(got, logDir) {
		t.Fatalf("current log path = %q, want a file in %q", got, logDir)
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("read log dir: %v", err)
	}
	rotated := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "oneapi-") && filepath.Ext(entry.Name()) == ".log" {
			rotated++
		}
	}
	if rotated != 1 {
		t.Fatalf("rotated log files = %d, want 1", rotated)
	}
}

// TestSetupLoggerLeavesTheFlagToTheRotationItSkipped requires a caller that
// lost the rotation lock to clear nothing: the goroutine that took the lock
// owns setupLogWorking until its own rotation ends, and clearing it early lets
// logHelper start a second rotation over the one still running.
func TestSetupLoggerLeavesTheFlagToTheRotationItSkipped(t *testing.T) {
	previousLogDir := *common.LogDir
	*common.LogDir = t.TempDir()
	t.Cleanup(func() { *common.LogDir = previousLogDir })

	// Stand in for a rotation that holds both the lock and the flag.
	setupLogLock.Lock()
	setupLogWorking.Store(true)
	t.Cleanup(func() {
		setupLogWorking.Store(false)
		setupLogLock.Unlock()
	})

	SetupLogger()

	if !setupLogWorking.Load() {
		t.Fatal("a skipped rotation cleared the flag of the rotation in progress")
	}
}

// TestSetupLoggerClearsTheFlagWithoutLogDir keeps the other clearing path: with
// no log directory there is no rotation to protect, so the flag must not stay
// set and block every later rotation.
func TestSetupLoggerClearsTheFlagWithoutLogDir(t *testing.T) {
	previousLogDir := *common.LogDir
	*common.LogDir = ""
	t.Cleanup(func() { *common.LogDir = previousLogDir })
	setupLogWorking.Store(true)
	t.Cleanup(func() { setupLogWorking.Store(false) })

	SetupLogger()

	if setupLogWorking.Load() {
		t.Fatal("setupLogWorking stayed set although no log directory was configured")
	}
}
