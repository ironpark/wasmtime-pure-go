/*
Package wasmtime is a WebAssembly runtime for Go powered by Wasmtime.

This is a port of github.com/bytecodealliance/wasmtime-go (v51) that calls
the Wasmtime C API through purego instead of cgo, so it builds with
CGO_ENABLED=0 and cross-compiles without a C toolchain. It builds for darwin,
linux and windows on amd64 and arm64. The public API matches upstream; see
https://pkg.go.dev/github.com/bytecodealliance/wasmtime-go and the Rust
documentation at https://docs.rs/wasmtime.

It uses a copy of the calls and callbacks of github.com/ebitengine/purego in
internal/purego, patched to call Go callbacks without reflection, and purego
itself for the rest, so that programs can use both. `go run ./gen purego <ref>`
moves the copy to another purego commit or tag.

# Native library

The Wasmtime C API shared library is loaded by the first call to LoadError,
which must precede any other use of the package. By default the library for
the target platform is embedded in the binary (see the embedded package) and
extracted on first use into the user cache directory.
Call SetLibraryPath before LoadError, or set the WASMTIME_PURE_GO_LIB
environment variable, to load a library from a different path instead
(SetLibraryPath takes precedence), and build with the `wasmtime_noembed` tag to leave the
embedded copy out of the binary. The library version must match
embedded.Version.

Loading never panics: LoadError returns a descriptive error when the library
is unavailable.

# Differences from upstream

  - Storelike.Context and AsExtern return this package's mirrors of the C
    types instead of cgo types.
  - Linux builds need glibc; the embedded libraries do not support musl.

# Updating Wasmtime

Run `go run ./gen update <version>` from the root of the module. It
refreshes the embedded libraries and the C headers pinned in gen/include,
bumps embedded.Version and runs `go generate` (`go run ./gen`), which
regenerates the function bindings (ffi_bindings.go), the C constants
(ffi_consts.go) and compile-time checks that the Go mirrors of C types in
ffi.go match the C layout (ffi_layout.go). Review the C API changes with
`git diff gen/include`; a build failure in ffi_layout.go names the mirror in
ffi.go to update.
*/
package wasmtime
