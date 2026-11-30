package main

// platform is a platform the Wasmtime shared library is embedded for.
type platform struct {
	release string // target in the names of Wasmtime's C API release archives
	goos    string
	goarch  string
	clang   string // clang target triple, to evaluate C layouts for it
	lib     string // file name of the shared library
}

func (p platform) name() string { return p.goos + "_" + p.goarch }

var platforms = []platform{
	{"aarch64-macos", "darwin", "arm64", "aarch64-apple-macos", "libwasmtime.dylib"},
	{"x86_64-macos", "darwin", "amd64", "x86_64-apple-macos", "libwasmtime.dylib"},
	{"aarch64-linux", "linux", "arm64", "aarch64-unknown-linux-gnu", "libwasmtime.so"},
	{"x86_64-linux", "linux", "amd64", "x86_64-unknown-linux-gnu", "libwasmtime.so"},
	{"aarch64-windows", "windows", "arm64", "aarch64-pc-windows-msvc", "wasmtime.dll"},
	{"x86_64-windows", "windows", "amd64", "x86_64-pc-windows-msvc", "wasmtime.dll"},
}

// headersFrom is the platform whose archive the C headers are taken from.
// They are identical in every archive.
const headersFrom = "linux_amd64"
