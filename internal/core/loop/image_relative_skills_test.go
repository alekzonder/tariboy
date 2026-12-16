package loop

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/image"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestAgentImageV2AcceptsSkillSourcesOutsideWorkdir(t *testing.T) {
	t.Parallel()
	m, l := newAgentImageBuilder(t)
	work := l.Workdir()
	source := filepath.Join(work, "images", "reviewer")
	inside := filepath.Join(work, "skills", "review")
	outside := filepath.Join(l.Root, "outside", "review")
	for _, dir := range []string{source, inside, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{inside, outside} {
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes.\n---\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, path string
	}{
		{"absolute-outside", outside},
		{"relative-outside", "../../../outside/review"},
		{"relative-inside", "../../skills/review"},
		{"absolute-inside", inside},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := fmt.Sprintf("schema_version: 2\nplugins: []\nskills:\n  - dir: %q\nprompts: []\n", tc.path)
			if err := os.WriteFile(filepath.Join(source, "Tariboyfile.yaml"), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := m.BuildAgentImage(t.Context(), modproto.AgentImageBuildRequest{Agent: "creator", Name: tc.name, Tag: "v1", Path: source})
			if err != nil {
				t.Fatal(err)
			}
			if !m.cfg.ImgStore.Exists(image.Ref{Name: tc.name, Tag: "v1"}) {
				t.Fatal("image was not published")
			}
		})
	}
}
