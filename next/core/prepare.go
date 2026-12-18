package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/internal/image"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func (r *Runtime) spec(name, id string) execution.Spec {
	return execution.Spec{Agent: name, IterationID: id, IterationDir: filepath.Join(r.agentDir(name), "iterations", id), Socket: r.socket(id, "shim"), ShimBin: r.opts.ShimBin}
}

func (r *Runtime) prepare(ctx context.Context, a Agent, id, trigger, prompt string) (execution.Spec, error) {
	s := r.spec(a.Name, id)
	dir := r.agentDir(a.Name)
	img, err := image.Prepare(dir, a.Digest)
	if err != nil {
		return s, err
	}
	s.ImageName, s.ImageDigest, s.ImageSkillsDir = img.Name, img.Digest, img.SkillsDir
	for _, d := range img.Descriptors {
		s.Skills = append(s.Skills, harnesskit.SkillDescriptor{Name: d.Name, Description: d.Description, TreeSHA256: d.TreeSHA256})
	}
	s.Harness, s.Model, s.Effort, s.Interactive = a.Harness, a.Model, a.Effort, a.ExecutionMode == "tmux"
	if a.TimeoutSeconds > 0 {
		s.Deadline = time.Now().Add(time.Duration(a.TimeoutSeconds) * time.Second)
	}
	s.CWD = a.CWD
	if s.CWD == "" {
		s.CWD = filepath.Join(dir, "work")
		if err := os.MkdirAll(s.CWD, 0700); err != nil {
			return s, err
		}
	}
	s.Prompt = img.Render(map[string]string{"identity": a.Name, "user-prompt": a.Prompt, "messages": prompt, "workdir": s.CWD})
	if !slices.Contains(img.Runtime, "user-prompt") && a.Prompt != "" {
		s.Prompt += "\n" + a.Prompt
	}
	if prompt != "" && !slices.Contains(img.Runtime, "messages") {
		s.Prompt += "\n" + prompt
	}
	if a.ExecutionMode == "session" {
		envPrompt := "Iteration " + id + " (" + trigger + ")\n"
		if a.SessionID != "" {
			s.Prompt = envPrompt + prompt
		} else {
			s.Prompt = envPrompt + s.Prompt
			if len(s.Skills) > 0 {
				s.Prompt = harnesskit.SkillCatalog(harnesskit.SkillBridgeRequest{ImageSkillsDir: s.ImageSkillsDir, Skills: s.Skills}) + s.Prompt
			}
		}
	}
	bin := filepath.Join(s.IterationDir, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		return s, err
	}
	if err := os.Symlink(r.opts.MailBin, filepath.Join(bin, "tmail")); err != nil {
		return s, err
	}
	env, err := r.prepareEnvironment(ctx, a, &s)
	if err != nil {
		return s, err
	}
	token, err := r.newTools(a.Name, id, s.IterationDir)
	if err != nil {
		return s, err
	}
	env["PATH"] = bin + ":" + env["PATH"]
	if err := os.WriteFile(filepath.Join(bin, "ttool"), []byte(`#!/bin/sh
exec "$TARIBOY_SHIM_BIN" tool "$@"
`), 0700); err != nil {
		return s, err
	}
	env["TARIBOY_SHIM_BIN"] = r.opts.ShimBin
	if a.ExecutionMode == "session" {
		env["TARIBOY_SKILLS_DIR"] = s.ImageSkillsDir
	}
	env["TARIBOY_AGENT"] = a.Name
	env["TARIBOY_ITERATION"] = id
	env["TARIBOY_BASE_DIR"] = r.opts.BaseDir
	env["TARIBOY_RUNTIME_DIR"] = r.opts.RuntimeDir
	env["TARIBOY_TOOLS_SOCKET"] = r.toolPath(id)
	env["TARIBOY_TOOLS_TOKEN"] = token
	for k, v := range env {
		s.Env = append(s.Env, k+"="+v)
	}
	return s, nil
}

func (r *Runtime) prepareEnvironment(ctx context.Context, a Agent, s *execution.Spec) (map[string]string, error) {
	env := map[string]string{}
	for _, kv := range r.opts.Environment {
		key, value, ok := strings.Cut(kv, "=")
		if ok {
			env[key] = value
		}
	}
	if r.opts.Prepare != nil {
		extra, err := r.opts.Prepare(ctx, a, s.IterationID)
		if err != nil {
			return nil, err
		}
		for k, v := range extra {
			env[k] = v
		}
		if url, ok := extra["TARIBOY_PROXY_URL"]; ok {
			if url == "" {
				return nil, diagnostickit.New("proxy.route", fmt.Sprintf("%s %s version unknown: proxy lease unavailable", a.Harness, a.ExecutionMode))
			}
			s.ProxyURL = url
			delete(env, "TARIBOY_PROXY_URL")
		}
	}
	if env["PATH"] == "" {
		return nil, errors.New("agent PATH is empty")
	}
	return env, nil
}
