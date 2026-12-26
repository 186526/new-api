package common

import (
	"strings"

	"github.com/tidwall/gjson"
)

// StreamFrameFacts is what one upstream frame tells the observation. It holds
// only trusted constants and a boolean, so no frame content is retained.
type StreamFrameFacts struct {
	Event        string
	EventKnown   bool
	CarriesUsage bool
}

// streamUsageTokenFields are the usage members that make a usage object the
// upstream's own billing report. An empty object, or one holding only flags,
// says nothing about how the request was billed.
var streamUsageTokenFields = map[string]struct{}{
	"input_tokens":                {},
	"output_tokens":               {},
	"prompt_tokens":               {},
	"completion_tokens":           {},
	"total_tokens":                {},
	"promptTokenCount":            {},
	"candidatesTokenCount":        {},
	"totalTokenCount":             {},
	"cache_read_input_tokens":     {},
	"cache_creation_input_tokens": {},
	"cached_tokens":               {},
	"thoughtsTokenCount":          {},
	"toolUsePromptTokenCount":     {},
	"cachedContentTokenCount":     {},
}

// InspectStreamFrame reads everything the observation needs from one frame in
// a single pass over its top-level members: the event name and whether a usage
// object carries actual token counts. Nested protocol members (Anthropic's
// message.usage, the Responses response.usage) are read from their own values
// only, so unrelated large members never cost a second scan of the frame.
func InspectStreamFrame(data string) StreamFrameFacts {
	if data == StreamEventDone {
		return StreamFrameFacts{Event: StreamEventDone, EventKnown: true}
	}
	if len(data) < 2 || data[0] != '{' {
		return StreamFrameFacts{}
	}
	if len(data) > 64<<10 {
		data = compactObservationDelta(data)
	}
	frame := gjson.Parse(data)
	if !frame.IsObject() {
		return StreamFrameFacts{}
	}
	var facts StreamFrameFacts
	frame.ForEach(func(key, value gjson.Result) bool {
		switch key.String() {
		case "type":
			if canonical, ok := streamObservedEvents[value.String()]; ok {
				facts.Event, facts.EventKnown = canonical, true
			}
		case "usage", "usageMetadata":
			if usageObjectCarriesTokens(value) {
				facts.CarriesUsage = true
			}
		case "message", "response":
			if usageObjectCarriesTokens(value.Get("usage")) {
				facts.CarriesUsage = true
			}
		}
		return !facts.EventKnown || !facts.CarriesUsage
	})
	return facts
}

// Only the observation reads this short copy. The original delta is sent
// unchanged. A literal comma followed by an unescaped key cannot occur in
// JSON string content. Leave escaped deltas and large envelopes to gjson.
func compactObservationDelta(data string) string {
	const marker = `,"delta":"`
	const limit = 1024
	index := strings.Index(data[:limit], marker)
	if index < 0 || strings.Contains(data[:index], `"usage`) {
		return data
	}
	start := index + len(marker)
	length := strings.IndexByte(data[start:], '"')
	if length <= 0 || len(data)-length > limit || data[start+length-1] == '\\' {
		return data
	}
	return data[:start] + data[start+length:]
}

func usageObjectCarriesTokens(usage gjson.Result) bool {
	if !usage.IsObject() {
		return false
	}
	carries := false
	usage.ForEach(func(key, value gjson.Result) bool {
		if _, ok := streamUsageTokenFields[key.String()]; !ok {
			return true
		}
		if value.Type == gjson.Number && value.Num > 0 {
			carries = true
			return false
		}
		return true
	})
	return carries
}

// EndsTheAnswer reports whether a frame the client reads is the tail of the
// answer: it carries the answer's conclusion (a chat choice's finish_reason, a
// Gemini candidate's finishReason, a Claude stop_reason) or the usage report of
// a stream that already flushed its content, and it carries no answer content
// of its own. A frame that carries content is not a tail frame, because a
// refusal of it loses output the client never read.
//
// Content is any member of a choice's delta other than the bookkeeping role,
// the text of a legacy completions choice, and any member of a Gemini content
// part, whatever its shape: a tool call, an executable code block or an inline
// image is as much output as text is. Only a member that states nothing — null,
// an empty string, an empty object or an empty array — is read as absence.
//
// The conclusion alone is not the test, because the final usage chunk of the
// chat lane states no conclusion: it is the answer's billing tail, written
// after every content frame. An empty reason and Gemini's
// FINISH_REASON_UNSPECIFIED mean the upstream gave no conclusion and are not
// counted.
func EndsTheAnswer(data string) bool {
	if len(data) < 2 || data[0] != '{' {
		return false
	}
	frame := gjson.Parse(data)
	if !frame.IsObject() {
		return false
	}
	var carriesContent, concludes, reportsUsage bool
	if choices := frame.Get("choices"); choices.IsArray() {
		for _, choice := range choices.Array() {
			if choice.Get("finish_reason").String() != "" {
				concludes = true
			}
			// The legacy /v1/completions lane writes choices[].text and no
			// delta: the text is the answer the client reads, so a frame
			// carrying it is a content frame like any other.
			if text := choice.Get("text"); text.Type == gjson.String && text.String() != "" {
				carriesContent = true
			}
			if delta := choice.Get("delta"); delta.IsObject() {
				delta.ForEach(func(key, member gjson.Result) bool {
					if key.String() == "role" {
						return true
					}
					if frameMemberCarriesValue(member) {
						carriesContent = true
					}
					return !carriesContent
				})
			}
		}
	}
	if candidates := frame.Get("candidates"); candidates.IsArray() {
		for _, candidate := range candidates.Array() {
			reason := candidate.Get("finishReason").String()
			if reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
				concludes = true
			}
			for _, part := range candidate.Get("content.parts").Array() {
				if frameMemberCarriesValue(part) {
					carriesContent = true
				}
			}
		}
	}
	if frame.Get("delta.stop_reason").String() != "" {
		concludes = true
	}
	if usageObjectCarriesTokens(frame.Get("usage")) || usageObjectCarriesTokens(frame.Get("usageMetadata")) {
		reportsUsage = true
	}
	return !carriesContent && (concludes || reportsUsage)
}

// frameMemberCarriesValue reports whether one member of a delta or of a content
// part states something the client would read. Only absence is false: null, an
// empty string, an empty object and an empty array name nothing, while every
// other value does, whatever its shape. A tool call and an inline image are
// output as much as text is, so the member is judged whole rather than by a
// member name this file would have to enumerate.
func frameMemberCarriesValue(member gjson.Result) bool {
	switch member.Type {
	case gjson.Null:
		return false
	case gjson.String:
		return member.String() != ""
	case gjson.Number, gjson.True, gjson.False:
		return true
	case gjson.JSON:
		carries := false
		member.ForEach(func(_, child gjson.Result) bool {
			if frameMemberCarriesValue(child) {
				carries = true
			}
			return !carries
		})
		return carries
	}
	return false
}

// StreamEventName reads the event name a JSON frame carries, or the chat end
// marker, and reports whether the name is trusted. The returned name is always
// one of the interned constants, never a slice of the frame.
func StreamEventName(data string) (string, bool) {
	facts := InspectStreamFrame(data)
	return facts.Event, facts.EventKnown
}
