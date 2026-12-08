package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const testVersion = "1.2.3"

func TestResolveLatestReadsTagFromRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/latest" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		http.Redirect(w, r, "/releases/tag/v9.8.7", http.StatusFound)
	}))
	defer server.Close()

	got, err := resolveLatest(context.Background(), server.Client(), server.URL+"/releases")
	if err != nil {
		t.Fatalf("resolveLatest: %v", err)
	}
	if got != "9.8.7" {
		t.Fatalf("resolved %q, want 9.8.7", got)
	}
}

func TestValidateVersionRejectsUnsafeValues(t *testing.T) {
	for _, bad := range []string{"", "latest", "../etc", "1.2.3/x", ".hidden", "1.2.3 4"} {
		if err := validateVersion(bad); err == nil {
			t.Errorf("validateVersion(%q) accepted an unsafe version", bad)
		}
	}
	if err := validateVersion("0.64.0-rc.1"); err != nil {
		t.Errorf("validateVersion rejected a valid version: %v", err)
	}
}

func TestRunRejectsUnsupportedPlatform(t *testing.T) {
	for _, platform := range [][2]string{{"darwin", "arm64"}, {"linux", "arm"}} {
		err := Run(context.Background(), testOptions(t, t.TempDir(), "", testVersion, platform[0], platform[1]))
		if err == nil || !strings.Contains(err.Error(), "linux-x86_64 and linux-aarch64") {
			t.Fatalf("%s-%s: expected an unsupported-platform error, got %v", platform[0], platform[1], err)
		}
	}
}

func TestRunDownloadsTheArchiveForTheHostArch(t *testing.T) {
	for goarch, archive := range map[string]string{
		"amd64": "tariboy_" + testVersion + "_linux-x86_64.tar.gz",
		"arm64": "tariboy_" + testVersion + "_linux-aarch64.tar.gz",
	} {
		var requested []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested = append(requested, path.Base(r.URL.Path))
			if path.Base(r.URL.Path) == sumsName {
				fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", 64), archive)
				return
			}
			_, _ = w.Write([]byte("not the archive"))
		}))
		err := Run(context.Background(), testOptions(t, managedHome(t, "0.0.1"), server.URL+"/releases", testVersion, "linux", goarch))
		server.Close()
		if err == nil || !strings.Contains(err.Error(), "checksum") {
			t.Fatalf("%s: expected a checksum error for %s, got %v", goarch, archive, err)
		}
		if requested[len(requested)-1] != archive {
			t.Fatalf("%s: downloaded %v, want %s", goarch, requested, archive)
		}
	}
}

func TestRunRejectsUnmanagedInstall(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", "tariboy"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	err := Run(context.Background(), testOptions(t, home, "", testVersion, "linux", "amd64"))
	if err == nil || !strings.Contains(err.Error(), "not a managed installation") {
		t.Fatalf("expected a managed-installation error, got %v", err)
	}
}

func TestRunSkipsWhenAlreadyAtTargetVersion(t *testing.T) {
	home := managedHome(t, testVersion)
	var out bytes.Buffer
	opts := testOptions(t, home, "", testVersion, "linux", "amd64")
	opts.Out = &out

	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "already installed") {
		t.Fatalf("output %q does not report the no-op", out.String())
	}
}

func TestRunFailsOnChecksumMismatch(t *testing.T) {
	home := managedHome(t, "0.0.1")
	archive := buildArchive(t, testVersion)
	base := releaseServer(t, testVersion, archive, strings.Repeat("0", 64))

	err := Run(context.Background(), testOptions(t, home, base, testVersion, "linux", "amd64"))
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected a checksum error, got %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(home, ".local", "lib", "tariboy")); len(entries) != 1 {
		t.Fatalf("staging was not cleaned up: %v", entries)
	}
}

func TestRunInstallsRelease(t *testing.T) {
	requireInstallTools(t)
	home := managedHome(t, "0.0.1")
	archive := buildArchive(t, testVersion)
	sum := sha256.Sum256(archive)
	base := releaseServer(t, testVersion, archive, hex.EncodeToString(sum[:]))

	var out bytes.Buffer
	opts := testOptions(t, home, base, "latest", "linux", "amd64")
	opts.Out = &out
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}

	for name, payload := range map[string]string{"tariboyd": "tariboyd", "tariboy-scripts": "tariboy-scripts", "tscripts": "tariboy-scripts", "tbox": "tbox"} {
		link, err := os.Readlink(filepath.Join(home, ".local", "bin", name))
		if err != nil {
			t.Fatalf("read %s link: %v", name, err)
		}
		want := filepath.Join(home, ".local", "lib", "tariboy", testVersion, payload)
		if link != want {
			t.Fatalf("%s -> %q, want %q", name, link, want)
		}
	}
	// The scripts module is a payload file beside tariboyd, where the daemon
	// discovers it, and has no managed link: it is not a user command.
	module := filepath.Join(home, ".local", "lib", "tariboy", testVersion, "tariboy-module-scripts")
	if info, err := os.Stat(module); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("module executable %s: %v", module, err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".local", "bin", "tariboy-module-scripts")); !os.IsNotExist(err) {
		t.Fatalf("the module must have no managed link, Lstat error: %v", err)
	}
	installed, err := os.ReadFile(filepath.Join(home, ".local", "lib", "tariboy", testVersion, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	if strings.TrimSpace(string(installed)) != testVersion {
		t.Fatalf("installed VERSION %q, want %q", installed, testVersion)
	}
	entries, err := os.ReadDir(filepath.Join(home, ".local", "lib", "tariboy"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".stage-") {
			t.Fatalf("staging directory %q was left behind", entry.Name())
		}
	}
}

// addRelease publishes one more release directory without moving the links.
func addRelease(t *testing.T, home, version string) {
	t.Helper()
	release := filepath.Join(home, ".local", "lib", "tariboy", version)
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(release, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func releaseNames(t *testing.T, home string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, ".local", "lib", "tariboy"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestCleanupKeepsActiveAndNewestReleases(t *testing.T) {
	home := managedHome(t, "0.1.0")
	for _, v := range []string{"0.2.0", "0.3.0", "0.9.0", "0.10.0", "0.11.0", "0.12.0"} {
		addRelease(t, home, v)
	}
	root := filepath.Join(home, ".local", "lib", "tariboy")
	if err := os.Mkdir(filepath.Join(root, ".stage-x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := cleanup(root, home, 5, &bytes.Buffer{}); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	got := strings.Join(releaseNames(t, home), " ")
	// 0.10.0 sorts above 0.9.0 numerically, so 0.9.0 and older go except the active 0.1.0.
	want := ".install.lock .stage-x 0.1.0 0.10.0 0.11.0 0.12.0 0.9.0 notes.txt"
	if got != want {
		t.Fatalf("left %q, want %q", got, want)
	}
}

func TestCleanupKeepsDirectoriesItDoesNotOwn(t *testing.T) {
	home := managedHome(t, "0.5.0")
	root := filepath.Join(home, ".local", "lib", "tariboy")
	if err := os.Mkdir(filepath.Join(root, "0.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	addRelease(t, home, "0.2.0")
	if err := os.WriteFile(filepath.Join(root, "0.2.0", "VERSION"), []byte("9.9.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addRelease(t, home, "0.3.0")

	if err := cleanup(root, home, 1, &bytes.Buffer{}); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	got := strings.Join(releaseNames(t, home), " ")
	if want := ".install.lock 0.1.0 0.2.0 0.5.0"; got != want {
		t.Fatalf("left %q, want %q", got, want)
	}
}

func TestCleanupReportsRemovalFailureAsWarning(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	home := managedHome(t, "0.5.0")
	addRelease(t, home, "0.1.0")
	locked := filepath.Join(home, ".local", "lib", "tariboy", "0.1.0")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	var out bytes.Buffer
	opts := testOptions(t, home, "", "0.5.0", "linux", "amd64")
	opts.Out = &out
	opts.Cleanup, opts.Keep = true, 1
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "warning: cleanup") {
		t.Fatalf("output %q does not warn about the failed cleanup", out.String())
	}
}

func TestRunCleansUpWhenAlreadyInstalled(t *testing.T) {
	home := managedHome(t, testVersion)
	addRelease(t, home, "0.0.1")
	opts := testOptions(t, home, "", testVersion, "linux", "amd64")
	opts.Cleanup, opts.Keep = true, 1
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(releaseNames(t, home), " "); got != ".install.lock "+testVersion {
		t.Fatalf("left %q, want only the active release", got)
	}
}

func TestRunWithoutCleanupKeepsReleases(t *testing.T) {
	home := managedHome(t, testVersion)
	addRelease(t, home, "0.0.1")
	if err := Run(context.Background(), testOptions(t, home, "", testVersion, "linux", "amd64")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(releaseNames(t, home), " "); got != "0.0.1 "+testVersion {
		t.Fatalf("left %q, want both releases", got)
	}
}

func testOptions(t *testing.T, home, baseURL, version, goos, goarch string) Options {
	t.Helper()
	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	baseDir := filepath.Join(t.TempDir(), "base")
	return Options{
		Version: version,
		BaseURL: baseURL,
		Home:    home,
		GOOS:    goos,
		GOARCH:  goarch,
		Out:     &bytes.Buffer{},
		Getenv: func(key string) string {
			switch key {
			case "HOME":
				return home
			case "TARIBOY_BASE_DIR":
				return baseDir
			case "TARIBOY_RUNTIME_DIR":
				return runtimeDir
			case "TARIBOY_HTTP_ADDR":
				return ""
			}
			return ""
		},
	}
}

// managedHome builds the installer-managed layout Run requires: a published
// release directory plus the managed symlinks in ~/.local/bin.
func managedHome(t *testing.T, version string) string {
	t.Helper()
	home := t.TempDir()
	release := filepath.Join(home, ".local", "lib", "tariboy", version)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(release, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range payloadBinaries {
		if err := os.WriteFile(filepath.Join(release, name), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if name == "tariboy-module-scripts" {
			continue // a module has no managed link
		}
		if err := os.Symlink(filepath.Join(release, name), filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(release, "tariboy-tasks"), filepath.Join(bin, "ttasks")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(release, "tariboy-mail"), filepath.Join(bin, "tmail")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(release, "tariboy-scripts"), filepath.Join(bin, "tscripts")); err != nil {
		t.Fatal(err)
	}
	writeSums(t, release)
	return home
}

func writeSums(t *testing.T, dir string) {
	t.Helper()
	var sums bytes.Buffer
	for _, name := range payloadBinaries {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(body)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(digest[:]), name)
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), sums.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// buildArchive produces the same payload layout the release publishes: the
// payload binaries, VERSION, SHA256SUMS, and the installer script.
func buildArchive(t *testing.T, version string) []byte {
	t.Helper()
	dir := t.TempDir()
	for _, name := range payloadBinaries {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSums(t, dir)
	installer, err := os.ReadFile(filepath.Join("..", "..", "desktop", "src-tauri", "src", "remote-install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, installerName), installer, 0o755); err != nil {
		t.Fatal(err)
	}

	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	writer := tar.NewWriter(gz)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, ierr := entry.Info()
		if ierr != nil {
			t.Fatal(ierr)
		}
		header, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			t.Fatal(herr)
		}
		header.Name = "./" + entry.Name()
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		body, rerr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if _, err := writer.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

// releaseServer serves the GitHub release surface Run consumes and returns its
// base URL.
func releaseServer(t *testing.T, version string, archive []byte, digest string) string {
	t.Helper()
	name := archiveName(version, "amd64")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v"+version, http.StatusFound)
		case "/releases/download/v" + version + "/" + sumsName:
			fmt.Fprintf(w, "%s  %s\n", digest, name)
		case "/releases/download/v" + version + "/" + name:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL + "/releases"
}

func requireInstallTools(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the installer contract is exercised on Linux")
	}
	for _, tool := range []string{"sh", "flock", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("missing required tool: %s", tool)
		}
	}
}

// tbox ships in every release like the other payloads, so an archive without it
// is incomplete and the installer never runs.
func TestInstallRefusesArchiveWithoutTbox(t *testing.T) {
	stage := t.TempDir()
	for _, name := range append([]string{"VERSION", sumsName, installerName}, payloadBinaries...) {
		if name == "tbox" {
			continue
		}
		if err := os.WriteFile(filepath.Join(stage, name), []byte("x\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	err := install(context.Background(), testOptions(t, t.TempDir(), "", testVersion, "linux", "amd64"), stage, ".stage-test", testVersion)
	if err == nil || !strings.Contains(err.Error(), "incomplete") || !strings.Contains(err.Error(), "tbox") {
		t.Fatalf("expected an incomplete-archive error naming tbox, got %v", err)
	}
}

// The scripts module ships in every release, so an archive without it is
// incomplete and the installer never runs.
func TestInstallRefusesArchiveWithoutTheScriptsModule(t *testing.T) {
	stage := t.TempDir()
	for _, name := range append([]string{"VERSION", sumsName, installerName}, payloadBinaries...) {
		if name == "tariboy-module-scripts" {
			continue
		}
		if err := os.WriteFile(filepath.Join(stage, name), []byte("x\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	err := install(context.Background(), testOptions(t, t.TempDir(), "", testVersion, "linux", "amd64"), stage, ".stage-test", testVersion)
	if err == nil || !strings.Contains(err.Error(), "incomplete") || !strings.Contains(err.Error(), "tariboy-module-scripts") {
		t.Fatalf("expected an incomplete-archive error naming the module, got %v", err)
	}
}
