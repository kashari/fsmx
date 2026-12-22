//go:build wasm && fsmxpanic

package main

// Test builds only (-tags fsmxpanic): POST /panic panics, to check that the page survives a trap.
func init() {
	testPanic = func() {
		var m map[string]int
		m["boom"]++
	}
}
