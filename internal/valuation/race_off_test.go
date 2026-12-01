//go:build !race

package valuation

// raceOn reports whether the race detector is on, under which the engine
// runs six to ten times slower: a test of how long it takes allows it more
// then.
const raceOn = false
