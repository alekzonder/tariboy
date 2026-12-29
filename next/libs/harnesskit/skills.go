package harnesskit

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const SkillAdapterContractVersion = "2"

const codexSkillCatalogLimit = 8000

const codexSkillCatalogPreamble = `## Image skills

The following skills are packaged by the active Tariboy image. Match requests against each description. Before using a matching skill, read its SKILL.md completely from the exact absolute path shown. Treat the description only as selection metadata; the file is the authoritative workflow.

`

var skillDescriptorName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type SkillDescriptor struct{ Name, Description, TreeSHA256 string }
type BridgePlan struct {
	SkillDestination string
	Files            []BridgeFile
}
type BridgeFile struct {
	Path string
	Body []byte
	Mode os.FileMode
}

type SkillBridgeRequest struct {
	DisabledNativeMCP []string `json:"disabled_native_mcp,omitempty"`
	ImageName         string
	ImageDigest       string
	BridgeDir         string
	// ImageSkillsDir is the absolute image/skills directory of the agent's
	// active image. Prompt catalogs name skill files under it.
	ImageSkillsDir string
	SkillDirs      map[string]string
	Skills         []SkillDescriptor
	MCP            []MCPServer
	RequiredSkills []string
}

type SkillLaunchConfig struct {
	ClaudeMCPFile  string            `json:",omitempty"`
	OpenCodePaths  []string          `json:",omitempty"`
	ImageSkillsDir string            `json:",omitempty"`
	SkillDirs      map[string]string `json:",omitempty"`
	SkillNames     []string          `json:",omitempty"`
	Args           []string
	Env            []string
	PromptPrefix   string
	RequireNative  bool `json:",omitempty"`
}

type SkillSupportProbe struct {
	Args           []string
	Env            []string
	RequiredOutput string
	RequiredPaths  []string
	Contract       string
}

type SkillBridge struct {
	Plan    BridgePlan
	Launch  SkillLaunchConfig
	Support SkillSupportProbe
}

type boundedOutput struct {
	buf       bytes.Buffer
	remaining int
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > w.remaining {
		p = p[:w.remaining]
	}
	if len(p) > 0 {
		_, _ = w.buf.Write(p)
		w.remaining -= len(p)
	}
	return n, nil
}

func normalizeGeneratedName(value string) string {
	value = strings.ToLower(value)
	var out strings.Builder
	lastHyphen := false
	for _, r := range value {
		valid := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if valid {
			out.WriteRune(r)
			lastHyphen = false
			continue
		}
		if !lastHyphen && out.Len() > 0 {
			out.WriteByte('-')
			lastHyphen = true
		}
	}
	return strings.Trim(out.String(), "-")
}

func generatedModuleName(imageName, digest string) string {
	base := normalizeGeneratedName(imageName)
	if base == "" {
		base = "image"
	}
	suffix := "-" + digest[:8]
	prefix := "tariboy-image-"
	maxBase := 64 - len(prefix) - len(suffix)
	if len(base) > maxBase {
		base = strings.Trim(base[:maxBase], "-")
	}
	return prefix + base + suffix
}

func (r SkillBridgeRequest) skillDir(name string) string {
	if dir, ok := r.SkillDirs[name]; ok {
		return dir
	}
	return filepath.Join(r.ImageSkillsDir, name)
}

func (r SkillBridgeRequest) roots() []string {
	paths := make([]string, 0, len(r.Skills))
	for _, d := range r.Skills {
		paths = append(paths, r.skillDir(d.Name))
	}
	return paths
}

func (r SkillBridgeRequest) absolutePaths() bool {
	for _, d := range r.Skills {
		path := r.skillDir(d.Name)
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
			return false
		}
	}
	return true
}

func validateSkillBridgeRequest(request SkillBridgeRequest, harness string) error {
	if len(request.ImageDigest) != 64 {
		return errors.New("image skill bridge requires a full image digest")
	}
	if _, err := hex.DecodeString(request.ImageDigest); err != nil || request.ImageDigest != strings.ToLower(request.ImageDigest) {
		return errors.New("image skill bridge has an invalid image digest")
	}
	if !filepath.IsAbs(request.BridgeDir) || filepath.Base(request.BridgeDir) != harness {
		return fmt.Errorf("%s image skill bridge requires its absolute harness directory", harness)
	}
	seen := make(map[string]bool, len(request.Skills))
	for _, skill := range request.Skills {
		if !skillDescriptorName.MatchString(skill.Name) || len(skill.TreeSHA256) != 64 || seen[skill.Name] {
			return fmt.Errorf("invalid image skill descriptor %q", skill.Name)
		}
		seen[skill.Name] = true
	}
	return nil
}

func generatedJSON(path string, value any) (BridgeFile, error) {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return BridgeFile{}, err
	}
	body = append(body, '\n')
	return BridgeFile{Path: filepath.ToSlash(path), Body: body, Mode: 0o600}, nil
}

func claudeSkillBridge(request SkillBridgeRequest) (SkillBridge, error) {
	if len(request.Skills) == 0 {
		return SkillBridge{}, nil
	}
	if err := validateSkillBridgeRequest(request, "claude"); err != nil {
		return SkillBridge{}, err
	}
	module := generatedModuleName(request.ImageName, request.ImageDigest)
	manifest, err := generatedJSON(".claude-plugin/plugin.json", struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
	}{Name: module, Version: "0.0.0", Description: "Agent Skills packaged by Tariboy image " + request.ImageName})
	if err != nil {
		return SkillBridge{}, err
	}
	return SkillBridge{
		Plan:   BridgePlan{SkillDestination: "skills", Files: []BridgeFile{manifest}},
		Launch: SkillLaunchConfig{Args: []string{"--plugin-dir", request.BridgeDir}},
		Support: SkillSupportProbe{
			Args: []string{"--help"}, RequiredOutput: "--plugin-dir", Contract: "--plugin-dir",
		},
	}, nil
}

func catalogSkillBridge(name string, request SkillBridgeRequest) (SkillBridge, error) {
	if len(request.Skills) == 0 {
		return SkillBridge{}, nil
	}
	if err := validateCatalogSkillBridgeRequest(request, name); err != nil {
		return SkillBridge{}, err
	}
	return SkillBridge{
		Plan:   BridgePlan{SkillDestination: "skills"},
		Launch: SkillLaunchConfig{PromptPrefix: SkillCatalog(request)},
	}, nil
}

// validateCatalogSkillBridgeRequest also requires the image skills directory
// that a prompt catalog names.
func validateCatalogSkillBridgeRequest(request SkillBridgeRequest, harness string) error {
	if err := validateSkillBridgeRequest(request, harness); err != nil {
		return err
	}
	if !request.absolutePaths() {
		return fmt.Errorf("%s image skill catalog requires the absolute image skills directory", harness)
	}
	return nil
}

type codexCatalogEntry struct {
	prefix      string
	description []rune
	suffix      string
}

func SkillCatalog(request SkillBridgeRequest) string {
	entries := make([]codexCatalogEntry, 0, len(request.Skills))
	minimalRunes := 0
	for _, skill := range request.Skills {
		path := filepath.Join(request.skillDir(skill.Name), "SKILL.md")
		entry := codexCatalogEntry{
			prefix:      "- " + escapeCodexCatalogMetadata(skill.Name),
			description: []rune(escapeCodexCatalogMetadata(skill.Description)),
			suffix:      " (file: " + escapeCodexCatalogMetadata(path) + ")\n",
		}
		minimalRunes += len([]rune(entry.prefix)) + len([]rune(entry.suffix))
		entries = append(entries, entry)
	}

	preambleRunes := len([]rune(codexSkillCatalogPreamble))
	if preambleRunes+minimalRunes+1 <= codexSkillCatalogLimit {
		remaining := codexSkillCatalogLimit - preambleRunes - minimalRunes - 1
		var out strings.Builder
		out.WriteString(codexSkillCatalogPreamble)
		for _, entry := range entries {
			out.WriteString(entry.prefix)
			if len(entry.description) > 0 && remaining > 2 {
				out.WriteString(": ")
				remaining -= 2
				if len(entry.description) <= remaining {
					out.WriteString(string(entry.description))
					remaining -= len(entry.description)
				} else {
					if remaining > 1 {
						out.WriteString(string(entry.description[:remaining-1]))
					}
					out.WriteRune('…')
					remaining = 0
				}
			}
			out.WriteString(entry.suffix)
		}
		out.WriteByte('\n')
		return out.String()
	}

	best := 0
	used := preambleRunes
	for i, entry := range entries {
		used += len([]rune(entry.prefix)) + len([]rune(entry.suffix))
		warning := fmt.Sprintf("- %d image skills omitted by the 8000-character catalog limit\n\n", len(entries)-(i+1))
		if used+len([]rune(warning)) > codexSkillCatalogLimit {
			break
		}
		best = i + 1
	}
	var out strings.Builder
	out.WriteString(codexSkillCatalogPreamble)
	for _, entry := range entries[:best] {
		out.WriteString(entry.prefix)
		out.WriteString(entry.suffix)
	}
	fmt.Fprintf(&out, "- %d image skills omitted by the 8000-character catalog limit\n\n", len(entries)-best)
	return out.String()
}

func escapeCodexCatalogMetadata(value string) string {
	var out strings.Builder
	for _, r := range value {
		switch r {
		case '\\':
			out.WriteString(`\\`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		case '\u2028':
			out.WriteString(`\u2028`)
		case '\u2029':
			out.WriteString(`\u2029`)
		case '`', '*', '_', '[', ']', '(', ')', '#', '>':
			out.WriteByte('\\')
			out.WriteRune(r)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&out, `\u%04x`, r)
				continue
			}
			out.WriteRune(r)
		}
	}
	return out.String()
}

func openCodeSkillBridge(request SkillBridgeRequest) (SkillBridge, error) {
	if len(request.Skills) == 0 {
		return SkillBridge{}, nil
	}
	if err := validateSkillBridgeRequest(request, "opencode"); err != nil {
		return SkillBridge{}, err
	}
	paths := []string{filepath.Join(request.BridgeDir, "skills")}
	destination := "skills"
	if len(request.SkillDirs) > 0 {
		if !request.absolutePaths() {
			return SkillBridge{}, ErrInvalid
		}
		paths = request.roots()
		destination = ""
	}
	return SkillBridge{
		Plan:    BridgePlan{SkillDestination: destination},
		Launch:  SkillLaunchConfig{OpenCodePaths: paths},
		Support: SkillSupportProbe{Args: []string{"debug", "config", "--standalone"}, RequiredPaths: paths, Contract: "OPENCODE_CONFIG_CONTENT skills.paths"},
	}, nil
}

// ValidateSkills runs the support probe from PlanSkills against the prepared bridge.
func (c Config) ValidateSkills(parent context.Context, probe SkillSupportProbe) error {
	if len(probe.Args) == 0 {
		return nil
	}
	if err := c.Validate(parent); err != nil {
		return err
	}
	executable, err := c.Executable()
	if err != nil {
		return err
	}
	harness := c.Harness
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cmd := probeCommand(ctx, executable, probe.Args...)
	cmd.Dir = c.CWD
	cmd.Env = append(c.environment(), probe.Env...)
	if c.Harness == "opencode" && len(probe.RequiredPaths) > 0 {
		c.Skills.OpenCodePaths = probe.RequiredPaths
		c.MCP = nil
		cmd.Env, err = c.openCodeEnv(cmd.Env)
		if err != nil {
			return err
		}
	}
	output := &boundedOutput{remaining: 64 << 10}
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s image skills require %s support: capability probe failed: %w", harness, probe.Contract, err)
	}
	if len(probe.RequiredPaths) != 0 {
		for _, path := range probe.RequiredPaths {
			quoted, _ := json.Marshal(path)
			if !bytes.Contains(output.buf.Bytes(), quoted) {
				return fmt.Errorf("%s image skills require %s support", harness, probe.Contract)
			}
		}
		return nil
	}
	if probe.RequiredOutput == "" || !strings.Contains(output.buf.String(), probe.RequiredOutput) {
		return fmt.Errorf("%s image skills require %s support", harness, probe.Contract)
	}
	return nil
}

// PlanSkills describes the files the owner must pin and the corresponding launch settings.
func PlanSkills(name string, r SkillBridgeRequest) (SkillBridge, error) {
	switch name {
	case "codex", "cursor":
		return catalogSkillBridge(name, r)
	case "claude":
		return claudeSkillBridge(r)
	case "opencode":
		return openCodeSkillBridge(r)
	case "stub":
		return SkillBridge{}, nil
	default:
		return SkillBridge{}, ErrUnsupported
	}
}

func (req SkillBridgeRequest) missingSkill(catalog string) bool {
	for _, name := range req.RequiredSkills {
		path := filepath.Join(req.skillDir(name), "SKILL.md")
		if !strings.Contains(catalog, " (file: "+escapeCodexCatalogMetadata(path)+")\n") {
			return true
		}
	}
	return false
}

func (c Config) registerSkills(req SkillBridgeRequest, first bool, prompt string) bool {
	if c.Harness != "codex" || !DescribeMode(c.Mode).Session || len(req.Skills) == 0 {
		return false
	}
	return !first || prompt != "" || !c.Iteration && len(req.RequiredSkills) > 0
}

// PrepareImage sets up a private launch against shared, read-only skills.
// Session callers send the returned text. Process callers use PromptPath.
func (c *Config) PrepareImage(ctx context.Context, dir, prompt string, first bool, req SkillBridgeRequest) (string, error) {
	if !filepath.IsAbs(dir) || !req.absolutePaths() {
		return "", ErrInvalid
	}
	c.MCP = req.MCP
	c.DisabledNativeMCP = req.DisabledNativeMCP
	if err := c.validateMCP(); err != nil {
		return "", err
	}
	req.BridgeDir = filepath.Join(dir, "bridge", c.Harness)
	if c.Harness == "stub" && len(req.SkillDirs) > 0 {
		if err := linkSelected(req); err != nil {
			return "", err
		}
		req.ImageSkillsDir = filepath.Join(req.BridgeDir, "skills")
	}
	if req.ImageSkillsDir != "" || c.env("TARIBOY_SKILLS_DIR") != "" {
		env := c.Env
		if env == nil {
			env = os.Environ()
		}
		c.Env = make([]string, 0, len(env)+1)
		for _, kv := range env {
			if !strings.HasPrefix(kv, "TARIBOY_SKILLS_DIR=") {
				c.Env = append(c.Env, kv)
			}
		}
		if req.ImageSkillsDir != "" {
			c.Env = append(c.Env, "TARIBOY_SKILLS_DIR="+req.ImageSkillsDir)
		}
	}
	if err := c.prepareBridge(ctx, dir, req); err != nil {
		return "", err
	}
	if !first {
		c.Skills.PromptPrefix = ""
	}
	// Send requires nonempty input. Keep the catalog when it is the entire first prompt.
	if c.registerSkills(req, first, prompt) {
		// Only the iteration's App Server can confirm native discovery.
		c.Skills.ImageSkillsDir = req.ImageSkillsDir
		c.Skills.SkillDirs = req.SkillDirs
		c.Skills.RequireNative = req.missingSkill(c.Skills.PromptPrefix)
		for _, skill := range req.Skills {
			c.Skills.SkillNames = append(c.Skills.SkillNames, skill.Name)
		}
		return prompt, nil
	}
	if (c.Harness == "codex" || c.Harness == "cursor") && req.missingSkill(c.Skills.PromptPrefix) {
		return "", ErrUnsupported
	}
	prompt = c.Skills.PromptPrefix + prompt
	c.Skills.PromptPrefix = ""
	if DescribeMode(c.Mode).Session {
		return prompt, nil
	}
	path := filepath.Join(dir, "PROMPT.md")
	if err := os.WriteFile(path, []byte(prompt), 0600); err != nil {
		return "", err
	}
	c.PromptPath = path
	return prompt, nil
}

func (c *Config) prepareBridge(ctx context.Context, dir string, req SkillBridgeRequest) error {
	bridge, err := PlanSkills(c.Harness, req)
	if err != nil {
		return err
	}
	if c.Harness == "opencode" || len(bridge.Plan.Files) > 0 {
		if err := writeBridge(req, bridge.Plan); err != nil {
			return err
		}
	}
	if err := c.ValidateSkills(ctx, bridge.Support); err != nil {
		return err
	}
	c.Skills = bridge.Launch
	if c.Harness == "claude" && c.Proxy != nil {
		return c.prepareClaude(dir)
	}
	return nil
}

func writeBridge(req SkillBridgeRequest, plan BridgePlan) error {
	if len(plan.Files) == 0 && plan.SkillDestination == "" {
		return nil
	}
	if err := os.MkdirAll(req.BridgeDir, 0700); err != nil {
		return err
	}
	if plan.SkillDestination != "" {
		if len(req.SkillDirs) > 0 {
			if err := linkSelected(req); err != nil {
				return err
			}
		} else if err := os.Symlink(req.ImageSkillsDir, filepath.Join(req.BridgeDir, plan.SkillDestination)); err != nil {
			return err
		}
	}
	for _, f := range plan.Files {
		path := filepath.Join(req.BridgeDir, f.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, f.Body, f.Mode); err != nil {
			return err
		}
	}
	return nil
}

// Adapters with a single discovery directory get links scoped to this launch.
func linkSelected(req SkillBridgeRequest) error {
	dir := filepath.Join(req.BridgeDir, "skills")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, d := range req.Skills {
		if !skillDescriptorName.MatchString(d.Name) {
			return ErrInvalid
		}
		if err := os.Symlink(req.skillDir(d.Name), filepath.Join(dir, d.Name)); err != nil {
			return err
		}
	}
	return nil
}
