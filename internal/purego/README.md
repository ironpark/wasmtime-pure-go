# internal/purego

A copy of [github.com/ebitengine/purego](https://github.com/ebitengine/purego) at the commit in
[UPSTREAM](UPSTREAM), with the patches in [patches](patches) applied. Everything but this
file, `UPSTREAM`, `patches` and `unsupported.go` comes from purego. Don't edit those files:
add a patch instead.

It keeps only the files that the wasmtime package builds on its supported platforms
(darwin, linux and windows on amd64 and arm64, with or without cgo). Everything else is left
out: other platforms, `objc`, `cstrings`, the examples and the tests.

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
