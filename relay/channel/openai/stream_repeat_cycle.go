package openai

import "fmt"

// repeatedCycle answers the reason the tail of a delivered answer is a stuck
// repeat, or an empty string. A model that gets stuck repeats a run at the end
// of its answer, so the check reads the tail: a cycle of length d whose last
// streamRepeatMinCount runs are the same d bytes is reported, whatever text
// came before it.
func repeatedCycle(delivered string) string {
	window := []byte(delivered)
	if len(window) > streamRepeatWindow {
		window = window[len(window)-streamRepeatWindow:]
	}
	// The tail starts with the cycle at some offset measured from the end, so
	// a cycle that does not divide the window length is found as well.
	for cycle := streamRepeatMinCycle; cycle <= len(window)/streamRepeatMinCount; cycle++ {
		if !isRepeatedTail(window, cycle) {
			continue
		}
		return fmt.Sprintf("repeated_text_cycle:%d:%d", cycle, streamRepeatMinCount)
	}
	return ""
}

// isRepeatedTail reports whether the last cycle*minCount bytes of the window
// are one cycle repeated, byte for byte.
func isRepeatedTail(window []byte, cycle int) bool {
	tail := len(window) - cycle*streamRepeatMinCount
	for index := tail + cycle; index < len(window); index++ {
		if window[index] != window[tail+((index-tail)%cycle)] {
			return false
		}
	}
	return true
}
