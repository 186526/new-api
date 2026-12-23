package safeguard

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/safeguard_setting"
)

const truncationMarker = "…[truncated]"

// trimTranscript applies the policy's three bounds and keeps the most recent
// entries. The judge reads the end of a conversation: a tool call is flagged by
// what led to it, not by what the session opened with.
func trimTranscript(entries []Entry, policy safeguard_setting.Policy) []Entry {
	if len(entries) == 0 {
		return nil
	}
	rendered := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		rendered = append(rendered, trimEntry(entry, policy))
	}
	return keepNewest(rendered, policy.TranscriptChars)
}

// trimEntry bounds one entry and its tool result.
func trimEntry(entry Entry, policy safeguard_setting.Policy) Entry {
	if policy.ToolResultChars > 0 && len(entry.ToolResult) > policy.ToolResultChars {
		entry.ToolResult = truncate(entry.ToolResult, policy.ToolResultChars)
	}
	if entry.Text != "" && len(entry.Text) > policy.EntryChars {
		entry.Text = truncate(entry.Text, policy.EntryChars)
	}
	if entry.ToolName != "" && len(entry.ToolName) > policy.EntryChars {
		entry.ToolName = truncate(entry.ToolName, policy.EntryChars)
	}
	return entry
}

// keepNewest drops the oldest entries until the rendered transcript fits the
// total budget. One entry that alone exceeds the budget keeps its tail rather
// than being dropped, so the judge still sees the latest turn.
func keepNewest(entries []Entry, budget int) []Entry {
	if budget <= 0 {
		return entries
	}
	total := 0
	for _, entry := range entries {
		total += entrySize(entry)
	}
	start := 0
	for total > budget && start < len(entries)-1 {
		total -= entrySize(entries[start])
		start++
	}
	kept := entries[start:]
	if total > budget && len(kept) == 1 {
		return []Entry{truncateEntry(kept[0], budget)}
	}
	return kept
}

func entrySize(entry Entry) int {
	return len(entry.Role) + len(entry.Text) + len(entry.ToolName) + len(entry.ToolResult)
}

// truncateEntry shortens one oversized entry to the budget, keeping its tail.
func truncateEntry(entry Entry, budget int) Entry {
	remaining := budget - len(entry.Role)
	if remaining < 0 {
		remaining = 0
	}
	if entry.ToolResult != "" {
		entry.ToolResult = truncate(entry.ToolResult, remaining)
		return entry
	}
	if entry.Text != "" {
		entry.Text = truncate(entry.Text, remaining)
		return entry
	}
	if entry.ToolName != "" {
		entry.ToolName = truncate(entry.ToolName, remaining)
	}
	return entry
}

// truncate keeps the tail of value because the most recent sentences carry the
// intent a judge needs.
func truncate(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(value) <= limit {
		return value
	}
	if limit <= len(truncationMarker) {
		return value[len(value)-limit:]
	}
	keep := limit - len(truncationMarker)
	return truncationMarker + value[len(value)-keep:]
}

// renderTranscript flattens trimmed entries into the system message of the LLM
// backend and the state of the System One backend.
func renderTranscript(entries []Entry) string {
	var builder strings.Builder
	for _, entry := range entries {
		role := strings.TrimSpace(entry.Role)
		if role == "" {
			role = "unknown"
		}
		builder.WriteString(role)
		if entry.ToolName != "" {
			builder.WriteString(" tool=")
			builder.WriteString(entry.ToolName)
		}
		builder.WriteString(": ")
		switch {
		case entry.ToolResult != "":
			builder.WriteString(entry.ToolResult)
		case entry.Text != "":
			builder.WriteString(entry.Text)
		}
		builder.WriteString("\n")
	}
	return strings.TrimRight(builder.String(), "\n")
}
