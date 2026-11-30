#!/usr/bin/env python3
"""Generates the Go side of the Wasmtime C API from its headers:

  - ffi_bindings.go: purego declarations for every C function referenced by
    the Go sources of the wasmtime package.
  - ffi_consts.go: the value of every C enum constant or macro referenced by
    the Go sources.
  - ffi_layout.go: compile-time assertions that every Go mirror of a C type
    in the package (a struct, or an alias of a scalar) has the size and
    alignment of the C type, and that each named field has the offset and
    size of the C field of the same name.

Everything is read from clang's JSON AST of the headers, so the generated code
always matches the headers of the release being bound. Sizes, offsets and
constants are evaluated by clang for every supported target, and generation
fails if the targets disagree or a Go mirror names a field C doesn't have.

Usage: gen_bindings.py [wasmtime-c-api-include-dir] [package-dir]

The include directory defaults to gen/include, the headers of the release
matching embedded.Version, which embedded/update.sh keeps up to date.
Requires clang.
"""
import json
import os
import re
import subprocess
import sys
import tempfile

# C scalar typedefs and their Go equivalents.
SCALARS = {
    "void": None,
    "bool": "bool",
    "size_t": "uintptr",
    "int": "int32",
    "int32_t": "int32",
    "int64_t": "int64",
    "uint8_t": "uint8",
    "uint32_t": "uint32",
    "uint64_t": "uint64",
    "float": "float32",
    "double": "float64",
    "float32_t": "float32",
    "float64_t": "float64",
    "wasm_memory_pages_t": "uint32",
    "wasm_table_size_t": "uint32",
    "wasm_externkind_t": "uint8",
    "wasm_valkind_t": "wasm_valkind_t",
    "wasm_mutability_t": "wasm_mutability_t",
    "wasmtime_strategy_t": "wasmtime_strategy_t",
    "wasmtime_opt_level_t": "wasmtime_opt_level_t",
    "wasmtime_profiling_strategy_t": "wasmtime_profiling_strategy_t",
    "wasmtime_regalloc_algorithm_t": "uint8",
    "wasmtime_trap_code_t": "uint8",
}

# Sizes of the Go types SCALARS maps C typedefs to, to check the mapping.
GO_SIZES = {
    "bool": 1, "uint8": 1, "int32": 4, "uint32": 4, "float32": 4,
    "int64": 8, "uint64": 8, "float64": 8, "uintptr": 8,
}

# Pointee types that are plain bytes.
BYTES = {"uint8_t", "byte_t", "wasm_byte_t", "char"}

# Parameters that must be nullable C strings, so they are passed as *byte
# (see cString in ffi.go) instead of a Go string.
NULLABLE_STRINGS = {("wasmtime_config_cache_config_load", 1)}

# Typedef aliases of struct types declared in ffi.go.
ALIASES = {"wasm_name_t": "wasm_byte_vec_t", "wasm_message_t": "wasm_byte_vec_t"}

# Targets the embedded libraries are built for; see embedded/update.sh.
TARGETS = [
    "aarch64-apple-macos",
    "x86_64-apple-macos",
    "aarch64-unknown-linux-gnu",
    "x86_64-unknown-linux-gnu",
    "aarch64-pc-windows-msvc",
    "x86_64-pc-windows-msvc",
]

# Stand-ins for the libc headers the C API includes, so the headers parse for
# every target with -ffreestanding and no target sysroot.
LIBC_STUBS = {
    "string.h": "#include <stddef.h>\nsize_t strlen(const char *);\n",
    "assert.h": "#define assert(x) ((void)0)\n#define static_assert _Static_assert\n",
}

GENERATED = {"ffi_bindings.go", "ffi_consts.go", "ffi_layout.go"}


class Clang:
    """Runs clang over `#include <wasmtime.h>` plus extra source."""

    def __init__(self, include):
        self.include = include
        self.stubs = tempfile.mkdtemp()
        for name, src in LIBC_STUBS.items():
            with open(os.path.join(self.stubs, name), "w") as f:
                f.write(src)

    def run(self, args, extra="", target=None):
        with tempfile.NamedTemporaryFile("w", suffix=".c", delete=False) as f:
            f.write("#include <wasmtime.h>\n" + extra)
            src = f.name
        cmd = ["clang", "-ffreestanding", "-I", self.stubs, "-I", self.include]
        if target:
            cmd += ["-target", target]
        try:
            res = subprocess.run(cmd + args + [src], capture_output=True, text=True)
        finally:
            os.unlink(src)
        if res.returncode != 0:
            sys.exit(f"clang failed{f' for {target}' if target else ''}:\n{res.stderr}")
        return res.stdout

    def ast(self, extra="", target=None):
        return json.loads(self.run(["-Xclang", "-ast-dump=json", "-fsyntax-only"], extra, target))

    def macros(self):
        out = self.run(["-E", "-dM"])
        return {m.group(1) for m in re.finditer(r"^#define (WAS[MI]\w*) \S", out, re.M)}

    def evaluate(self, exprs):
        """Evaluates the non-negative integer constant expressions `exprs` for
        every target and returns their values, failing if targets disagree.

        Each expression becomes the length of an array, whose type clang
        reports with the length evaluated: `char gen_0[(expr) + 1]`.
        """
        if not exprs:
            return []
        decls = "".join(f"extern char gen_{i}[({e}) + 1];\n" for i, e in enumerate(exprs))
        per_target = {}
        for target in TARGETS:
            vals = [None] * len(exprs)
            for node in self.ast(decls, target)["inner"]:
                name = node.get("name", "")
                if node.get("kind") == "VarDecl" and name.startswith("gen_"):
                    n = re.fullmatch(r"char\[(\d+)\]", node["type"]["qualType"])
                    vals[int(name[4:])] = int(n.group(1)) - 1
            per_target[target] = vals
        first = per_target[TARGETS[0]]
        for target, vals in per_target.items():
            for e, a, b in zip(exprs, first, vals):
                if a != b:
                    sys.exit(f"{e} is {a} on {TARGETS[0]} but {b} on {target}")
        return first


def parse_headers(clang):
    fns, typedefs, enum_consts = {}, set(), set()

    def walk(nodes):
        for node in nodes:
            kind = node.get("kind")
            name = node.get("name", "")
            if kind == "EnumDecl":
                walk(node.get("inner", []))
            elif kind == "EnumConstantDecl" and name.startswith(("WASM", "WASI")):
                enum_consts.add(name)
            elif kind == "TypedefDecl" and name.startswith(("wasm", "wasi")):
                typedefs.add(name)
            elif kind == "FunctionDecl" and name.startswith(("wasm", "wasi")):
                if node.get("storageClass") == "static" or node.get("inline"):
                    continue
                params = [
                    p["type"]["qualType"]
                    for p in node.get("inner", [])
                    if p["kind"] == "ParmVarDecl"
                ]
                ret = node["type"]["qualType"].split("(")[0].strip()
                fns[name] = (ret, params)

    walk(clang.ast()["inner"])
    return fns, typedefs, enum_consts | clang.macros()


def go_type(c, next_param=None):
    c = c.replace("const ", "").replace("struct ", "").strip()
    if "(*)" in c or c.endswith("_callback_t") or c.endswith("_destructor_t"):
        return "uintptr"  # function pointers are passed as callback addresses
    c = re.sub(r"\s*\*\s*const\s*\*", " **", c)
    c = re.sub(r"\s+", " ", c).replace(" *", "*").strip()
    stars = len(c) - len(c.rstrip("*"))
    base = c.rstrip("*").strip()
    base = ALIASES.get(base, base)
    if stars == 0:
        if base in SCALARS:
            return SCALARS[base]
        return base  # struct passed by value
    if base == "void":
        return "uintptr" if stars == 1 else "*" * (stars - 1) + "uintptr"
    if base == "char" and stars == 1:
        # `const char *` paired with a length is a byte buffer, otherwise it is
        # a null-terminated string that purego converts for us.
        return "*byte" if next_param == "size_t" else "string"
    if base in BYTES:
        return "*" * stars + "byte"
    if base in SCALARS:
        return "*" * stars + SCALARS[base]
    return "*" * stars + base


def go_signature(name, ret, params):
    args = []
    for i, p in enumerate(params):
        nxt = params[i + 1].replace("const ", "").strip() if i + 1 < len(params) else None
        t = "*byte" if (name, i) in NULLABLE_STRINGS else go_type(p, nxt)
        args.append(f"a{i} {t}")
    r = go_type(ret)
    return f"func({', '.join(args)})" + (f" {r}" if r else "")


def read_sources(pkg):
    """Returns the package's Go sources, generated files excluded."""
    srcs = {}
    for name in sorted(os.listdir(pkg)):
        if name.endswith(".go") and name not in GENERATED:
            with open(os.path.join(pkg, name)) as f:
                srcs[name] = f.read()
    return srcs


def strip_comments_and_strings(src):
    # Drop comments and string literals so documentation and symbol names
    # bound by hand do not pull in bindings.
    src = re.sub(r"//.*", "", src)
    return re.sub(r'"(?:[^"\\\n]|\\.)*"', '""', src)


def go_mirrors(srcs, typedefs):
    """Finds the Go declarations of C types: {name: fields} for structs, with
    fields a list of named fields, and {name: None} for other types. Opaque
    types, declared as `struct{ _ [0]byte }`, are left out."""
    mirrors = {}
    for src in srcs.values():
        src = re.sub(r"//.*", "", src)
        # gofmt puts the fields of non-empty structs on their own lines.
        for m in re.finditer(r"^(?:type )?\t?(\w+) struct \{\n(.*?)^\t?\}", src, re.M | re.S):
            if m.group(1) not in typedefs:
                continue
            fields = []
            for line in m.group(2).splitlines():
                names = re.match(r"\s*((?:\w+\s*,\s*)*\w+)\s+\S", line)
                if names:
                    fields += [n for n in re.split(r"\s*,\s*", names.group(1)) if n != "_"]
            mirrors[m.group(1)] = fields
        for m in re.finditer(r"^(?:type )?\t?(\w+)\s+=?\s*[\w.\[\]*]+\s*$", src, re.M):
            if m.group(1) in typedefs:
                mirrors[m.group(1)] = None
    return mirrors


def gen_bindings(pkg, srcs, fns):
    ident = re.compile(r"\b(wasm[a-z0-9_]*|wasi[a-z0-9_]*)\b")
    used = set()
    for src in srcs.values():
        used |= {m for m in ident.findall(strip_comments_and_strings(src)) if m in fns}

    lines = ["// Code generated by gen/gen_bindings.py; DO NOT EDIT.", "", "package wasmtime", "", "var ("]
    for name in sorted(used):
        lines.append(f"\t{name} {go_signature(name, *fns[name])}")
    lines += ["", ")", "", "var ("]
    for name in sorted(used):
        lines.append(f'\t_ = bind(&{name}, "{name}")')
    lines += [")", ""]
    write(pkg, "ffi_bindings.go", lines)
    return len(used)


def gen_consts(pkg, srcs, clang, consts):
    ident = re.compile(r"\b(WAS[MI][A-Z0-9_]*)\b")
    used = set()
    for src in srcs.values():
        used |= {m for m in ident.findall(strip_comments_and_strings(src)) if m in consts}
    used = sorted(used)
    values = clang.evaluate(used)

    lines = [
        "// Code generated by gen/gen_bindings.py; DO NOT EDIT.",
        "",
        "package wasmtime",
        "",
        "// Values of the C enum constants and macros used by this package.",
        "const (",
    ]
    lines += [f"\t{name} = {value}" for name, value in zip(used, values)]
    lines += [")", ""]
    write(pkg, "ffi_consts.go", lines)
    return len(used)


def gen_layout(pkg, srcs, clang, typedefs):
    mirrors = go_mirrors(srcs, typedefs)

    # Check the Go types SCALARS maps C typedefs to while at it.
    scalars = sorted(t for t, g in SCALARS.items() if g in GO_SIZES and t in typedefs)
    exprs = [f"sizeof({t})" for t in scalars]
    checks = []  # (go expression, index into exprs, description)
    for name in sorted(mirrors):
        fields = mirrors[name]
        zero = f"{name}{{}}" if fields is not None else f"*new({name})"
        checks.append((f"unsafe.Sizeof({zero})", len(exprs), f"sizeof({name})"))
        exprs.append(f"sizeof({name})")
        checks.append((f"unsafe.Alignof({zero})", len(exprs), f"alignof({name})"))
        exprs.append(f"_Alignof({name})")
        for field in fields or []:
            checks.append((f"unsafe.Offsetof({zero}.{field})", len(exprs), f"offsetof({name}, {field})"))
            exprs.append(f"offsetof({name}, {field})")
            checks.append((f"unsafe.Sizeof({zero}.{field})", len(exprs), f"sizeof({name}.{field})"))
            exprs.append(f"sizeof((({name} *)0)->{field})")
    values = clang.evaluate(exprs)

    for t, size in zip(scalars, values):
        if GO_SIZES[SCALARS[t]] != size:
            sys.exit(f"SCALARS maps {t} to {SCALARS[t]}, but sizeof({t}) is {size}")

    lines = [
        "// Code generated by gen/gen_bindings.py; DO NOT EDIT.",
        "",
        "//go:build amd64 || arm64",
        "",
        "package wasmtime",
        "",
        'import "unsafe"',
        "",
        "// Compile-time checks that the Go mirrors of C types match the C layout of",
        "// the Wasmtime release being bound. A failing check reads as a mismatched",
        "// array length or an overflowing constant on the line of the check.",
        "var (",
    ]
    for go, i, desc in checks:
        lines.append(f"\t_ [0]struct{{}} = [{go} - {values[i]}]struct{{}}{{}} // {desc} == {values[i]}")
    lines += [")", ""]
    write(pkg, "ffi_layout.go", lines)
    return len(mirrors)


def write(pkg, name, lines):
    out = os.path.join(pkg, name)
    with open(out, "w") as f:
        f.write("\n".join(lines))
    subprocess.run(["gofmt", "-w", out], check=True)


def main():
    here = os.path.dirname(os.path.abspath(__file__))
    include = sys.argv[1] if len(sys.argv) > 1 else os.path.join(here, "include")
    pkg = sys.argv[2] if len(sys.argv) > 2 else os.path.dirname(here)

    clang = Clang(include)
    fns, typedefs, consts = parse_headers(clang)
    srcs = read_sources(pkg)
    print(f"bound {gen_bindings(pkg, srcs, fns)} functions")
    print(f"generated {gen_consts(pkg, srcs, clang, consts)} constants")
    print(f"checked the layout of {gen_layout(pkg, srcs, clang, typedefs)} types")


if __name__ == "__main__":
    main()
