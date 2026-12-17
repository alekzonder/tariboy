package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func github(t *testing.T, f func(*http.Request, http.Header) string) {
	orig := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = orig })
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" {
			t.Fatalf("insecure URL %s", r.URL)
		}
		h := make(http.Header)
		body := f(r, h)
		code := 200
		if body == "" {
			code = 403
		}
		return &http.Response{Header: h, StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
}

func TestLatest(t *testing.T) {
	second := `[{"tag_name":"next-v0.900.10","prerelease":true}]`
	github(t, func(r *http.Request, h http.Header) string {
		switch r.URL.Query().Get("page") {
		case "1":
			h.Set("Link", `<https://api.github.com/repos/alekzonder/tariboy/releases?per_page=100&page=2>; rel="next"`)
			return `[{"tag_name":"next-v0.900.9","prerelease":true},{"tag_name":"next-v1.0.0","draft":true,"prerelease":true},{"tag_name":"next-v2.0.0","prerelease":false},{"tag_name":"v3.0.0","prerelease":true}]`
		case "2":
			return second
		}
		t.Fatalf("unexpected page %s", r.URL)
		return ""
	})
	if v, err := Latest(t.Context()); err != nil || v != "0.900.10" {
		t.Fatalf("latest %q: %v", v, err)
	}
	second = ""
	if _, err := Latest(t.Context()); err == nil {
		t.Fatal("ignored API failure")
	}
}

func TestVersion(t *testing.T) {
	for _, v := range []string{"0.899.999", "0.900.01", "0.900.2-rc", "1.2", "../1.0.0", "v1.2.3"} {
		if Valid(v) {
			t.Errorf("accepted %q", v)
		}
	}
	if !Valid("0.900.0") || !Valid("1.0.0") {
		t.Fatal("valid version refused")
	}
}

func archive(t *testing.T, last *tar.Header) string {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	w := tar.NewWriter(z)
	if last == nil {
		last = &tar.Header{Name: "tariboy-shim", Mode: 0755, Size: 1}
	}
	for _, h := range []*tar.Header{
		{Name: "tariboy", Mode: 0755, Size: 1},
		{Name: "tariboyd", Mode: 0755, Size: 1},
		{Name: "tariboy-mail", Mode: 0755, Size: 1},
		last,
	} {
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := w.Write([]byte("X")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestArchive(t *testing.T) {
	for _, h := range []*tar.Header{
		{Name: "tariboy", Mode: 0755, Size: 1},
		{Name: "../escape", Mode: 0755, Size: 1},
		{Name: "module", Mode: 0755, Size: 1},
		{Name: "tariboy-shim", Typeflag: tar.TypeSymlink, Linkname: "../escape"},
		{Name: "tariboy-shim", Typeflag: tar.TypeFifo},
	} {
		dir := t.TempDir()
		if err := unpack(strings.NewReader(archive(t, h)), dir); err == nil {
			t.Errorf("accepted %q", h.Name)
		}
		if _, err := os.Lstat(filepath.Join(dir, "../escape")); !os.IsNotExist(err) {
			t.Fatal("escaped staging")
		}
	}
}

func TestDownloadExtract(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("unsupported platform")
	}
	data := archive(t, nil)
	const amd = "tariboy_0.900.0_linux-x86_64.tar.gz"
	const arm = "tariboy_0.900.0_linux-aarch64.tar.gz"
	manifest := fmt.Sprintf(`{"channel":"next","tag":"next-v0.900.0","version":"0.900.0","format":1,"commit":"%040d","archives":{"linux-x86_64":{"name":"%s","size":%d},"linux-aarch64":{"name":"%s","size":%d}}}`, 0, amd, len(data), arm, len(data))
	sums := fmt.Sprintf("%x  release.json\n%x  %s\n%x  %s\n%x  install.sh\n", sha256.Sum256([]byte(manifest)), sha256.Sum256([]byte(data)), amd, sha256.Sum256([]byte(data)), arm, sha256.Sum256(nil))
	github(t, func(r *http.Request, _ http.Header) string {
		switch strings.TrimPrefix(r.URL.String(), "https://github.com/alekzonder/tariboy/releases/download/next-v0.900.0/") {
		case amd, arm:
			return data
		case "release.json":
			return manifest
		case "SHA256SUMS":
			return sums
		}
		return ""
	})
	dir, dest := t.TempDir(), t.TempDir()
	if err := Download(t.Context(), "0.900.0", dir); err != nil {
		t.Fatal(err)
	}
	if err := Extract("0.900.0", dir, dest); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "tariboyd")); err != nil || string(b) != "X" {
		t.Fatalf("bad payload %q %v", b, err)
	}
	for _, bad := range []string{strings.ReplaceAll(sums, fmt.Sprintf("%x", sha256.Sum256([]byte(data))), strings.Repeat("0", 64)), sums[1:], sums + sums} {
		if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err := Extract("0.900.0", dir, t.TempDir()); err == nil {
			t.Fatal("accepted invalid checksums")
		}
	}
	sums = strings.Repeat("x", 1<<20)
	if err := Download(t.Context(), "0.900.0", t.TempDir()); err == nil {
		t.Fatal("accepted oversized checksums")
	}
}
