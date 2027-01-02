package lock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
)

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), Filename)
	f := File{Version: 1, Entries: map[string]Entry{
		Key("git", "https://h/r", "skills/a", "v1"): {Kind: "git", URL: "https://h/r", Path: "skills/a", Ref: "v1", Commit: "c1", SHA256: "s1"},
		Key("url", "https://h/a.tgz", "", ""):       {Kind: "url", URL: "https://h/a.tgz", SHA256: "s2"},
	}}
	if err := f.Write(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(data), "}\n") {
		t.Fatalf("no trailing newline: %q", data)
	}
	if strings.Index(string(data), "git|") > strings.Index(string(data), "url|") {
		t.Fatalf("keys not sorted: %s", data)
	}
	got, err := Read(path)
	if err != nil || len(got.Entries) != 2 || got.Entries[Key("url", "https://h/a.tgz", "", "")].SHA256 != "s2" {
		t.Fatalf("%+v %v", got, err)
	}
	if pin := got.Pin(Key("git", "https://h/r", "skills/a", "v1")); pin == nil || pin.Commit != "c1" || got.Pin("unknown") != nil {
		t.Fatal(pin)
	}
}

func TestReadMissingIsEmpty(t *testing.T) {
	got, err := Read(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || got.Version != 1 || got.Entries == nil || len(got.Entries) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestReadRejectsBadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), Filename)
	for _, body := range []string{"{", `{"version":9,"entries":{}}`} {
		os.WriteFile(path, []byte(body), 0o644)
		if _, err := Read(path); err == nil {
			t.Fatalf("%q accepted", body)
		}
	}
}

func TestPathFor(t *testing.T) {
	home := paths.Home(t.TempDir())
	writable := t.TempDir()
	if got := PathFor(writable, home); got != filepath.Join(writable, "tariboy-skills-lock.json") {
		t.Fatalf("writable: %s", got)
	}
	if os.Geteuid() != 0 {
		pinned := t.TempDir()
		path := filepath.Join(pinned, Filename)
		if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(pinned, 0555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(pinned, 0755) })
		if got := PathFor(pinned, home); got != path {
			t.Fatalf("ignored checked-in lock: %s", got)
		}
		ro := t.TempDir()
		os.Chmod(ro, 0o555)
		t.Cleanup(func() { os.Chmod(ro, 0o755) })
		got := PathFor(ro, home)
		if filepath.Dir(got) != filepath.Join(string(home), "locks") || filepath.Ext(got) != ".json" {
			t.Fatalf("read-only: %s", got)
		}
	}
	inStore := filepath.Join(string(home), "modules", "sample", "data", "s", "img")
	os.MkdirAll(inStore, 0o755)
	got := PathFor(inStore, home)
	if filepath.Dir(got) != filepath.Join(string(home), "locks") {
		t.Fatalf("store: %s", got)
	}
	if got != PathFor(inStore, home) {
		t.Fatal("not stable")
	}
}

func TestPathForDoesNotWrite(t *testing.T) {
	home := paths.Home(t.TempDir())
	dir := t.TempDir()
	PathFor(dir, home)
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("PathFor created %v", entries)
	}
}

func TestReadRefusesSymlinkAndOversize(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte(`{"version":1,"entries":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, Filename)
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(link); err == nil {
		t.Fatal("read a lock through a symlink")
	}
	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, []byte(`{"version":1,"entries":{}}`+strings.Repeat(" ", 4<<20)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(big); err == nil {
		t.Fatal("read a lock over 4 MiB")
	}
}

func TestPathForSharedStore(t *testing.T) {
	t.Parallel()
	home := paths.Home(t.TempDir())
	dir := filepath.Join(string(home), "modules", "stores", "workdir", "stores", "team", "images", "demo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if got := PathFor(dir, home); filepath.Dir(got) != filepath.Join(string(home), "locks") {
		t.Fatalf("shared Store lock = %s", got)
	}
}
