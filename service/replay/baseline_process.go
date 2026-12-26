package replay

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const baselineCommand = "github.com/186526/new-api/service/replay/cmd/replay-baseline"

// A comparison can target an executable built before the module rename.
const legacyBaselineCommand = "github.com/QuantumNous/new-api/service/replay/cmd/replay-baseline"

type baselineBuffer struct {
	data   bytes.Buffer
	cancel context.CancelFunc
}

func (output *baselineBuffer) Write(chunk []byte) (int, error) {
	if len(chunk) > baselineLimit-output.data.Len() {
		output.cancel()
		return 0, ErrInvalid
	}
	return output.data.Write(chunk)
}

func trustedCommand(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode()&0111 == 0 || stat.Mode()&0002 != 0 {
		return false
	}
	info, err := buildinfo.ReadFile(path)
	return err == nil && (info.Path == baselineCommand || info.Path == legacyBaselineCommand)
}

func (job baselineInput) execute(ctx context.Context, path string) (baselineOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var answer baselineOutput
	if ctx.Err() != nil || !supported(job.Protocol) || sourceProtocol(job.Path) == "" || !trustedCommand(path) {
		return answer, ErrInvalid
	}
	safe, err := Sanitize(job.Input)
	if err != nil {
		return answer, err
	}
	job.Input = safe
	encoded, err := json.Marshal(job)
	if err != nil || len(encoded) > baselineLimit {
		return answer, ErrInvalid
	}
	output := baselineBuffer{cancel: cancel}
	// No shell, inherited environment, DB handles, working tree or captured
	// output on stderr. The runner installs its syscall filter before stdin.
	command := exec.CommandContext(ctx, path, "-report")
	command.Env = []string{"GOMAXPROCS=1", "GOMEMLIMIT=96MiB", "GOTRACEBACK=none"}
	command.Dir = "/"
	command.Stdin = bytes.NewReader(encoded)
	command.Stdout = &output
	command.WaitDelay = 200 * time.Millisecond
	if command.Run() != nil || ctx.Err() != nil || json.Unmarshal(output.data.Bytes(), &answer) != nil {
		return baselineOutput{}, ErrInvalid
	}
	if err := answer.validate(job.Protocol); err != nil {
		return baselineOutput{}, err
	}
	return answer, nil
}
