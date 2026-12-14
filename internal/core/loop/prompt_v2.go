package loop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/imagecontract"
)

func ReadPromptTemplate(imageDir, trustedSHA string) (image.PromptTemplate, error) {
	data, err := os.ReadFile(filepath.Join(imageDir, "prompt", "template.json"))
	if err != nil {
		return image.PromptTemplate{}, fmt.Errorf("read image prompt template: %w", err)
	}
	var template image.PromptTemplate
	if err := json.Unmarshal(data, &template); err != nil {
		return image.PromptTemplate{}, fmt.Errorf("parse image prompt template: %w", err)
	}
	if err := image.ValidatePromptTemplate(template); err != nil {
		return image.PromptTemplate{}, err
	}
	if trustedSHA == "" || template.SHA256 != trustedSHA {
		return image.PromptTemplate{}, fmt.Errorf("image prompt template does not match trusted iteration identity")
	}
	return template, nil
}

type RuntimePromptValues struct {
	Identity        string
	Workdir         string
	Context         string
	Messages        string
	AwaitingReplies string
	UserPrompt      string
	OneShot         string
	Mode            string // the mode's name
	ModeText        string // slot "mode"
	Goal            string // slot "goal"; "" means the core's default
}

func FormatRuntimeIdentity(agentName, imageRef, imageVersion, imageDigest, cwd, iterationID string) string {
	lines := []string{"# You are agent " + agentName, "image: " + imageRef}
	if imageVersion != "" {
		lines = append(lines, "image-version: "+imageVersion)
	}
	lines = append(lines, "image-digest: "+imageDigest, "cwd: "+cwd)
	if iterationID != "" {
		lines = append(lines, "iteration: "+iterationID)
	}
	return strings.Join(lines, "\n")
}

// FormatTaskProcessingOrder is platform-owned, independent of image placeholders.
// Only generated headings are removed or nested; input text stays literal.
// The mode line and the Goal section are the texts of iteration.prepare
// (Mode, ModeText, Goal), written as they are.
func FormatTaskProcessingOrder(values RuntimePromptValues) (string, error) {
	mode, err := formatIterationMode(values.Mode, values.ModeText)
	if err != nil {
		return "", err
	}
	oneShot := values.OneShot
	if strings.TrimSpace(oneShot) == "" {
		oneShot = "No one-shot instruction for this iteration."
	}
	messages := strings.TrimPrefix(values.Messages, "# Messages\n")
	if strings.TrimSpace(messages) == "" {
		messages = "No incoming messages for this iteration."
	}
	if values.AwaitingReplies != "" {
		messages += "\n\n### Awaiting replies\n" + strings.TrimPrefix(values.AwaitingReplies, "# Awaiting replies\n")
	}
	goal := values.Goal
	if strings.TrimSpace(goal) == "" {
		goal = noGoalText
	}
	return "# Task Processing Order\n\n" +
		"Process the following inputs in order: one-shot, then messages, then goal.\n" +
		"If an input is absent, continue to the next section; do not run commands merely to look for that absent input.\n\n" +
		mode + "\n\n" +
		"## One-shot\n\n" + oneShot + "\n\n## Messages\n\n" + messages + "\n\n## Goal\n\n" + goal, nil
}

func FormatRuntimeWorkdir(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve managed workdir: %w", err)
	}
	return "workdir: " + absolute, nil
}

func RenderPromptTemplate(template image.PromptTemplate, imageDir string, values RuntimePromptValues) (string, error) {
	if err := image.ValidatePromptTemplate(template); err != nil {
		return "", err
	}
	runtime := map[string]string{
		"identity": values.Identity, "context": values.Context,
		// Older templates remain valid; these inputs are rendered once above them.
		"goal": "", "messages": "", "awaiting-replies": "", "one-shot": "",
		"user-prompt": values.UserPrompt,
		"workdir":     values.Workdir,
	}
	root, err := filepath.Abs(imageDir)
	if err != nil {
		return "", err
	}
	order, err := FormatTaskProcessingOrder(values)
	if err != nil {
		return "", err
	}
	parts := []string{order}
	for i, entry := range template.Entries {
		var body string
		switch entry.Kind {
		case "runtime":
			value, ok := runtime[entry.Runtime]
			if !ok {
				return "", fmt.Errorf("template entry %d: unknown runtime placeholder %q", i, entry.Runtime)
			}
			body = strings.TrimRight(value, "\n")
			if body != "" {
				switch entry.Runtime {
				case "context":
					body = "# Agent Context\n\n" + body
				}
			}
			if body != "" {
				heading := "# [runtime: " + entry.Runtime + "]"
				capability, _ := imagecontract.Runtime(entry.Runtime)
				if skill := capability.Skill; skill != "" {
					body = fmt.Sprintf("%s\n\nUse the `%s` skill for this runtime data.\n\n%s", heading, skill, body)
				} else {
					body = heading + "\n\n" + body
				}
			}
		case "file":
			if filepath.IsAbs(entry.ArchivePath) {
				return "", fmt.Errorf("template entry %d: unsafe absolute layer path", i)
			}
			candidate := filepath.Join(root, filepath.FromSlash(entry.ArchivePath))
			rel, err := filepath.Rel(root, candidate)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("template entry %d: layer path escapes image", i)
			}
			info, err := os.Lstat(candidate)
			if err != nil || !info.Mode().IsRegular() {
				return "", fmt.Errorf("template entry %d: layer is not a regular file", i)
			}
			data, err := os.ReadFile(candidate)
			if err != nil {
				return "", fmt.Errorf("template entry %d: %w", i, err)
			}
			sum := sha256.Sum256(data)
			if int64(len(data)) != entry.Size || hex.EncodeToString(sum[:]) != entry.SHA256 {
				return "", fmt.Errorf("template entry %d: layer integrity mismatch", i)
			}
			body = string(data)
		default:
			return "", fmt.Errorf("template entry %d: unknown kind %q", i, entry.Kind)
		}
		body = strings.TrimRight(body, "\n")
		if body != "" {
			parts = append(parts, body)
		}
	}
	return strings.Join(parts, "\n\n") + "\n", nil
}
