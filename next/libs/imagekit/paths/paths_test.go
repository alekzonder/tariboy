package paths

import (
	"testing"
)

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
