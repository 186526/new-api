// Package dubias scores Playground samples against an offline reference bank.
package dubias

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/klauspost/compress/zstd"
)

//go:embed data/bundle.json data/chunks/*.zst
var bank embed.FS

var (
	detectorMu sync.Mutex
	detector   *Scorer
)

type Scorer struct {
	model *lmfpd.Detector
	// A shortlist fit can already use multiple CPUs. Bound concurrent fits
	// independently of the per-user request limit.
	scoring chan struct{}
}

func Detector(ctx context.Context) (*Scorer, error) {
	detectorMu.Lock()
	defer detectorMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if detector != nil {
		return detector, nil
	}
	loaded, err := loadDetector(ctx)
	if err != nil {
		return nil, err
	}
	detector = &Scorer{model: loaded, scoring: make(chan struct{}, 1)}
	return detector, nil
}

func (scorer *Scorer) BuiltAt() string {
	return scorer.model.BuiltAt()
}

func (scorer *Scorer) Analyze(ctx context.Context, outputs []lmfpd.Output) (*lmfpd.Analysis, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case scorer.scoring <- struct{}{}:
		defer func() { <-scorer.scoring }()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return scorer.model.Analyze(outputs, false)
}

type detectorFile struct {
	Parts  []string `json:"parts"`
	SHA256 string   `json:"sha256"`
}

func loadDetector(ctx context.Context) (loaded *lmfpd.Detector, err error) {
	manifest, err := bank.ReadFile("data/bundle.json")
	if err != nil {
		return nil, err
	}
	var bundle struct {
		Files map[string]detectorFile `json:"files"`
	}
	if err := json.Unmarshal(manifest, &bundle); err != nil {
		return nil, err
	}
	// The SDK's local-only source takes a directory. No application data
	// goes into these two files and the SDK retains no file handles.
	dir, err := os.MkdirTemp("", "dubias-*")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	local, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(local, "unified_bank.json"), manifest, 0600); err != nil {
		return nil, err
	}
	const name = "shared_detector.bin"
	if err := bundle.Files[name].extract(filepath.Join(local, name)); err != nil {
		return nil, err
	}
	return lmfpd.Load(ctx, lmfpd.LoadOptions{Sources: []string{local}})
}

func (file detectorFile) extract(path string) (err error) {
	parts := make([]io.Reader, 0, len(file.Parts))
	for _, name := range file.Parts {
		chunk, err := bank.ReadFile("data/chunks/" + name)
		if err != nil {
			return err
		}
		parts = append(parts, bytes.NewReader(chunk))
	}
	decoder, err := zstd.NewReader(io.MultiReader(parts...), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return err
	}
	defer decoder.Close()
	output, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, output.Close()) }()
	digest := sha256.New()
	if _, err := io.Copy(io.MultiWriter(output, digest), decoder); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != file.SHA256 {
		return errors.New("Dubias detector checksum mismatch")
	}
	return nil
}
