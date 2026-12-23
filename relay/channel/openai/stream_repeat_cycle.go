package openai

import "fmt"

// repeatedCycle answers the reason a delivered answer is a stuck repeat, or an
// empty string. The whole window is searched for its shortest cycle: a cycle
// length d whose window is exactly its first d bytes repeated at least
// streamRepeatMinCount times. Searching d in increasing order also catches a
// cycle that is itself a repeat of a shorter one, judged by the shorter one.
func repeatedCycle(delivered string) string {
	window := []byte(delivered)
	if len(window) > streamRepeatWindow {
		window = window[len(window)-streamRepeatWindow:]
	}
	limit := len(window) / streamRepeatMinCount
	if limit < streamRepeatMinCycle {
		return ""
	}
	for cycle := streamRepeatMinCycle; cycle <= limit; cycle++ {
		if len(window)%cycle != 0 || !isRepeatedWindow(window, cycle) {
			continue
		}
		return fmt.Sprintf("repeated_text_cycle:%d:%d", cycle, len(window)/cycle)
	}
	return ""
}

// isRepeatedWindow reports whether the window is its first cycle bytes, byte
// for byte, repeated to its end.
func isRepeatedWindow(window []byte, cycle int) bool {
	for index := cycle; index < len(window); index++ {
		if window[index] != window[index%cycle] {
			return false
		}
	}
	return true
}
