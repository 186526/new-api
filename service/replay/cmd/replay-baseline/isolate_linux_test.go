//go:build linux && (amd64 || arm64)

package main

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestGatewayReplayIsolation(t *testing.T) {
	// The syscall restrictions are irreversible and must only affect the child.
	if os.Getenv("REPLAY_TEST_ISOLATION") == "1" {
		if isolate() != nil {
			os.Exit(2)
		}
		if _, err := unix.Open("/dev/null", unix.O_RDONLY, 0); err != unix.EPERM {
			os.Exit(3)
		}
		for _, family := range []int{unix.AF_INET, unix.AF_UNIX} {
			if _, err := unix.Socket(family, unix.SOCK_STREAM, 0); err != unix.EPERM {
				os.Exit(4)
			}
		}
		os.Exit(0)
	}
	executable, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestGatewayReplayIsolation$")
	cmd.Env = []string{"REPLAY_TEST_ISOLATION=1", "GOMAXPROCS=1"}
	require.NoError(t, cmd.Run())
}
