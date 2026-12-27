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
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func (r *Runtime) spec(name, id string) execution.Spec {
	return execution.Spec{Agent: name, IterationID: id, IterationDir: filepath.Join(r.agentDir(name), "iterations", id), Socket: r.socket(id, "shim"), ShimBin: r.opts.ShimBin}
}

func (r *Runtime) prepare(ctx context.Context, a Agent, id string) (execution.Spec, error) {
	s := r.spec(a.Name, id)
	s.PrepareProxy = r.opts.PrepareProxy
	dir := r.agentDir(a.Name)
	img, err := r.Images.store.Prepare(a.Digest)
	if err != nil {
		return s, err
	}
	s.Image = imageResources(a.Image, img)
	s.Harness, s.Model, s.Effort, s.Mode = a.Harness, a.Model, a.Effort, a.ExecutionMode
	s.SessionID, s.SessionPolicy, s.PermissionMode = a.SessionID, a.SessionPolicy, a.PermissionMode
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
	s.Prompt = img.Render() + a.Prompt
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
	if err := r.preparePrograms(ctx, a, bin, s.CWD, env); err != nil {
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
				return nil, diagnostickit.New("proxy.route", fmt.Sprintf("%s %s: proxy lease unavailable", a.Harness, a.ExecutionMode))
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

func (r *Runtime) preparePrograms(ctx context.Context, a Agent, bin, cwd string, env map[string]string) error {
	for _, session := range r.host.Active() {
		m := session.Manifest
		for i, p := range m.Programs {
			if !slices.ContainsFunc(p.Tools, func(tool string) bool { return slices.Contains(a.Capabilities, m.Name+"."+tool) }) {
				continue
			}
			if programConflict(env["PATH"], env["HOME"], cwd, m.Name, p.Name) {
				r.opts.Logger.Warn("module program conflicts with PATH, use ttool instead", "agent", a.Name, "module", m.Name, "program", p.Name)
				continue
			}
			if err := r.host.CopyProgram(ctx, session, i, bin); err != nil {
				return err
			}
		}
	}
	return nil
}

func programConflict(path, home, cwd, owner, name string) bool {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
		file := filepath.Join(dir, name)
		if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
			continue
		}
		provider, _, err := moduleproto.LinkedProgram(home, file)
		return err != nil || provider != owner
	}
	return false
}

func imageResources(name string, img image.Prepared) harnesskit.SkillBridgeRequest {
	var req harnesskit.SkillBridgeRequest
	req.ImageName, req.ImageDigest, req.ImageSkillsDir = name, img.Digest, img.SkillsDir
	for _, d := range img.Descriptors {
		req.Skills = append(req.Skills, harnesskit.SkillDescriptor{Name: d.Name, Description: d.Description, TreeSHA256: d.TreeSHA256})
	}
	for _, server := range img.Servers {
		req.MCP = append(req.MCP, harnesskit.MCPServer{
			Name: server.Name, Command: filepath.Join(img.SnapshotDir, server.ArchiveRoot, server.Command), Args: server.Args,
		})
	}
	return req
}
