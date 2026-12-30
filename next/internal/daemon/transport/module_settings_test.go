package transport

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func TestModuleSettings(t *testing.T) {
	ctx := context.WithValue(t.Context(), credentialsKey{}, credentials{"local", func(bool) bool { return true }})
	base := t.TempDir()
	r, err := core.Open(core.Options{BaseDir: base, RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	check(t, err)
	defer r.Close()
	check(t, r.Start(ctx))
	pkg := t.TempDir()
	check(t, os.MkdirAll(filepath.Join(pkg, "assets/config"), 0700))
	check(t, os.WriteFile(filepath.Join(pkg, "module.json"), []byte(`{"name":"sample","version":"1","protocol":1,"assets":{"config":"assets/config"},"private_assets":["config"]}`), 0600))
	check(t, os.WriteFile(filepath.Join(pkg, "assets/config/schema.json"), []byte(`{"type":"object","properties":{"port":{"type":"integer","default":80,"hint":"$TARIBOY_BASE_DIR"},"password":{"type":"string","secret":true,"default":""}}}`), 0600))
	_, err = r.Modules.Install(ctx, pkg, moduleproto.Permissions{})
	check(t, err)
	s := &Settings{Runtime: r}
	s.Identity.Instance = "first"
	t.Setenv("TARIBOY_SETTINGS_OPERATORS", "")
	if _, err = s.moduleSettings(ctx, struct{}{}); err == nil {
		t.Fatal("read without permission")
	}
	t.Setenv("TARIBOY_SETTINGS_OPERATORS", "local")
	snapshot, err := s.moduleSettings(ctx, struct{}{})
	check(t, err)
	if len(snapshot.Modules) != 1 || len(snapshot.Modules[0].Fields) != 1 || snapshot.Modules[0].Fields[0].Value != "80" || snapshot.Modules[0].Fields[0].Hint != base {
		t.Fatal(snapshot)
	}
	p := configureModuleParams{Name: "sample", Instance: "other", Revision: snapshot.Modules[0].Revision, Changes: map[string]string{"port": "81"}}
	if _, err = s.configureModule(ctx, p); err == nil {
		t.Fatal("wrong daemon")
	}
	p.Instance = snapshot.Instance
	if _, err = s.configureModule(t.Context(), p); err == nil {
		t.Fatal("write without permission")
	}
	out, err := s.configureModule(ctx, p)
	check(t, err)
	if out.Modules[0].Fields[0].Value != "81" {
		t.Fatal(out)
	}
	if _, err = s.configureModule(ctx, p); err == nil {
		t.Fatal("stale revision")
	}
	check(t, os.WriteFile(filepath.Join(base, "modules/sample/package/assets/config/schema.json"), []byte("{}"), 0600))
	out, err = s.moduleSettings(ctx, struct{}{})
	check(t, err)
	if len(out.Modules) != 1 || !out.Modules[0].Unavailable || len(out.Modules[0].Fields) != 0 {
		t.Fatal("unverified schema", out)
	}
}
