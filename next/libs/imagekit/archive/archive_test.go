package archive

import (
	"encoding/json"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample(t *testing.T) Image {
	dir := filepath.Join(t.TempDir(), "hello")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: hello\ndescription: Hello\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sk, err := skill.Prepare(dir, "./hello", "source")
	if err != nil {
		t.Fatal(err)
	}
	img, err := Assemble("demo", time.Time{}, []skill.Prepared{sk}, []PromptLayer{{Source: "./a", Base: "a", Body: []byte("hello")}, {Runtime: "messages"}}, nil, Capability{Name: "mail"})
	if err != nil {
		t.Fatal(err)
	}
	return img
}
func TestRoleTree(t *testing.T) {
	img, err := Validate(sample(t).Members)
	if err != nil {
		t.Fatal(err)
	}
	if len(img.Manifest.Capabilities) != 1 || len(img.Manifest.Skills) != 1 || img.Template.Entries[1].Runtime != "messages" {
		t.Fatal(img)
	}
}

// editManifest decodes manifest.json, applies edit and encodes it again.
func editManifest(t *testing.T, edit func(map[string]any)) func([]Member) []Member {
	return func(members []Member) []Member {
		var fields map[string]any
		if err := json.Unmarshal(members[0].Body, &fields); err != nil {
			t.Fatal(err)
		}
		edit(fields)
		body, err := json.MarshalIndent(fields, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		members[0].Body = body
		return members
	}
}

func TestReadRejects(t *testing.T) {
	img := sample(t)
	cases := map[string]struct {
		change func([]Member) []Member
		want   string
	}{
		"unknown manifest field": {editManifest(t, func(f map[string]any) { f["extra"] = true }), "unknown field"},
		"extra member": {func(m []Member) []Member {
			return append(m, Member{Name: "x.txt", Mode: 0o600, Body: []byte("x")})
		}, `unexpected schema-v2 image member "x.txt"`},
		"tampered layer": {func(m []Member) []Member {
			m[2].Body = []byte("tampered")
			return m
		}, "layer integrity mismatch"},
		"wrong id": {editManifest(t, func(f map[string]any) { f["id"] = strings.Repeat("0", 64) }), "unknown field"},
		"bad mode": {func(m []Member) []Member {
			m[1].Mode = 0o644
			return m
		}, "invalid image member"},
		"tampered skill": {func(m []Member) []Member {
			m[3].Body = []byte("tampered")
			return m
		}, "skill"},
		"duplicate member": {func(m []Member) []Member {
			return append(m, m[3])
		}, "invalid image member"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Validate(tc.change(append([]Member(nil), img.Members...)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
