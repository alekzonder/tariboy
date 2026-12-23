package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestPrepareEnvironment(t *testing.T) {
	ctx := t.Context()
	o := Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{"PATH=/old", "PATH=/new", "TARIBOY_PROXY_URL=stale"}}
	o.ThreadIdleTimeout = -1
	if err := o.resolve(); err == nil {
		t.Fatal("accepted negative idle timeout")
	}
	o.ThreadIdleTimeout = 0
	r, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.opts.ThreadIdleTimeout != 15*time.Minute || r.HarnessPath() != "/new" {
		t.Fatal(r.opts.ThreadIdleTimeout, r.HarnessPath())
	}
	cfg := mailAgent(t, r, nil)
	cfg.Effort = "high"
	a, err := r.Agents.Update(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for id, lease := range map[string]string{"direct": "", "proxied": "http://localhost/lease"} {
		r.opts.Prepare = nil
		if lease != "" {
			r.opts.Prepare = func(context.Context, Agent, string) (map[string]string, error) {
				return map[string]string{"TARIBOY_PROXY_URL": lease}, nil
			}
		}
		spec, err := r.prepare(ctx, a, id)
		if err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(spec.IterationDir, "bin")
		if err := os.WriteFile(filepath.Join(bin, "provider"), []byte("client"), 0700); err != nil {
			t.Fatal(err)
		}
		r.release(a.Name, id)
		if _, err := os.Stat(bin); !os.IsNotExist(err) {
			t.Fatal("retained iteration programs", err)
		}
		if _, err := os.Stat(spec.IterationDir); err != nil {
			t.Fatal("lost iteration artifacts", err)
		}
		if spec.Effort != "high" || spec.ProxyURL != lease {
			t.Fatal("lost effort or proxy lease")
		}
		if !slices.Contains(spec.Env, "PATH="+spec.IterationDir+"/bin:/new") {
			t.Error("wrong child PATH")
		}
		for _, kv := range spec.Env {
			if strings.HasPrefix(kv, "TARIBOY_PROXY_URL=") {
				t.Errorf("proxy credential in child environment (lease enabled %t)", lease != "")
			}
		}
	}
}

func TestPreparePrograms(t *testing.T) {
	ctx := t.Context()
	if os.Getenv("TARIBOY_TEST_PROGRAM") == "1" {
		t.Fatal(moduleproto.Serve(ctx, "sample", "1", &rpckit.Registry{}))
	}
	run, err := os.MkdirTemp("/tmp", "prog-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: run, ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, content := range map[string]string{
		"module.json": `{"name":"sample","version":"1","protocol":1,"binary":"server",
			"services":[{"name":"text","methods":["run"]}],
			"tools":[{"name":"run","method":"text.run"}],
			"programs":[{"name":"tcount","tools":["run"]}]}`,
		"server": fmt.Sprintf("#!/bin/sh\nTARIBOY_TEST_PROGRAM=1 exec %q -test.run='^TestPreparePrograms$'\n", exe),
		"tcount": "approved",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Modules.Install(ctx, dir, moduleproto.Permissions{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Modules.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}

	cwd := t.TempDir()
	env := map[string]string{"HOME": cwd, "PATH": "missing:."}
	check := func(granted, copied bool) {
		t.Helper()
		a := Agent{Config: AgentConfig{Name: "bob"}}
		if granted {
			a.Capabilities = []string{"sample.run"}
		}
		bin := t.TempDir()
		if err := r.preparePrograms(ctx, a, bin, cwd, env); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(bin, "tcount"))
		if copied && (err != nil || string(data) != "approved") || !copied && !os.IsNotExist(err) {
			t.Fatalf("want copy=%v, got %q, %v", copied, data, err)
		}
	}
	check(false, false)
	check(true, true)
	if err := os.WriteFile(filepath.Join(cwd, "tcount"), []byte("foreign"), 0700); err != nil {
		t.Fatal(err)
	}
	check(true, false)
}
