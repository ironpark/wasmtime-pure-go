#!/usr/bin/env bash
# Downloads the Wasmtime C API release artifacts, refreshes the embedded,
# zstd-compressed shared libraries and the pinned C headers in gen/include,
# bumps Version in embedded.go and regenerates the bindings.
#
# Usage: ./update.sh v51.0.0
set -euo pipefail

version="${1:?usage: $0 <version, e.g. v51.0.0>}"
here="$(cd "$(dirname "$0")" && pwd)"
include="$here/../gen/include"
headers_from=linux_amd64
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fetch() { # <release-target> <goos_goarch> <lib-name>
	local target="$1" plat="$2" name="$3" ext="tar.xz"
	[[ "$target" == *windows* ]] && ext="zip"
	local file="wasmtime-${version}-${target}-c-api"
	curl -sSLf -o "$work/$file.$ext" \
		"https://github.com/bytecodealliance/wasmtime/releases/download/${version}/${file}.${ext}"
	if [[ "$ext" == "zip" ]]; then
		unzip -q -o "$work/$file.$ext" -d "$work"
	else
		tar -C "$work" -xf "$work/$file.$ext"
	fi
	mkdir -p "$here/$plat"
	if [[ "$plat" == "$headers_from" ]]; then
		# The headers are identical in every archive; keep one copy pinned in
		# the repository so C API changes show up in the diff of a bump.
		rm -rf "$include"
		cp -R "$work/$file/include" "$include"
		find "$include" -name '*.hh' -delete # C++ API, unused
	fi
	zstd -19 --long=27 -q -f "$work/$file/lib/$name" -o "$here/$plat/$name.zst"

	local digest
	digest="$(shasum -a 256 "$here/$plat/$name.zst" | cut -c1-16)"
	cat >"$here/lib_${plat}.go" <<GO
//go:build ${plat%_*} && ${plat#*_} && !wasmtime_noembed

package embedded

import _ "embed"

//go:embed ${plat}/${name}.zst
var compressed []byte

// digest identifies the embedded library; see Digest.
const digest = "${digest}"

// Name is the platform specific file name of the Wasmtime shared library.
const Name = "${name}"
GO
	echo "updated $plat/$name.zst"
}

fetch aarch64-macos darwin_arm64 libwasmtime.dylib
fetch x86_64-macos darwin_amd64 libwasmtime.dylib
fetch aarch64-linux linux_arm64 libwasmtime.so
fetch x86_64-linux linux_amd64 libwasmtime.so
fetch x86_64-windows windows_amd64 wasmtime.dll
fetch aarch64-windows windows_arm64 wasmtime.dll

sed -i.bak -E "s/^const Version = \".*\"/const Version = \"${version}\"/" "$here/embedded.go"
rm -f "$here/embedded.go.bak"
python3 "$here/../gen/gen_bindings.py" "$include"
