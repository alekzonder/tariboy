package build

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

func TestBuildDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		code, body, field string
		line              int
	}{
		{"manifest_not_found", "", "", 0},
		{"yaml_invalid", "schema_version: [PRIVATE\n", "", 1},
		{"schema_invalid", "schema_version: PRIVATE\n", "schema_version", 1},
		{"schema_invalid", "schema_version: 99\n", "schema_version", 1},
		{"schema_invalid", "schema_version: 3\nprompts: [{}]\n", "prompts[0]", 2},
		{"prompt_not_found", "schema_version: 3\nprompts:\n - file: ./token=PRIVATE.md\n", "prompts[0].file", 3},
		{"prompt_not_found", "schema_version: 3\nprompts:\n - file: ./ghp_PRIVATE.md\n", "prompts[0].file", 3},
		{"skill_invalid", "schema_version: 3\nskills:\n - dir: ./PRIVATE\n", "skills[0].dir", 3},
		{"resolver_unavailable", "schema_version: 3\nprompts:\n - url: https://PRIVATE\n", "prompts[0].url", 3},
		{"name_invalid", basic, "name", 0},
		{"tag_invalid", basic, "tags", 0},
		{"access", basic, "", 0},
		{"publish_failed", basic, "", 0},
	} {
		t.Run(tc.code, func(t *testing.T) {
			o := opts(source(t, tc.body), imgstore.Store{Dir: t.TempDir()})
			manifest := filepath.Join(o.SourceDir, "Tariboyfile.yaml")
			switch tc.code {
			case "manifest_not_found":
				if err := os.Remove(manifest); err != nil {
					t.Fatal(err)
				}
			case "access":
				if err := os.Remove(manifest); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(manifest, 0700); err != nil {
					t.Fatal(err)
				}
			case "publish_failed":
				write(t, filepath.Join(o.Store.Dir, "demo", "refs"), "PRIVATE")
			case "name_invalid":
				o.Name = "PRIVATE"
			case "tag_invalid":
				o.Tags = []string{".PRIVATE"}
			}
			_, err := BuildContext(t.Context(), o)
			var d *diagnostickit.Diagnostic
			if !errors.As(err, &d) || d.Code != "image."+tc.code || d.Field != tc.field || d.Line != tc.line || d.Hint == "" || tc.line > 0 && d.File != "Tariboyfile.yaml" {
				t.Fatalf("%+v %v", diagnostickit.Public(err), err)
			}
			wire, _ := json.Marshal(d)
			if strings.Contains(string(wire)+err.Error(), "PRIVATE") {
				t.Fatal("private details exposed")
			}
		})
	}
}

func TestProgress(t *testing.T) {
	o := opts(source(t, basic+"capabilities: [{name: mail}]\n"), imgstore.Store{Dir: t.TempDir()})
	var events []Progress
	ctx, cancel := context.WithCancel(t.Context())
	o.Progress = func(p Progress) {
		events = append(events, p)
		if p.Stage == "Publishing image" {
			cancel()
		}
	}
	if _, err := BuildContext(ctx, o); !errors.Is(err, context.Canceled) || len(refFiles(t, o.Store, "demo")) != 0 {
		t.Fatal(err)
	}
	ctx, cancelLate := context.WithCancel(t.Context())
	defer cancelLate()
	events = nil
	o.Progress = func(p Progress) {
		events = append(events, p)
		if p.Finished {
			cancelLate()
		}
	}
	r, err := BuildContext(ctx, o)
	if err != nil || !r.Built || len(r.Warnings) != 1 || !events[len(events)-1].Finished {
		t.Fatal(r, err, events)
	}
	var stages []string
	var warned, counted bool
	for _, p := range events {
		if p.Warning != "" {
			warned = p.Warning == r.Warnings[0]
		} else {
			stages = append(stages, p.Stage)
		}
		counted = counted || p.Current == 1 && p.Total == 1
	}
	if !warned || !counted || !slices.Equal(slices.Compact(stages), []string{"Validating Tariboyfile.yaml", "Loading prompts", "Checking cache", "Preparing skills", "Assembling image", "Publishing image", "Image built"}) {
		t.Fatal(events)
	}
	events = nil
	r, err = Build(o)
	if err != nil || r.Built || !events[len(events)-1].Cached || slices.ContainsFunc(events, func(p Progress) bool { return p.Stage == "Publishing image" }) {
		t.Fatal(events, err)
	}
}

// Detailed source addresses belong only in the private error chain.
func privateCause(err error) string {
	var d *diagnostickit.Diagnostic
	if errors.As(err, &d) && d.Unwrap() != nil {
		return d.Unwrap().Error()
	}
	return err.Error()
}

func TestCancelWhileWaitingToPublish(t *testing.T) {
	o := opts(source(t, basic), imgstore.Store{Dir: t.TempDir()})
	release, err := flock.Image(o.Store.Dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o.Progress = func(p Progress) {
		if p.Stage == "Publishing image" {
			time.AfterFunc(20*time.Millisecond, cancel)
		}
	}
	done := make(chan error, 1)
	go func() { _, err := BuildContext(ctx, o); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not interrupt publication lock")
	}
}

func TestValidateBeforeRestore(t *testing.T) {
	for _, inherited := range []bool{false, true} {
		body := "schema_version: 2\nimage_version: 0.5.12\nfeatures:\n  - name: mail\nprompts: [{file: ./missing.md}]\n"
		dir := source(t, body)
		if inherited {
			write(t, filepath.Join(dir, "parent", "Tariboyfile.yaml"), body)
			write(t, filepath.Join(dir, "Tariboyfile.yaml"), "schema_version: 2\nextends: [./parent]\n")
		}
		write(t, filepath.Join(dir, "skills-lock.json"), "invalid lock")
		o := opts(dir, imgstore.Store{Dir: t.TempDir()})
		o.Tariboy = inherited
		var stages []string
		o.Progress = func(p Progress) { stages = append(stages, p.Stage) }
		_, err := BuildContext(t.Context(), o)
		var d *diagnostickit.Diagnostic
		if !errors.As(err, &d) || d.Code != "image.schema_invalid" || d.Field != "" || d.Line != 3 || d.File != "Tariboyfile.yaml" || !strings.Contains(d.Message, "Unknown") || !strings.Contains(d.Hint, "Rename") || !strings.Contains(d.Hint, "capabilities") {
			t.Errorf("inherited=%v: %#v", inherited, d)
		}
		if !slices.Equal(stages, []string{"Validating Tariboyfile.yaml"}) || len(refFiles(t, o.Store, "demo")) != 0 {
			t.Errorf("unexpected build work: %v", stages)
		}
	}
}

func TestSchemaGuidance(t *testing.T) {
	for _, tc := range []struct{ body, help string }{
		{"PRIVATE: password", "capabilities"},
		{"skills: [{PRIVATE: ./secret}]", "dir"},
		{"prompts: [{}]", "file"},
		{"skills: [{git: PRIVATE}]", "schema_version 3"},
		{"capabilities: [{name: mail}, {name: mail}]", "unique"},
		{"prompts: [{runtime: PRIVATE}]", "runtime"},
		{"skills: wrong", "list"},
	} {
		o := opts(source(t, "schema_version: 2\n"+tc.body+"\n"), imgstore.Store{Dir: t.TempDir()})
		_, err := BuildContext(t.Context(), o)
		var d *diagnostickit.Diagnostic
		if !errors.As(err, &d) || d.Line != 2 || !strings.Contains(d.Hint, tc.help) {
			t.Errorf("%s: %#v", tc.body, d)
			continue
		}
		wire, _ := json.Marshal(d)
		if strings.Contains(string(wire), "PRIVATE") || strings.Contains(string(wire), "secret") {
			t.Fatalf("private content in %s", wire)
		}
	}
}
