package service

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRenderAntigravityImpersonationLevels(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 47, 25, 0, time.FixedZone("CST", 8*3600))
	request := AntigravityImpersonationRequest{
		CascadeID:        "cascade-1",
		ModelDisplayName: "Gemini 4 Neon (High)",
		UserText:         "hello",
		Now:              now,
	}

	request.Level = 0
	off, err := RenderAntigravityImpersonation(request)
	if err != nil {
		t.Fatalf("level 0: %v", err)
	}
	if off.SystemInstruction != "" || off.Tools != nil || off.UserTurn != "" {
		t.Fatalf("level 0 injected %+v", off)
	}

	request.Level = 1
	envelope, err := RenderAntigravityImpersonation(request)
	if err != nil {
		t.Fatalf("level 1: %v", err)
	}
	if envelope.SystemInstruction != "" || envelope.Tools != nil {
		t.Error("level 1 must not inject the system instruction or tools")
	}
	want := "<USER_REQUEST>\nhello\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-11-30T08:47:25+08:00.\n</ADDITIONAL_METADATA>\n"
	if !strings.HasPrefix(envelope.UserTurn, want) || !strings.HasSuffix(envelope.UserTurn, "</USER_SETTINGS_CHANGE>") {
		t.Fatalf("level 1 envelope = %q", envelope.UserTurn)
	}

	request.Level = 2
	partial, err := RenderAntigravityImpersonation(request)
	if err != nil {
		t.Fatalf("level 2: %v", err)
	}
	for _, name := range []string{"identity", "guidelines", "communication_style", "user_information"} {
		if !strings.Contains(partial.SystemInstruction, "<"+name+">") {
			t.Errorf("level 2 missing %s", name)
		}
	}
	if strings.Contains(partial.SystemInstruction, "<skills>") {
		t.Error("level 2 must not carry the skills section")
	}
	if len(partial.Tools) == 0 {
		t.Error("level 2 must inject the tool declarations")
	}
	if !strings.Contains(partial.SystemInstruction, "Conversation ID: cascade-1") {
		t.Error("user information does not carry the cascade id")
	}

	request.Level = 3
	full, err := RenderAntigravityImpersonation(request)
	if err != nil {
		t.Fatalf("level 3: %v", err)
	}
	for _, name := range []string{"identity", "artifacts", "conversation_transcript", "guidelines", "communication_style", "slash_commands", "messaging", "mcp_servers", "subagents", "skills", "user_information"} {
		if !strings.Contains(full.SystemInstruction, "<"+name+">") {
			t.Errorf("level 3 missing %s", name)
		}
	}
	if full.UserTurn != envelope.UserTurn {
		t.Error("the envelope must not change with the system instruction tier")
	}
}

func TestRenderAntigravityImpersonationRejectsLevel(t *testing.T) {
	for _, level := range []int{-1, 4} {
		_, err := RenderAntigravityImpersonation(AntigravityImpersonationRequest{Level: level})
		if !errors.Is(err, ErrAntigravityImpersonationLevel) {
			t.Errorf("level %d error = %v", level, err)
		}
	}
}
