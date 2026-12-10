# wasmtime-pure-go

A port of [wasmtime-go](https://github.com/bytecodealliance/wasmtime-go) (v51) that calls the
Wasmtime C API through [purego](https://github.com/ebitengine/purego) instead of cgo, so it
builds with `CGO_ENABLED=0` and cross-compiles without a C toolchain. The public API matches
upstream, with a few [additions](#differences-from-wasmtime-go).

```sh
go get github.com/ironpark/wasmtime-pure-go
```

## Usage

Call `LoadError` once before anything else in the package. It loads the Wasmtime shared
library and reports why if it can't, instead of panicking later.

```go
package main

import (
	"fmt"
	"log"

	wasmtime "github.com/ironpark/wasmtime-pure-go"
)

func main() {
	if err := wasmtime.LoadError(); err != nil {
		log.Fatal(err)
	}

	wasm, err := wasmtime.Wat2Wasm(`
		(module
		  (func (export "add") (param i32 i32) (result i32)
		    local.get 0
		    local.get 1
		    i32.add))`)
	if err != nil {
		log.Fatal(err)
	}

	store := wasmtime.NewStore(wasmtime.NewEngine())
	module, err := wasmtime.NewModule(store.Engine, wasm)
	if err != nil {
		log.Fatal(err)
	}
	instance, err := wasmtime.NewInstance(store, module, nil)
	if err != nil {
		log.Fatal(err)
	}

	sum, err := instance.GetFunc(store, "add").Call(store, 2, 3)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(sum) // 5
}
```

Beyond `LoadError`, the API is that of wasmtime-go; see its
[documentation](https://pkg.go.dev/github.com/bytecodealliance/wasmtime-go/v51) and
[examples](example_test.go).

## The Wasmtime library

### Embedded (default)

The Wasmtime C API shared library is embedded, zstd-compressed, for these platforms:

| | amd64 | arm64 |
|---|---|---|
| darwin | ✓ | ✓ |
| linux (glibc) | ✓ | ✓ |
| windows | ✓ | ✓ |

On first use it is extracted to `<user cache dir>/wasmtime-pure-go/<version>-<digest>/` (see
[`os.UserCacheDir`](https://pkg.go.dev/os#UserCacheDir); the system temp directory if that
isn't writable) and reused from there by later runs. Extraction is atomic, so concurrent
processes are safe. `wasmtime.LibraryPath()` returns the path that was loaded.

Only the library for the target platform is embedded, which adds about 6MB to a binary.

### Without the embedded library

To ship the library separately, use a system install, or run on a platform with no embedded
library, point the package at a library on disk with `wasmtime.SetLibraryPath` or the
`WASMTIME_PURE_GO_LIB` environment variable (`wasmtime.LibraryPathEnv`). When either is set, the
embedded library is not used; `SetLibraryPath` takes precedence over the environment. The
package builds only for the platforms in the table above.

1. Download the C API archive for your platform from the
   [Wasmtime release](https://github.com/bytecodealliance/wasmtime/releases/tag/v51.0.0) that
   matches `wasmtime.Version`, such as `wasmtime-v51.0.0-x86_64-linux-c-api.tar.xz`. The
   library is in its `lib` directory: `libwasmtime.so`, `libwasmtime.dylib` or
   `wasmtime.dll`. The version must match: a library from another release fails to load
   or misbehaves.
2. Build with the `wasmtime_noembed` tag to leave the embedded library out of the binary:

   ```sh
   go build -tags wasmtime_noembed ./...
   ```

3. Point the package at the library before calling `LoadError`, either in the environment:

   ```sh
   WASMTIME_PURE_GO_LIB=/opt/wasmtime/lib/libwasmtime.so ./app
   ```

   or from the program:

   ```go
   if err := wasmtime.SetLibraryPath("/opt/wasmtime/lib/libwasmtime.so"); err != nil {
   	log.Fatal(err)
   }
   if err := wasmtime.LoadError(); err != nil {
   	log.Fatal(err)
   }
   ```

## Differences from wasmtime-go

- `LoadError`, `LibraryPath`, `SetLibraryPath`, `ErrLibraryLoaded`, `Version` and `LibraryPathEnv` are
  new, for loading the library.
- `Store.Context`, `Caller.Context` and the `AsExtern` methods return this package's mirrors of
  the C types instead of cgo types.
- Additions:
  - Calling component functions and defining component imports: `ComponentVal`,
    `ComponentFunc.Call`, `ComponentLinker.Root` with `AddFunc`, `AddInstance` and
    `AddResource`, `ComponentLinker.AddWasip2` for WASI preview 2, and
    `ComponentInstanceType` to list what a component imports.
  - `Func.CallUnchecked` and `Linker.FuncNewUnchecked` with `ValRaw`, for calls without
    per-value conversion.
  - `Store.SetEpochDeadlineCallback`, `Config.SetMemoryMayMove`, and
    `WasiConfig.SetStdoutWriter`/`SetStderrWriter` to capture a guest's output in an
    `io.Writer`.
  - Profiling: `GuestProfiler` samples a store's wasm call stacks into a
    [Firefox Profiler](https://profiler.firefox.com) profile, and `ProfilingStrategyPerfMap`
    writes `/tmp/perf-<pid>.map` so `perf` and other native samplers can name wasm functions.

## Performance

On an Apple M5 Ultra (`go test -bench 'HostCall|CallUnchecked'`), a call from Go into wasm
with `Func.CallUnchecked` takes about 70 ns, and a call from wasm into a `FuncNewUnchecked`
function about 50 ns, with one allocation. Calls on different stores run in parallel.

Calls from wasm into Go go through purego callbacks. Released purego makes them through
reflection, after taking a process-wide lock: the same call takes about 220 ns with four
allocations, and does not run in parallel. So the package uses its own copy of purego, in
[internal/purego](internal/purego), patched with
[ebitengine/purego#562](https://github.com/ebitengine/purego/pull/562), which calls callbacks
whose arguments and result are all `uintptr`, the shape of every callback of this package,
without reflection or locks.

The copy has only purego's calls and callbacks, under names of its own. It depends on
`github.com/ebitengine/purego` for the rest, which there must be one of in a program: setting
up the runtime for C calls without cgo, and `dlopen`. So a program can use this package
together with purego, or with other packages built on it.

## Development

CI tests on Linux and Windows. macOS runners are often not assigned, so test on macOS
locally, with and without cgo:

```sh
go test -race ./... && CGO_ENABLED=0 go test ./...
```

The purego bindings are generated from the Wasmtime C API headers pinned in
[gen/include](gen/include). `go generate` (or `go run ./gen`) regenerates:

- `ffi_bindings.go`: the C functions the package calls.
- `ffi_consts.go`: the C constants it uses.
- `ffi_layout.go`: compile-time checks that every Go mirror of a C struct in `ffi.go` has the
  size, alignment and field offsets of the C struct on every supported platform, so a layout
  change fails the build instead of corrupting memory.

To move to another Wasmtime release:

```sh
go run ./gen update v52.0.0
git diff gen/include   # review the C API changes
go test ./...
```

This downloads the release's C API archives, replaces the embedded libraries and the headers,
bumps `embedded.Version` and regenerates the bindings. Generating requires `clang`; updating
also requires `zstd`.

To move the copy of purego in [internal/purego](internal/purego) to another purego commit or
tag, run `go run ./gen purego <ref>`; see its [README](internal/purego/README.md).

## License

- wasmtime-go - Apache-2.0 ([LICENSE-wasmtime-go](LICENSE-wasmtime-go))
- purego - Apache-2.0 ([internal/purego/LICENSE](internal/purego/LICENSE))
- Wasmtime shared libraries - Apache-2.0 WITH LLVM-exception ([embedded/LICENSE-wasmtime](embedded/LICENSE-wasmtime))
