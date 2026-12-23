package paths

import (
	"path/filepath"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestResolveHome(t *testing.T) {
	h, err := Resolve(env(map[string]string{"TBOX_HOME": "/x/tb", "HOME": "/h"}))
	if err != nil || string(h) != "/x/tb" {
		t.Fatalf("TBOX_HOME: got %q, %v", h, err)
	}
	h, err = Resolve(env(map[string]string{"HOME": "/h"}))
	if err != nil || string(h) != filepath.Join("/h", ".tariboy-next") {
		t.Fatalf("HOME fallback: got %q, %v", h, err)
	}
	if _, err = Resolve(env(nil)); err == nil {
		t.Fatal("expected error when neither is set")
	}
}

func TestHomeSubdirs(t *testing.T) {
	h := Home("/r")
	cases := map[string]string{
		h.ImagesDir():                  "/r/images",
		h.RunRoot():                    "/r/run",
		h.RunDir("sha256:ab", "codex"): "/r/run/sha256:ab/codex",
		h.StoresDir():                  "/r/stores",
		h.StoreWorkdir().StoresDir():   "/r/modules/stores/workdir/stores",
		h.CacheDir():                   "/r/cache",
		h.SourcesDir():                 "/r/sources",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}

func TestSharedBase(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"HOME": "/h", "TARIBOY_BASE_DIR": "/shared"}
	if h, err := Resolve(env(vars)); err != nil || h.ImagesDir() != "/shared/images" || h.RunHome(env(vars)).RunRoot() != "/shared/tbox/run" {
		t.Fatalf("shared base: %s %v", h, err)
	}
	vars["TBOX_HOME"] = "/private"
	if h, err := Resolve(env(vars)); err != nil || h.ImagesDir() != "/private/images" || h.RunHome(env(vars)).RunRoot() != "/private/run" {
		t.Fatalf("explicit isolation: %s %v", h, err)
	}
}
