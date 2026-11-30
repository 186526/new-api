package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/relay/channel/antigravity/impersonation"
)

// Defaults for the two paths the captured client reports that a relayed request cannot read
// from a real client. The app data directory mirrors the CLI's Linux layout; the working
// directory is the workspace the client starts in.
const (
	AntigravityImpersonationAppDataDir       = "/root/.gemini/antigravity-cli"
	AntigravityImpersonationWorkingDirectory = "/workspace"
	antigravityImpersonationHighestLevel     = impersonation.LevelFull
)

// ErrAntigravityImpersonationLevel rejects a tier outside the three the client ladder defines.
var ErrAntigravityImpersonationLevel = errors.New("antigravity: impersonation level must be between 0 and 3")

// AntigravityImpersonationRequest names the per-request values the rendered document carries.
type AntigravityImpersonationRequest struct {
	Level            int
	CascadeID        string
	ModelDisplayName string
	UserText         string
	Now              time.Time
}

// AntigravityImpersonation is the rendered material a relayed request is filled with. An empty
// instruction or a nil tool list means the tier does not inject that part.
type AntigravityImpersonation struct {
	SystemInstruction string
	Tools             []byte
	UserTurn          string
}

// RenderAntigravityImpersonation builds the prompt parts for a tier from the embedded corpus.
// It reads no environment variable and no file: every value comes from the request.
func RenderAntigravityImpersonation(request AntigravityImpersonationRequest) (AntigravityImpersonation, error) {
	if request.Level < int(impersonation.LevelOff) || request.Level > int(antigravityImpersonationHighestLevel) {
		return AntigravityImpersonation{}, fmt.Errorf("%w: got %d", ErrAntigravityImpersonationLevel, request.Level)
	}
	level := impersonation.Level(request.Level)
	options := impersonation.Options{
		CascadeID:               request.CascadeID,
		AppDataDir:              AntigravityImpersonationAppDataDir,
		CommandWorkingDirectory: AntigravityImpersonationWorkingDirectory,
	}
	rendered := AntigravityImpersonation{
		SystemInstruction: impersonation.RenderSystemInstruction(level, options),
		Tools:             impersonation.RenderTools(level),
	}
	if level >= impersonation.LevelEnvelope {
		rendered.UserTurn = impersonation.RenderContentsEnvelope(request.UserText, request.ModelDisplayName, request.Now)
	}
	return rendered, nil
}
