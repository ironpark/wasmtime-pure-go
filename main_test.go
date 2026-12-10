package wasmtime

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if path, ok := os.LookupEnv(setLibraryPathChildEnv); ok {
		os.Exit(setLibraryPathChild(path))
	}

	if err := LoadError(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
