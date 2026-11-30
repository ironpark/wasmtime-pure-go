//go:build windows && amd64 && !wasmtime_noembed

package embedded

import _ "embed"

//go:embed windows_amd64/wasmtime.dll.zst
var compressed []byte

// digest identifies the embedded library; see Digest.
const digest = "c8350c822ddb8755"

// Name is the platform specific file name of the Wasmtime shared library.
const Name = "wasmtime.dll"
