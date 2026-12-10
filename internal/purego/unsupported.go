//go:build android || ios || !((darwin || linux || windows) && (amd64 || arm64))

package purego

// Only the parts of purego that the supported platforms build are vendored,
// so on any other platform this reference fails the build with an
// explanation.
var _ = wasmtime_pure_go_supports_only_darwin_linux_and_windows_on_amd64_and_arm64
