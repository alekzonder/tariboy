// Package release discovers and verifies next server distributions.
package release

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	gover "go/version"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/internal/version"
)

const (
	repository  = "alekzonder/tariboy"
	maxMetadata = 64 << 10
	maxArchive  = 128 << 20
)

var Programs = [4]string{"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"}

var numeric = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func Valid(v string) bool { return numeric.MatchString(v) && Compare(v, "0.900.0") >= 0 }

// Compare orders canonical numeric triples without integer overflow.
func Compare(a, b string) int { return gover.Compare("go"+a, "go"+b) }

func Latest(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	best := ""
	for page := 1; ; page++ {
		url := fmt.Sprintf("https://api.github.com/repos/"+repository+"/releases?per_page=100&page=%d", page)
		data, more, err := get(ctx, url, 16<<20)
		if err != nil {
			return "", err
		}
		var releases []struct {
			Tag               string `json:"tag_name"`
			Draft, Prerelease bool
		}
		if err := json.Unmarshal(data, &releases); err != nil {
			return "", err
		}
		if releases == nil {
			return "", fmt.Errorf("invalid GitHub releases response")
		}
		for _, r := range releases {
			v, ok := strings.CutPrefix(r.Tag, "next-v")
			if ok && r.Prerelease && !r.Draft && Valid(v) && Compare(v, best) > 0 {
				best = v
			}
		}
		if !more {
			break
		}
	}
	if best == "" {
		return "", fmt.Errorf("no next release found")
	}
	return best, nil
}

func archiveName(v, platform string) string { return "tariboy_" + v + "_" + platform + ".tar.gz" }

func platformFor(v string) (string, error) {
	if !Valid(v) {
		return "", fmt.Errorf("invalid next version %q", v)
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if runtime.GOOS != "linux" || arch == "" {
		return "", fmt.Errorf("unsupported next platform %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return "linux-" + arch, nil
}

func Download(ctx context.Context, v, dir string) error {
	platform, err := platformFor(v)
	if err != nil {
		return err
	}
	base := "https://github.com/" + repository + "/releases/download/next-v" + v + "/"
	for _, name := range []string{"SHA256SUMS", "release.json", archiveName(v, platform)} {
		limit := maxMetadata
		if strings.HasSuffix(name, ".tar.gz") {
			limit = maxArchive
		}
		data, _, err := get(ctx, base+name, limit)
		if err != nil {
			return err
		}
		if err := writeNew(filepath.Join(dir, name), 0600, bytes.NewReader(data)); err != nil {
			return err
		}
	}
	return nil
}

func get(ctx context.Context, url string, limit int) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", version.UserAgent())
	client := http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) >= 10 {
			return fmt.Errorf("invalid release redirect")
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("GET %s: HTTP %d", url, res.StatusCode)
	}
	data, err := bounded(res.Body, limit)
	return data, strings.Contains(res.Header.Get("Link"), `rel="next"`), err
}

func bounded(r io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(data) > limit {
		return nil, fmt.Errorf("release data exceeds %d bytes", limit)
	}
	return data, err
}

func writeNew(path string, mode os.FileMode, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
