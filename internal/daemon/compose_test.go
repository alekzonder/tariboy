package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func installComposeBinary(t *testing.T, dir string) {
	t.Helper()
	bins, err := storesBinary()
	if err != nil {
		t.Fatal(err)
	}
	const name = "tariboy-module-compose"
	if err := os.Link(filepath.Join(bins, name), filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}
