//go:build linux && amd64 && !wasmtime_noembed

package embedded

import _ "embed"

//go:embed linux_amd64/libwasmtime.so.zst
var compressed []byte

// digest identifies the embedded library; see Digest.
const digest = "8e93d8a7b72bafba"

// Name is the platform specific file name of the Wasmtime shared library.
const Name = "libwasmtime.so"
