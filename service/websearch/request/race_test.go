//go:build race

package request

// localRaceEnabled reports that the test binary was built with the race
// detector, which slows every memory access enough that a wall-time ceiling
// measured without it does not hold.
const localRaceEnabled = true
