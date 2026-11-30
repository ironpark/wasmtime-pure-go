package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/ulikunitz/xz"
)

const releaseURL = "https://github.com/bytecodealliance/wasmtime/releases/download"

var versionRE = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// update downloads the C API release archives of Wasmtime version, refreshes
// the embedded, compressed shared libraries and the pinned C headers in
// include, bumps embedded.Version and regenerates the bindings.
func update(version, include, pkg string) error {
	if !versionRE.MatchString(version) {
		return fmt.Errorf("version %q is not of the form v51.0.0", version)
	}
	if _, err := exec.LookPath("zstd"); err != nil {
		return errors.New("zstd not found: it compresses the embedded libraries")
	}
	embedded := filepath.Join(pkg, "embedded")

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, p := range platforms {
		wg.Go(func() {
			err := updatePlatform(p, version, embedded, include)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p.name(), err))
				return
			}
			fmt.Printf("updated %s/%s.zst\n", p.name(), p.lib)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}

	if err := bumpVersion(filepath.Join(embedded, "embedded.go"), version); err != nil {
		return err
	}
	return generate(include, pkg)
}

func updatePlatform(p platform, version, embedded, include string) error {
	base := fmt.Sprintf("wasmtime-%s-%s-c-api", version, p.release)
	ext := ".tar.xz"
	if p.goos == "windows" {
		ext = ".zip"
	}
	archive, err := download(fmt.Sprintf("%s/%s/%s%s", releaseURL, version, base, ext))
	if err != nil {
		return err
	}

	// Entries of interest, by path below the archive's top-level directory.
	files := map[string][]byte{}
	keep := func(name string) bool {
		if name == "lib/"+p.lib {
			return true
		}
		return p.name() == headersFrom && strings.HasPrefix(name, "include/") &&
			!strings.HasSuffix(name, ".hh") // C++ API, unused
	}
	if ext == ".zip" {
		err = readZip(archive, base, keep, files)
	} else {
		err = readTarXz(archive, base, keep, files)
	}
	if err != nil {
		return err
	}

	lib, ok := files["lib/"+p.lib]
	if !ok {
		return fmt.Errorf("%s%s has no lib/%s", base, ext, p.lib)
	}
	if p.name() == headersFrom {
		if err := writeHeaders(include, files); err != nil {
			return err
		}
	}

	dir := filepath.Join(embedded, p.name())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	compressed := filepath.Join(dir, p.lib+".zst")
	if err := compress(lib, compressed); err != nil {
		return err
	}
	return writeLibFile(p, embedded, compressed)
}

func download(url string) ([]byte, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// archivePath returns the path of an archive entry below the top-level
// directory base, or false if it's outside it.
func archivePath(name, base string) (string, bool) {
	rel, ok := strings.CutPrefix(path.Clean(name), base+"/")
	return rel, ok && filepath.IsLocal(rel)
}

func readTarXz(archive []byte, base string, keep func(string) bool, files map[string][]byte) error {
	xr, err := xz.NewReader(bufio.NewReader(bytes.NewReader(archive)))
	if err != nil {
		return err
	}
	tr := tar.NewReader(xr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if rel, ok := archivePath(h.Name, base); ok && h.Typeflag == tar.TypeReg && keep(rel) {
			if files[rel], err = io.ReadAll(tr); err != nil {
				return err
			}
		}
	}
}

func readZip(archive []byte, base string, keep func(string) bool, files map[string][]byte) error {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		rel, ok := archivePath(f.Name, base)
		if !ok || !f.Mode().IsRegular() || !keep(rel) {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		files[rel], err = io.ReadAll(r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// writeHeaders replaces the include directory with the include/ entries of
// files.
func writeHeaders(include string, files map[string][]byte) error {
	staging, err := os.MkdirTemp(filepath.Dir(include), ".include-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for name, data := range files {
		rel, ok := strings.CutPrefix(name, "include/")
		if !ok {
			continue
		}
		dst := filepath.Join(staging, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
	}
	if err := os.Chmod(staging, 0o755); err != nil {
		return err
	}
	if err := os.RemoveAll(include); err != nil {
		return err
	}
	return os.Rename(staging, include)
}

// compress compresses lib into dst with the zstd command, which compresses
// the libraries about 12% smaller than github.com/klauspost/compress/zstd
// can. The decoder in load.go allows the 2^27 byte window used.
func compress(lib []byte, dst string) error {
	tmp, err := os.CreateTemp("", "wasmtime-lib-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(lib); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	out, err := exec.Command("zstd", "-19", "--long=27", "-q", "-f", tmp.Name(), "-o", dst).CombinedOutput()
	if err != nil {
		return fmt.Errorf("zstd: %w\n%s", err, out)
	}
	return nil
}

// writeLibFile writes the Go file embedding the compressed library of p.
func writeLibFile(p platform, embedded, compressed string) error {
	data, err := os.ReadFile(compressed)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)

	src := fmt.Sprintf(`// Code generated by go run ./gen update; DO NOT EDIT.

//go:build %s && %s && !wasmtime_noembed

package embedded

import _ "embed"

//go:embed %s/%s.zst
var compressed []byte

// digest identifies the embedded library; see Digest.
const digest = %q

// Name is the platform specific file name of the Wasmtime shared library.
const Name = %q
`, p.goos, p.goarch, p.name(), p.lib, hex.EncodeToString(sum[:])[:16], p.lib)
	return write(embedded, "lib_"+p.name()+".go", src)
}

var versionDeclRE = regexp.MustCompile(`(?m)^const Version = ".*"$`)

func bumpVersion(file, version string) error {
	src, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if !versionDeclRE.Match(src) {
		return fmt.Errorf("%s declares no Version", file)
	}
	src = versionDeclRE.ReplaceAll(src, []byte(fmt.Sprintf("const Version = %q", version)))
	return os.WriteFile(file, src, 0o644)
}
