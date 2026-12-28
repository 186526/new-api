package dubias

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/stretchr/testify/require"
)

func TestConcurrentLoadAndCancelledScoring(t *testing.T) {
	var workers sync.WaitGroup
	var scores [6]*Scorer
	var failures [6]error
	for index := range scores {
		workers.Go(func() {
			scores[index], failures[index] = Detector(t.Context())
		})
	}
	workers.Wait()
	for index := range scores {
		require.NoError(t, failures[index])
		require.Same(t, scores[0], scores[index])
	}
	scorer := scores[0]
	scorer.scoring <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := scorer.Analyze(ctx, []lmfpd.Output{sample(10)})
	require.ErrorIs(t, err, context.Canceled)
	<-scorer.scoring
	analysis, err := scorer.Analyze(t.Context(), []lmfpd.Output{sample(10)})
	require.NoError(t, err)
	require.Equal(t, "partial", analysis.Decision)
}

func TestDetectorRejectsWrongDigest(t *testing.T) {
	data, err := bank.ReadFile("data/bundle.json")
	require.NoError(t, err)
	var manifest struct {
		Files map[string]detectorFile `json:"files"`
	}
	require.NoError(t, json.Unmarshal(data, &manifest))
	file := manifest.Files["shared_detector.bin"]
	file.SHA256 = "wrong"
	require.ErrorContains(t, file.extract(filepath.Join(t.TempDir(), "test.bin")), "checksum mismatch")
}

func sample(offset int) lmfpd.Output {
	numbers := make([]string, 300)
	for index := range numbers {
		numbers[index] = strconv.Itoa(1 + (offset+index*137)%355)
	}
	return lmfpd.Output{ExpectedCount: len(numbers), Text: strings.Join(numbers, " ")}
}

func TestOfflineDetector(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("XDG_CACHE_HOME", temp)
	detector, err := loadDetector(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, detector.BuiltAt())
	files, err := os.ReadDir(temp)
	require.NoError(t, err)
	require.Empty(t, files)

	inputs := []lmfpd.Output{sample(0), sample(22), sample(57)}
	analysis, err := detector.Analyze(inputs, false)
	require.NoError(t, err)
	require.Equal(t, "scored", analysis.Decision)
	require.Equal(t, 3, analysis.UsedOutputs)
	require.GreaterOrEqual(t, len(analysis.Results), 3)
	require.NotNil(t, analysis.Results[0].Probability)
	require.GreaterOrEqual(t, analysis.Results[0].Score, analysis.Results[1].Score)

	inputs[0].Text = "insufficient"
	analysis, err = detector.Analyze(inputs, false)
	require.NoError(t, err)
	require.Equal(t, "partial", analysis.Decision)
	require.Equal(t, 2, analysis.UsedOutputs)
	require.Nil(t, analysis.Results[0].Probability)

	analysis, err = detector.Analyze(inputs[:1], false)
	require.NoError(t, err)
	require.Equal(t, "unscorable", analysis.Decision)
	require.Empty(t, analysis.Results)
	inputs[0].Text = strings.Repeat("1 ", 300)
	analysis, err = detector.Analyze(inputs[:1], false)
	require.NoError(t, err)
	require.Equal(t, "not_model", analysis.Decision)
	require.Empty(t, analysis.Results)
}
