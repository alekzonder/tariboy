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
		h.CacheDir():                   "/r/cache",
		h.SourcesDir():                 "/r/sources",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}
