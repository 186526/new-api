//go:build !race

package request

// localRaceEnabled reports that the test binary was built with the race
// detector. Without it the wall-time ceilings hold.
const localRaceEnabled = false
