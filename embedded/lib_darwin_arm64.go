//go:build darwin && arm64 && !wasmtime_noembed

package embedded

import _ "embed"

//go:embed darwin_arm64/libwasmtime.dylib.zst
var compressed []byte

// digest identifies the embedded library; see Digest.
const digest = "95210bd6598d1a85"

// Name is the platform specific file name of the Wasmtime shared library.
const Name = "libwasmtime.dylib"
