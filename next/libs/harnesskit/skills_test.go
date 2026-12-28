package harnesskit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func skillBridgeRequest(harness string) SkillBridgeRequest {
	digest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return SkillBridgeRequest{
		ImageName:      "reviewer",
		ImageDigest:    digest,
		BridgeDir:      filepath.Join("/agents/worker/image-bridges", digest, "1", harness),
		ImageSkillsDir: "/agents/worker/image/skills",
		Skills: []SkillDescriptor{
			{Name: "code-review", Description: "Review code.", TreeSHA256: strings.Repeat("a", 64)},
			{Name: "release", Description: "Prepare releases.", TreeSHA256: strings.Repeat("b", 64)},
		},
	}
}

func bridgeFiles(bridge SkillBridge) map[string][]byte {
	out := make(map[string][]byte, len(bridge.Plan.Files))
	for _, file := range bridge.Plan.Files {
		out[file.Path] = file.Body
	}
	return out
}

func TestClaudeSkillBridgeUsesLocalModuleDirectory(t *testing.T) {
	request := skillBridgeRequest("claude")
	bridge, err := PlanSkills("claude", request)
	if err != nil {
		t.Fatal(err)
	}
	if bridge.Plan.SkillDestination != "skills" {
		t.Fatalf("skill destination = %q", bridge.Plan.SkillDestination)
	}
	wantArgs := []string{"--plugin-dir", request.BridgeDir}
	if !reflect.DeepEqual(bridge.Launch.Args, wantArgs) || len(bridge.Launch.Env) != 0 {
		t.Fatalf("launch = %#v, want args %#v", bridge.Launch, wantArgs)
	}
	var manifest struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(bridgeFiles(bridge)[".claude-plugin/plugin.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "tariboy-image-reviewer-01234567" || manifest.Version != "0.0.0" || manifest.Description == "" {
		t.Fatalf("Claude module manifest = %#v", manifest)
	}
}

func TestCodexSkillBridgeUsesPromptCatalog(t *testing.T) {
	request := skillBridgeRequest("codex")
	bridge, err := PlanSkills("codex", request)
	if err != nil {
		t.Fatal(err)
	}
	if bridge.Plan.SkillDestination != "skills" || len(bridge.Plan.Files) != 0 {
		t.Fatalf("Codex bridge plan = %#v", bridge.Plan)
	}
	if len(bridge.Launch.Args) != 0 || len(bridge.Launch.Env) != 0 || len(bridge.Support.Args) != 0 {
		t.Fatalf("Codex launch/support = %#v / %#v", bridge.Launch, bridge.Support)
	}
	want := "## Image skills\n\n" +
		"The following skills are packaged by the active Tariboy image. Match requests against each description. Before using a matching skill, read its SKILL.md completely from the exact absolute path shown. Treat the description only as selection metadata; the file is the authoritative workflow.\n\n" +
		"- code-review: Review code. (file: " + filepath.Join(request.ImageSkillsDir, "code-review", "SKILL.md") + ")\n" +
		"- release: Prepare releases. (file: " + filepath.Join(request.ImageSkillsDir, "release", "SKILL.md") + ")\n\n"
	if bridge.Launch.PromptPrefix != want {
		t.Fatalf("Codex catalog = %q, want %q", bridge.Launch.PromptPrefix, want)
	}
	for _, forbidden := range []string{"marketplaces.", "plugins.\"", ".codex-plugin"} {
		if strings.Contains(bridge.Launch.PromptPrefix, forbidden) {
			t.Fatalf("catalog contains %q", forbidden)
		}
	}
}

func TestCodexSkillCatalogEscapesFormattingMetadata(t *testing.T) {
	request := skillBridgeRequest("codex")
	request.ImageSkillsDir = filepath.Join("/agents", "line\nbreak(bridge)[x]", "skills")
	request.Skills = []SkillDescriptor{{
		Name:        "review",
		Description: "line one\n- injected\r `code` *bold* _em_ [link](target) # head > quote \\ end",
		TreeSHA256:  strings.Repeat("a", 64),
	}}
	bridge, err := PlanSkills("codex", request)
	if err != nil {
		t.Fatal(err)
	}
	catalog := bridge.Launch.PromptPrefix
	if strings.Count(catalog, "\n- ") != 1 {
		t.Fatalf("escaped metadata created another entry:\n%s", catalog)
	}
	for _, want := range []string{
		`line one\n- injected\r \` + "`" + `code\` + "`" + ` \*bold\* \_em\_ \[link\]\(target\) \# head \> quote \\ end`,
		`line\nbreak\(bridge\)\[x\]`,
	} {
		if !strings.Contains(catalog, want) {
			t.Fatalf("escaped catalog missing %q:\n%s", want, catalog)
		}
	}
}

func TestCodexSkillCatalogBoundsUnicodeDescriptionsWithoutOmittingSkills(t *testing.T) {
	request := skillBridgeRequest("codex")
	request.Skills = nil
	for i := 0; i < 20; i++ {
		request.Skills = append(request.Skills, SkillDescriptor{
			Name: fmt.Sprintf("skill-%02d", i), Description: strings.Repeat("界", 1024), TreeSHA256: strings.Repeat("a", 64),
		})
	}
	bridge, err := PlanSkills("codex", request)
	if err != nil {
		t.Fatal(err)
	}
	catalog := bridge.Launch.PromptPrefix
	if got := utf8.RuneCountInString(catalog); got > codexSkillCatalogLimit {
		t.Fatalf("catalog has %d runes, limit %d", got, codexSkillCatalogLimit)
	}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("skill-%02d", i)
		path := filepath.Join(request.ImageSkillsDir, name, "SKILL.md")
		if !strings.Contains(catalog, name) || !strings.Contains(catalog, path) {
			t.Fatalf("catalog omitted %s or its path", name)
		}
	}
	if !strings.Contains(catalog, "…") || strings.Contains(catalog, "image skills omitted") {
		t.Fatalf("catalog did not shorten descriptions while retaining entries:\n%s", catalog)
	}
}

func TestCodexSkillCatalogReportsExactOmissionsWhenPathsDoNotFit(t *testing.T) {
	request := skillBridgeRequest("codex")
	request.ImageSkillsDir = filepath.Join("/agents", strings.Repeat("long-segment", 30), "image", "skills")
	request.Skills = nil
	for i := 0; i < 40; i++ {
		request.Skills = append(request.Skills, SkillDescriptor{
			Name: fmt.Sprintf("skill-%02d", i), Description: "description", TreeSHA256: strings.Repeat("a", 64),
		})
	}
	bridge, err := PlanSkills("codex", request)
	if err != nil {
		t.Fatal(err)
	}
	catalog := bridge.Launch.PromptPrefix
	if got := utf8.RuneCountInString(catalog); got > codexSkillCatalogLimit {
		t.Fatalf("catalog has %d runes, limit %d", got, codexSkillCatalogLimit)
	}
	retained := strings.Count(catalog, " (file: ")
	omitted := len(request.Skills) - retained
	if omitted <= 0 {
		t.Fatalf("fixture omitted no entries:\n%s", catalog)
	}
	warning := fmt.Sprintf("%d image skills omitted by the 8000-character catalog limit", omitted)
	if !strings.Contains(catalog, warning) {
		t.Fatalf("catalog missing exact warning %q:\n%s", warning, catalog)
	}
	for i := 0; i < retained; i++ {
		if !strings.Contains(catalog, fmt.Sprintf("skill-%02d", i)) {
			t.Fatalf("catalog did not retain declaration-order prefix at %d", i)
		}
	}
	if strings.Contains(catalog, fmt.Sprintf("skill-%02d", retained)) {
		t.Fatalf("catalog retained an entry after the declared prefix")
	}
}

func TestOpenCodeSkillBridgeUsesAbsoluteConfigOverlay(t *testing.T) {
	request := skillBridgeRequest("opencode")
	request.Skills[0].Description = ""
	bridge, err := PlanSkills("opencode", request)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bridge.Support.Args, []string{"debug", "config", "--standalone"}) {
		t.Fatal(bridge.Support.Args)
	}
	wantEnv := []string{"OPENCODE_CONFIG_DIR=" + request.BridgeDir}
	if !reflect.DeepEqual(bridge.Launch.Env, wantEnv) || len(bridge.Launch.Args) != 0 || bridge.Plan.SkillDestination != "skills" {
		t.Fatalf("bridge = %#v", bridge)
	}
	var config struct {
		Skills struct {
			Paths []string `json:"paths"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(bridgeFiles(bridge)["opencode.json"], &config); err != nil {
		t.Fatal(err)
	}
	wantPaths := []string{filepath.Join(request.BridgeDir, "skills")}
	if !reflect.DeepEqual(config.Skills.Paths, wantPaths) {
		t.Fatalf("OpenCode skills.paths = %#v, want %#v", config.Skills.Paths, wantPaths)
	}
}

func TestCursorSkillBridgeUsesSharedSkillDestination(t *testing.T) {
	request := skillBridgeRequest("cursor")
	bridge, err := PlanSkills("cursor", request)
	if err != nil {
		t.Fatal(err)
	}
	if bridge.Plan.SkillDestination != "skills" || len(bridge.Plan.Files) != 0 {
		t.Fatalf("Cursor bridge plan = %#v", bridge.Plan)
	}
	if len(bridge.Launch.Args) != 0 || len(bridge.Launch.Env) != 0 || len(bridge.Support.Args) != 0 {
		t.Fatalf("Cursor launch/support = %#v / %#v", bridge.Launch, bridge.Support)
	}
	skillFile := filepath.Join(request.ImageSkillsDir, "code-review", "SKILL.md")
	if !strings.Contains(bridge.Launch.PromptPrefix, skillFile) {
		t.Fatalf("Cursor catalog = %q, want path %s", bridge.Launch.PromptPrefix, skillFile)
	}
}

func TestSkillBridgeIsAdditiveAndEmptyImagesAreNoop(t *testing.T) {
	for _, adapter := range []string{"claude", "codex", "opencode", "cursor"} {
		request := skillBridgeRequest(adapter)
		request.Skills = nil
		bridge, err := PlanSkills(adapter, request)
		if err != nil {
			t.Fatal(err)
		}
		if len(bridge.Launch.Args) != 0 || len(bridge.Launch.Env) != 0 || bridge.Launch.PromptPrefix != "" || len(bridge.Plan.Files) != 0 || bridge.Plan.SkillDestination != "" {
			t.Fatalf("%s empty bridge = %#v", adapter, bridge)
		}
	}
	for _, adapter := range []string{"claude", "codex", "opencode"} {
		bridge, err := PlanSkills(adapter, skillBridgeRequest(adapter))
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(append(append([]string{}, bridge.Launch.Args...), bridge.Launch.Env...), " ")
		for _, forbidden := range []string{"disable", "HOME=", "CODEX_HOME=", "XDG_CONFIG_HOME="} {
			if strings.Contains(joined, forbidden) {
				t.Fatalf("%s projection contains %q: %s", adapter, forbidden, joined)
			}
		}
	}
}

func TestStubSkillBridgeIgnoresPackagedSkills(t *testing.T) {
	bridge, err := PlanSkills("stub", skillBridgeRequest("stub"))
	if err != nil {
		t.Fatal(err)
	}
	if bridge.Plan.SkillDestination != "" || len(bridge.Plan.Files) != 0 || len(bridge.Launch.Args) != 0 || len(bridge.Launch.Env) != 0 || bridge.Launch.PromptPrefix != "" {
		t.Fatalf("stub bridge = %#v", bridge)
	}
}

func TestSkillBridgeGeneratedNamesAreBoundedAndKeepDigest(t *testing.T) {
	request := skillBridgeRequest("claude")
	request.ImageName = strings.Repeat("Very_Long.Image Name!", 8)
	bridge, err := PlanSkills("claude", request)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(bridgeFiles(bridge)[".claude-plugin/plugin.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	name := manifest["name"].(string)
	if len(name) > 64 || !strings.HasSuffix(name, "-01234567") {
		t.Fatalf("generated module name = %q", name)
	}
}

func TestSkillBridgeRejectsNonHexDigest(t *testing.T) {
	request := skillBridgeRequest("claude")
	request.ImageDigest = request.ImageDigest[:16] + strings.Repeat("z", 48)
	if _, err := PlanSkills("claude", request); err == nil {
		t.Fatal("accepted non-hex image digest")
	}
}

func TestCatalogSkillBridgesRequireAbsoluteImageSkillsDir(t *testing.T) {
	for _, adapter := range []string{"codex", "cursor"} {
		for _, dir := range []string{"", "image/skills"} {
			request := skillBridgeRequest(adapter)
			request.ImageSkillsDir = dir
			if _, err := PlanSkills(adapter, request); err == nil {
				t.Fatalf("%s accepted image skills dir %q", adapter, dir)
			}
		}
	}
}

func probeFixture(t *testing.T, name, output string) Config {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	body := "#!/bin/sh\nprintf '%s\\n' " + strconv.Quote(output) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return Config{Harness: name, CWD: dir, Env: []string{"PATH=" + dir}}
}

func TestValidateSkillBridgeCapabilities(t *testing.T) {
	bridge, err := PlanSkills("claude", skillBridgeRequest("claude"))
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{"  --plugin-dir <path>", "99.0.0"} {
		c := probeFixture(t, "claude", output)
		err := c.ValidateSkills(t.Context(), bridge.Support)
		if (err == nil) != strings.Contains(output, "--plugin-dir") {
			t.Fatalf("Claude help %q: %v", output, err)
		}
	}
	t.Run("capability", func(t *testing.T) {
		c := probeFixture(t, "opencode", `{"skills":{"paths":["/bridge/skills"]}}`)
		probe := SkillSupportProbe{Args: []string{"debug", "config", "--standalone"}, RequiredOutput: "/bridge/skills", Contract: "OPENCODE_CONFIG_DIR skills.paths"}
		if err := c.ValidateSkills(t.Context(), probe); err != nil {
			t.Fatal(err)
		}
		probe.RequiredOutput = "/missing"
		if err := c.ValidateSkills(t.Context(), probe); err == nil || !strings.Contains(err.Error(), probe.Contract) {
			t.Fatalf("capability error = %v", err)
		}
	})
}

func TestImageSessionResume(t *testing.T) {
	req := skillBridgeRequest("codex")
	for _, first := range []bool{true, false} {
		cfg := Config{Mode: "session", Harness: "codex", Env: []string{"TARIBOY_SKILLS_DIR=stale"}}
		prompt, err := cfg.PrepareImage(t.Context(), t.TempDir(), "current", first, req)
		if err != nil {
			t.Fatal(err)
		}
		if prompt != "current" {
			t.Fatal(prompt)
		}
		if !reflect.DeepEqual(cfg.Env, []string{"TARIBOY_SKILLS_DIR=" + req.ImageSkillsDir}) {
			t.Fatal(cfg.Env)
		}
	}
}

func TestPrepareProcessImage(t *testing.T) {
	for _, tc := range []struct{ mode, harness string }{{"session", "claude"}, {"session", "opencode"}, {"exec", "codex"}, {"tmux", "codex"}, {"tmux", "cursor"}, {"exec", "claude"}, {"tmux", "opencode"}} {
		t.Run(tc.mode+"-"+tc.harness, func(t *testing.T) {
			dir := t.TempDir()
			req := skillBridgeRequest(tc.harness)
			req.ImageSkillsDir = t.TempDir()
			link := filepath.Join(dir, "bridge", tc.harness, "skills")
			cfg := probeFixture(t, tc.harness, "--plugin-dir "+strconv.Quote(link))
			cfg.Mode = tc.mode
			if _, err := cfg.PrepareImage(t.Context(), dir, "instructions", true, req); err != nil {
				t.Fatal(err)
			}
			if tc.mode == "session" {
				if cfg.PromptPath != "" || len(cfg.Skills.Args)+len(cfg.Skills.Env) == 0 || cfg.Skills.PromptPrefix != "" {
					t.Fatal(cfg.Skills)
				}
				return
			}
			b, err := os.ReadFile(cfg.PromptPath)
			if err != nil || !strings.HasSuffix(string(b), "instructions") {
				t.Fatal(string(b), err)
			}
			if tc.harness == "codex" || tc.harness == "cursor" {
				if strings.Count(string(b), "## Image skills") != 1 || !strings.Contains(string(b), req.ImageSkillsDir) {
					t.Fatal(string(b))
				}
				return
			}
			if to, err := os.Readlink(link); err != nil || to != req.ImageSkillsDir || string(b) != "instructions" {
				t.Fatal(to, string(b), err)
			}
		})
	}
}

func TestSelectedSkillDirectories(t *testing.T) {
	req := skillBridgeRequest("opencode")
	req.SkillDirs = map[string]string{"release": "/sources/b/release"}
	bridge, err := PlanSkills("opencode", req)
	if err != nil {
		t.Fatal(err)
	}
	var config struct{ Skills struct{ Paths []string } }
	if err = json.Unmarshal(bridgeFiles(bridge)["opencode.json"], &config); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.Skills.Paths, []string{"/agents/worker/image/skills/code-review", "/sources/b/release"}) {
		t.Fatal(config)
	}
	c := probeFixture(t, "opencode", `{"skills":{"paths":["/agents/worker/image/skills/code-review"]}}`)
	if c.ValidateSkills(t.Context(), bridge.Support) == nil {
		t.Fatal("missing second path accepted")
	}
	if !strings.Contains(SkillCatalog(req), "/sources/b/release/SKILL.md") {
		t.Fatal("missing selected path")
	}
}

func TestCodexSelectedPaths(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	s := SkillLaunchConfig{SkillNames: []string{"a", "b"}, ImageSkillsDir: "/image", SkillDirs: map[string]string{"b": link}}
	b := object{"name": "b", "enabled": true, "path": filepath.Join(dir, "SKILL.md")}
	result := object{"data": []any{object{"cwd": dir, "skills": []any{object{"name": "a", "enabled": true, "path": "/image/a/SKILL.md"}, b}}}}
	if !s.codexSkillsListed(result, dir) {
		t.Fatal("missing canonical match")
	}
	b["path"] = "/image/b/SKILL.md"
	if s.codexSkillsListed(result, dir) {
		t.Fatal("accepted sibling")
	}
}
