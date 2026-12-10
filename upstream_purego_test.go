package wasmtime

import (
	"testing"

	"github.com/ebitengine/purego"
)

// TestUpstreamPurego checks that the package links and works in a program
// that also uses purego itself: the copy in internal/purego must not define
// global symbols purego defines too.
func TestUpstreamPurego(t *testing.T) {
	cb := purego.NewCallback(func(a, b uintptr) uintptr { return a + b })
	var add func(a, b uintptr) uintptr
	purego.RegisterFunc(&add, cb)
	if got := add(2, 3); got != 5 {
		t.Fatalf("purego callback returned %d, want 5", got)
	}

	store, loop, _ := hostCallBench(t)
	vals := []ValRaw{ValRawI32(10)}
	if err := loop.CallUnchecked(store, vals); err != nil {
		t.Fatal(err)
	}
	if got := vals[0].I32(); got != 10 {
		t.Fatalf("host function called %d times, want 10", got)
	}
}
