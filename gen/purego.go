package main

import (
	"bytes"
	"fmt"
	"go/format"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	puregoRepo   = "https://github.com/ebitengine/purego.git"
	puregoModule = "github.com/ebitengine/purego"
)

// puregoOwn are the files of internal/purego that are not vendored from
// purego, relative to it.
var puregoOwn = []string{"README.md", "UPSTREAM", "patches", "unsupported.go", "upstream_unix.go"}

// puregoSkip are patterns of the parts of purego that are not vendored,
// relative to the root of purego.
var puregoSkip = []string{
	// Never used. gen.go only runs wincallback.go, the generator of
	// zcallback_*.s, which does not build.
	".git", ".github", "cstrings", "examples", "gen.go", "internal/buildtest",
	"internal/testlib", "objc", "testdata",

	// State there must be one of in a process: fakecgo sets up the runtime
	// for C calls without cgo, and the dl* functions are assembly stubs with
	// global names. They come from github.com/ebitengine/purego itself, which
	// upstream_unix.go imports, so that a program can also use purego, or
	// other copies of it.
	"cgo.go", "nocgo*.go", "dlerror.go", "dlfcn*", "internal/cgo", "internal/fakecgo",
}

// puregoPrefix is prepended to the global symbols of the copy, so that they
// do not collide with those of purego in the same program.
const puregoPrefix = "wasmtimepurego_"

// syncPurego replaces internal/purego of the package in pkg with purego at
// ref, a commit or tag, with the patches in internal/purego/patches applied
// in name order, and trimmed to the files that build on the supported
// platforms.
func syncPurego(ref, pkg string) error {
	dst := filepath.Join(pkg, "internal", "purego")
	out, err := goCmd(pkg, nil, "list", "-m", "-f", "{{.Path}}")
	if err != nil {
		return err
	}
	module := strings.TrimSpace(out) + "/internal/purego"

	src, err := os.MkdirTemp("", "gen-purego")
	if err != nil {
		return err
	}
	defer os.RemoveAll(src)
	if _, err := git("", "clone", "--quiet", "--filter=blob:none", puregoRepo, src); err != nil {
		return err
	}
	if _, err := git(src, "checkout", "--quiet", "--detach", ref); err != nil {
		return err
	}
	commit, err := git(src, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	patches, err := filepath.Glob(filepath.Join(dst, "patches", "*.patch"))
	if err != nil {
		return err
	}
	slices.Sort(patches)
	for _, p := range patches {
		abs, err := filepath.Abs(p)
		if err != nil {
			return err
		}
		if _, err := git(src, "apply", abs); err != nil {
			return fmt.Errorf("applying %s: %w", filepath.Base(p), err)
		}
	}

	if err := clearVendored(dst); err != nil {
		return err
	}
	vendored, err := copyPurego(src, dst, module)
	if err != nil {
		return err
	}
	used, err := puregoFiles(pkg, dst)
	if err != nil {
		return err
	}
	for _, f := range vendored {
		if !used[f] && filepath.Base(f) != "LICENSE" {
			if err := os.Remove(f); err != nil {
				return err
			}
		}
	}
	if err := removeEmptyDirs(dst); err != nil {
		return err
	}
	if err := renameGlobals(dst); err != nil {
		return err
	}
	upstream := fmt.Sprintf("%s %s\n", puregoModule, commit)
	return os.WriteFile(filepath.Join(dst, "UPSTREAM"), []byte(upstream), 0o644)
}

// clearVendored removes everything from dst but the package's own files.
func clearVendored(dst string) error {
	entries, err := os.ReadDir(dst)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range entries {
		if !slices.Contains(puregoOwn, e.Name()) {
			if err := os.RemoveAll(filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyPurego copies the source files of purego in src to dst, importing its
// packages from module instead, and returns the paths of the copies.
func copyPurego(src, dst, module string) ([]string, error) {
	var copied []string
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if slices.ContainsFunc(puregoSkip, func(p string) bool { m, _ := slashpath.Match(p, rel); return m }) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if d.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, "_test.go") ||
			strings.HasSuffix(name, ".md") || name == "go.mod" || name == "go.sum" {
			return nil
		}
		if dir := filepath.Dir(rel); dir == "." && slices.Contains(puregoOwn, name) {
			return fmt.Errorf("purego has a file %s, which internal/purego keeps for itself", name)
		}

		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".go") {
			b = bytes.ReplaceAll(b, []byte(`"`+puregoModule), []byte(`"`+module))
			if b, err = format.Source(b); err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
		}
		out := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		copied = append(copied, out)
		return os.WriteFile(out, b, 0o644)
	})
	return copied, err
}

var includeRE = regexp.MustCompile(`(?m)^#include "(\w+\.h)"`)

// puregoFiles returns the paths of the files of the packages in dst that a
// build of the package in pkg uses on a supported platform, with or without
// cgo, before and after Go 1.29 replaces fakecgo with runtime/cgo.
func puregoFiles(pkg, dst string) (map[string]bool, error) {
	absDst, err := filepath.Abs(dst)
	if err != nil {
		return nil, err
	}
	const tmpl = `{{.Dir}}{{range .GoFiles}} {{.}}{{end}}{{range .CgoFiles}} {{.}}{{end}}` +
		`{{range .SFiles}} {{.}}{{end}}{{range .HFiles}} {{.}}{{end}}`

	used := map[string]bool{}
	var headers []string
	for _, p := range platforms {
		for _, cgo := range []string{"0", "1"} {
			for _, tags := range []string{"", "go1.29"} {
				env := []string{"GOOS=" + p.goos, "GOARCH=" + p.goarch, "CGO_ENABLED=" + cgo}
				out, err := goCmd(pkg, env, "list", "-deps", "-tags="+tags, "-f", tmpl, ".")
				if err != nil {
					return nil, err
				}
				for line := range strings.Lines(out) {
					dir, files, _ := strings.Cut(strings.TrimSpace(line), " ")
					if !strings.HasPrefix(dir+string(filepath.Separator), absDst+string(filepath.Separator)) {
						continue
					}
					for f := range strings.FieldsSeq(files) {
						path := filepath.Join(dir, f)
						if strings.HasSuffix(f, ".h") {
							headers = append(headers, path)
						} else {
							used[path] = true
						}
					}
				}
			}
		}
	}

	// go list reports every header of a package; keep those that a used
	// assembly file includes.
	for path := range used {
		if !strings.HasSuffix(path, ".s") {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		for _, m := range includeRE.FindAllSubmatch(b, -1) {
			h := filepath.Join(filepath.Dir(path), string(m[1]))
			if slices.Contains(headers, h) {
				used[h] = true
			}
		}
	}

	// Map back to the paths in dst, which may be relative.
	rel := map[string]bool{}
	for path := range used {
		r, err := filepath.Rel(absDst, path)
		if err != nil {
			return nil, err
		}
		rel[filepath.Join(dst, r)] = true
	}
	return rel, nil
}

var (
	// asmGlobalRE matches the definition of a symbol without a package in
	// assembly, which the linker sees under that name in every package.
	asmGlobalRE = regexp.MustCompile(`(?m)^(?:TEXT|GLOBL|DATA)\s+([A-Za-z_]\w*)(?:<>)?\(SB\)`)
	// linknameGlobalRE matches a go:linkname to a symbol without a package.
	linknameGlobalRE = regexp.MustCompile(`(?m)^//go:linkname\s+\S+\s+([A-Za-z_]\w*)\s*$`)
)

// renameGlobals prefixes with puregoPrefix the symbols without a package
// that the files of the package in dir define in assembly or link to by
// name, in every file of the package.
func renameGlobals(dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.[gs]*"))
	if err != nil {
		return err
	}
	srcs := map[string][]byte{}
	names := map[string]bool{}
	for _, f := range files {
		if !strings.HasSuffix(f, ".go") && !strings.HasSuffix(f, ".s") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		srcs[f] = b
		for _, re := range []*regexp.Regexp{asmGlobalRE, linknameGlobalRE} {
			for _, m := range re.FindAllSubmatch(b, -1) {
				names[string(m[1])] = true
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	sorted := slices.Sorted(maps.Keys(names))
	re := regexp.MustCompile(`\b(` + strings.Join(sorted, "|") + `)\b`)
	for f, b := range srcs {
		renamed := re.ReplaceAll(b, []byte(puregoPrefix+"$1"))
		if !bytes.Equal(renamed, b) {
			if err := os.WriteFile(f, renamed, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeEmptyDirs(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			dirs = append(dirs, path)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, d := range slices.Backward(dirs) {
		if entries, err := os.ReadDir(d); err == nil && len(entries) == 0 {
			if err := os.Remove(d); err != nil {
				return err
			}
		}
	}
	return nil
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return output(cmd)
}

func goCmd(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	return output(cmd)
}

func output(cmd *exec.Cmd) (string, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w\n%s", strings.Join(cmd.Args, " "), err, stderr.Bytes())
	}
	return strings.TrimSpace(string(out)), nil
}
