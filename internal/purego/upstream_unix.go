//go:build darwin || linux

package purego

// What there must be one of in a process is not vendored, but comes from
// purego itself, which a program may also use directly or through another
// copy: setting up the runtime for C calls without cgo, which importing
// purego does, and the dl* functions.

import upstream "github.com/ebitengine/purego"

func loadSymbol(handle uintptr, name string) (uintptr, error) {
	return upstream.Dlsym(handle, name)
}
