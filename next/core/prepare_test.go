package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
