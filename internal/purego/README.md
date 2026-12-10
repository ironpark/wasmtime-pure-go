# internal/purego

A copy of [github.com/ebitengine/purego](https://github.com/ebitengine/purego) at the commit in
[UPSTREAM](UPSTREAM), with the patches in [patches](patches) applied. Everything but this
file, `UPSTREAM`, `patches`, `unsupported.go` and `upstream_unix.go` comes from purego. Don't edit those files:
add a patch instead.

It keeps only purego's calls and callbacks (`RegisterFunc`, `SyscallN`, `NewCallback`), in
the files that the wasmtime package builds on its supported platforms (darwin, linux and
windows on amd64 and arm64, with or without cgo). Everything else is left out: other
platforms, `objc`, `cstrings`, the examples and the tests.

What there must be one of in a program comes from `github.com/ebitengine/purego` itself,
which [upstream_unix.go](upstream_unix.go) imports: `internal/fakecgo`, which sets up the
runtime for C calls without cgo, and the `dl*` functions, which are assembly stubs with global
names. The global symbols of the copy, such as `callbackasm` and `syscallX`, are renamed with a
`wasmtimepurego_` prefix. So the copy links into programs that also use purego, or other copies
of it.

Patches:

- [562-uintptr-callbacks.patch](patches/562-uintptr-callbacks.patch):
  [ebitengine/purego#562](https://github.com/ebitengine/purego/pull/562), which calls
  callbacks whose arguments and result are all `uintptr` without reflection or locks.
  Drop it once purego merges it.

To move to another purego commit or tag, from the root of the module:

```sh
go run ./gen purego <ref>
go test ./...
```

This needs git. CI checks that running it with the commit in `UPSTREAM` reproduces this
directory.
