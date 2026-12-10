package wasmtime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// setLibraryPathChildEnv makes the test binary run setLibraryPathChild
// instead of the tests: loading happens once per process, so the behavior
// before loading is checked in a fresh process.
const setLibraryPathChildEnv = "WASMTIME_PURE_GO_TEST_SET_LIBRARY_PATH"

// setLibraryPathChild calls SetLibraryPath(path), loads the library and
// prints the outcome for TestSetLibraryPath.
func setLibraryPathChild(path string) int {
	if err := SetLibraryPath(path); err != nil {
		fmt.Println("set:", err)
		return 1
	}

	if err := LoadError(); err != nil {
		fmt.Println("load:", err)
		return 2
	}

	fmt.Println("loaded:", LibraryPath())

	if err := SetLibraryPath(filepath.Join(os.TempDir(), "other")); !errors.Is(err, ErrLibraryLoaded) {
		fmt.Println("switch after load:", err)
		return 3
	}

	if err := SetLibraryPath(path); err != nil {
		fmt.Println("same path after load:", err)
		return 4
	}

	return 0
}

func runSetLibraryPathChild(t *testing.T, path, envPath string) (string, int) {
	t.Helper()

	exe, err := os.Executable()
	require.NoError(t, err)

	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), setLibraryPathChildEnv+"="+path, LibraryPathEnv+"="+envPath)
	out, err := cmd.CombinedOutput()

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return string(out), exitErr.ExitCode()
	}
	require.NoError(t, err, string(out))

	return string(out), 0
}

func TestSetLibraryPath(t *testing.T) {
	real := LibraryPath()
	require.NotEmpty(t, real)

	missing := filepath.Join(t.TempDir(), "missing-libwasmtime")

	t.Run("TakesPrecedenceOverEnv", func(t *testing.T) {
		out, code := runSetLibraryPathChild(t, real, missing)
		require.Equal(t, 0, code, out)
		require.Contains(t, out, "loaded: "+real)
	})

	t.Run("PathIsUsed", func(t *testing.T) {
		out, code := runSetLibraryPathChild(t, missing, real)
		require.Equal(t, 2, code, out)
		require.Contains(t, out, missing)
	})

	t.Run("EmptyFallsBackToEnv", func(t *testing.T) {
		out, code := runSetLibraryPathChild(t, "", missing)
		require.Equal(t, 2, code, out)
		require.True(t, strings.Contains(out, missing), out)
	})
}

func TestSetLibraryPathAfterLoad(t *testing.T) {
	require.ErrorIs(t, SetLibraryPath(filepath.Join(t.TempDir(), "lib")), ErrLibraryLoaded)
	// Asking for the current state again is not an error.
	require.NoError(t, SetLibraryPath(libOverride))
}
