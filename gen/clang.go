package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// targets are the targets the embedded libraries are built for; see
// embedded/update.sh.
var targets = []string{
	"aarch64-apple-macos",
	"x86_64-apple-macos",
	"aarch64-unknown-linux-gnu",
	"x86_64-unknown-linux-gnu",
	"aarch64-pc-windows-msvc",
	"x86_64-pc-windows-msvc",
}

// libcStubs stand in for the libc headers the C API includes, so the headers
// parse for every target with -ffreestanding and no target sysroot.
var libcStubs = map[string]string{
	"string.h": "#include <stddef.h>\nsize_t strlen(const char *);\n",
	"assert.h": "#define assert(x) ((void)0)\n#define static_assert _Static_assert\n",
}

// clang runs clang over `#include <wasmtime.h>` plus extra source.
type clang struct {
	include string
	stubs   string
}

func newClang(include string) (*clang, error) {
	stubs, err := os.MkdirTemp("", "gen-stubs")
	if err != nil {
		return nil, err
	}
	for name, src := range libcStubs {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(src), 0o644); err != nil {
			return nil, err
		}
	}
	return &clang{include: include, stubs: stubs}, nil
}

func (c *clang) close() { os.RemoveAll(c.stubs) }

// run runs clang with args over the headers plus extra, for target if set.
func (c *clang) run(target, extra string, args ...string) ([]byte, error) {
	src, err := os.CreateTemp("", "gen-*.c")
	if err != nil {
		return nil, err
	}
	defer os.Remove(src.Name())
	if _, err := src.WriteString("#include <wasmtime.h>\n" + extra); err != nil {
		return nil, err
	}
	if err := src.Close(); err != nil {
		return nil, err
	}

	cmdArgs := []string{"-ffreestanding", "-I", c.stubs, "-I", c.include}
	if target != "" {
		cmdArgs = append(cmdArgs, "-target", target)
	}
	cmdArgs = append(append(cmdArgs, args...), src.Name())

	var stderr bytes.Buffer
	cmd := exec.Command("clang", cmdArgs...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if target != "" {
			return nil, fmt.Errorf("clang failed for %s: %w\n%s", target, err, stderr.Bytes())
		}
		return nil, fmt.Errorf("clang failed: %w\n%s", err, stderr.Bytes())
	}
	return out, nil
}

// node is the part of a node of clang's JSON AST the generator reads.
type node struct {
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	StorageClass string `json:"storageClass"`
	Inline       bool   `json:"inline"`
	Type         struct {
		QualType string `json:"qualType"`
	} `json:"type"`
	Inner []node `json:"inner"`
}

// ast returns the top-level declarations of the translation unit.
func (c *clang) ast(target, extra string) ([]node, error) {
	out, err := c.run(target, extra, "-Xclang", "-ast-dump=json", "-fsyntax-only")
	if err != nil {
		return nil, err
	}
	var tu node
	if err := json.Unmarshal(out, &tu); err != nil {
		return nil, fmt.Errorf("parsing clang AST: %w", err)
	}
	return tu.Inner, nil
}

var macroRE = regexp.MustCompile(`(?m)^#define (WAS[MI]\w*) \S`)

// macros returns the names of the object-like macros of the C API that
// expand to something.
func (c *clang) macros() ([]string, error) {
	out, err := c.run("", "", "-E", "-dM")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, m := range macroRE.FindAllSubmatch(out, -1) {
		names = append(names, string(m[1]))
	}
	return names, nil
}

var arrayRE = regexp.MustCompile(`^char\[(\d+)\]$`)

// evaluate evaluates the non-negative integer constant expressions exprs for
// every target and returns their values, failing if the targets disagree.
//
// Each expression becomes the length of an array, whose type clang reports
// with the length evaluated: `char gen_0[(expr) + 1]`.
func (c *clang) evaluate(exprs []string) ([]int, error) {
	if len(exprs) == 0 {
		return nil, nil
	}
	var decls strings.Builder
	for i, e := range exprs {
		fmt.Fprintf(&decls, "extern char gen_%d[(%s) + 1];\n", i, e)
	}

	var first []int
	for _, target := range targets {
		nodes, err := c.ast(target, decls.String())
		if err != nil {
			return nil, err
		}
		vals := make([]int, len(exprs))
		for _, n := range nodes {
			idx, ok := strings.CutPrefix(n.Name, "gen_")
			if n.Kind != "VarDecl" || !ok {
				continue
			}
			i, err := strconv.Atoi(idx)
			m := arrayRE.FindStringSubmatch(n.Type.QualType)
			if err != nil || m == nil {
				return nil, fmt.Errorf("unexpected declaration %s of type %s", n.Name, n.Type.QualType)
			}
			length, _ := strconv.Atoi(m[1])
			vals[i] = length - 1
		}
		if first == nil {
			first = vals
			continue
		}
		for i, e := range exprs {
			if first[i] != vals[i] {
				return nil, fmt.Errorf("%s is %d on %s but %d on %s", e, first[i], targets[0], vals[i], target)
			}
		}
	}
	return first, nil
}

// function is the prototype of a C function.
type function struct {
	ret    string
	params []string
}

// headers is what the generator needs from the C API headers.
type headers struct {
	functions map[string]function
	typedefs  map[string]bool
	consts    map[string]bool // enum constants and macros
}

func parseHeaders(c *clang) (*headers, error) {
	h := &headers{
		functions: map[string]function{},
		typedefs:  map[string]bool{},
		consts:    map[string]bool{},
	}
	nodes, err := c.ast("", "")
	if err != nil {
		return nil, err
	}

	isAPI := func(name string) bool {
		return strings.HasPrefix(name, "wasm") || strings.HasPrefix(name, "wasi")
	}
	var walk func([]node)
	walk = func(nodes []node) {
		for _, n := range nodes {
			switch n.Kind {
			case "EnumDecl":
				walk(n.Inner)
			case "EnumConstantDecl":
				if strings.HasPrefix(n.Name, "WASM") || strings.HasPrefix(n.Name, "WASI") {
					h.consts[n.Name] = true
				}
			case "TypedefDecl":
				if isAPI(n.Name) {
					h.typedefs[n.Name] = true
				}
			case "FunctionDecl":
				if !isAPI(n.Name) || n.StorageClass == "static" || n.Inline {
					continue
				}
				var params []string
				for _, p := range n.Inner {
					if p.Kind == "ParmVarDecl" {
						params = append(params, p.Type.QualType)
					}
				}
				ret, _, _ := strings.Cut(n.Type.QualType, "(")
				h.functions[n.Name] = function{ret: strings.TrimSpace(ret), params: params}
			}
		}
	}
	walk(nodes)

	macros, err := c.macros()
	if err != nil {
		return nil, err
	}
	for _, m := range macros {
		h.consts[m] = true
	}
	return h, nil
}
