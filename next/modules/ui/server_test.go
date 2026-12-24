package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func request(h http.Handler, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, nil)
	if r.URL.Host == "" {
		r.Host = "127.0.0.1:18080"
	}
	h.ServeHTTP(w, r)
	return w
}

func TestUIRoutes(t *testing.T) {
	web := fstest.MapFS{
		"index.html":                 {Data: []byte("<html>Workbench</html>")},
		"_next/static/chunks/app.js": {Data: []byte("app()")},
		"_next/static/config.yaml":   {Data: []byte("secret")},
		"module.json":                {Data: []byte("secret")},
		"tariboy-module-ui":          {Data: []byte("secret")},
	}
	h := newHandler(web, Config{}, nil)
	for _, path := range []string{"/", "/w/default/threads/new", "/w/default/s/one/m/demo/info?tab=2",
		"/w/default/m/demo/report.v1", "/w/default/s/one/m/demo/items/DEV%2042.1",
		"/w/default/m/demo/items/file.js"} {
		w := request(h, "GET", path)
		if w.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" {
			t.Error("workbench permits framing", path)
		}
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "Workbench") {
			t.Fatal(path, w)
		}
	}
	for _, path := range []string{"/_next/missing.js", "/_next/static/config.yaml", "/w/default/missing.js",
		"/w/default/s/one/missing.js", "/w/default/m/demo.js", "/w/default/m/demo/../file.js",
		"/w/default/m/demo/items%2ffile.js", "/w/default/m/demo/%2e%2e/file.js",
		"/w/default/%2e%2e/config.yaml", "/w/default/..%2fother", "/w//new", "/w/x/%252e%252e",
		"/config.yaml", "/tariboy-module-ui", "/module.json", "/assets/web/index.html",
		"/rpc", "/api", "/login", "/terminal", "/ui/config/", "/ui/missing", "/ui/modules/foo/old/app.js"} {
		w := request(h, "GET", path)
		if w.Code != 404 || w.Header().Get("Location") != "" || w.Body.Len() != 0 {
			t.Fatal(path, w)
		}
	}
	if w := request(h, "HEAD", "/_next/static/chunks/app.js"); w.Code != 200 || w.Body.Len() != 0 || !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
		t.Fatal(w)
	}
	if w := request(h, "POST", "/"); w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
		t.Fatal(w)
	}
	if w := request(h, "GET", "/ui/config"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "{}" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w)
	}
}

func TestUIHost(t *testing.T) {
	for _, tt := range []struct {
		listen, host string
		status       int
	}{
		{"127.0.0.1:80", "127.0.0.1", 200},
		{"127.0.0.1:80", "127.0.0.1:80", 200},
		{"[::1]:80", "[::1]", 200},
		{"127.0.0.1:80", "other.example", 403},
		{"127.0.0.1:80", "127.0.0.1:18080", 403},
		{"127.0.0.1:8080", "127.0.0.1", 403},
	} {
		w := request(newHandler(nil, Config{Listen: tt.listen}, nil), "GET", "http://"+tt.host+"/ui/config")
		if w.Code != tt.status {
			t.Errorf("%s on %s returned %d", tt.host, tt.listen, w.Code)
		}
	}
}

func TestUIConfig(t *testing.T) {
	cfg := Config{Listen: "127.0.0.1:18080", DefaultServer: &Server{Name: "Local", URL: "http://127.0.0.1:18081", Mode: "local"}}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	h := newHandler(nil, cfg, nil)
	if w := request(h, "GET", "/ui/config"); strings.TrimSpace(w.Body.String()) != `{"default_server":{"name":"Local","url":"http://127.0.0.1:18081","mode":"local"}}` {
		t.Fatal(w)
	}
	if w := request(h, "GET", "https://invalid.example/ui/config"); w.Code != 403 {
		t.Fatal(w)
	}
	for _, listen := range []string{"0.0.0.0:1234", "127.0.0.1:0", "127.0.0.1:65536"} {
		if (Config{Listen: listen}).validate() == nil {
			t.Fatal(listen)
		}
	}
	for _, s := range []Server{
		{"safe", "https://agents.example", "secure"},
		{"bad", "http://agents.example", "local"},
		{"bad", "http://[::1]:8000", "secure"},
		{"bad", "https://u:pw@agents.example", "secure"},
		{"bad", "https://agents.example?token=secret", "secure"},
		{"bad", "http://localhost:65536", "local"},
		{"bad", "https://agents.example", "other"},
	} {
		cfg.DefaultServer = &s
		if (cfg.validate() == nil) != (s.Name == "safe") {
			t.Fatal(s)
		}
	}
}

type catalogClient struct {
	moduleproto.Client
	kind   string
	assets []moduleproto.Asset
}

func (c *catalogClient) Call(ctx context.Context, method string, params, result any) error {
	body, _ := json.Marshal(params)
	if method != "core.module.assets" || string(body) != fmt.Sprintf(`{"kind":%q}`, c.kind) {
		return fmt.Errorf("unexpected call %s %s", method, body)
	}
	*result.(*[]moduleproto.Asset) = c.assets
	return nil
}

func fixture(t *testing.T, name, kind, manifest string) moduleproto.Asset {
	t.Helper()
	pkg := filepath.Join(t.TempDir(), name, "package")
	dir := filepath.Join(pkg, "assets", kind)
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"manifest.json": manifest, "dist/app.js": "activate()", "main.css": "body{}", "secret.js": "secret"} {
		if err := os.WriteFile(filepath.Join(dir, key), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(pkg)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	records, err := moduleproto.CopyAssets(root, nil, kind)
	if err != nil {
		t.Fatal(err)
	}
	return moduleproto.Asset{Name: name, Version: "1.0", Dir: dir, Digest: fmt.Sprintf("%x", sha256.Sum256(records))}
}

func TestUIAssetIsolation(t *testing.T) {
	const manifest = `{"id":"demo","version":"1.0","sdk":"1.0.0","entry":"dist/app.js","styles":["main.css"],"apis":{"required":{"core":"1.0.0"},"optional":{}}}`
	a := fixture(t, "demo", "ui", manifest)
	c := &catalogClient{kind: "ui", assets: []moduleproto.Asset{
		a,
		fixture(t, "demo", "web", manifest),
		fixture(t, "wrong", "ui", manifest),
		fixture(t, "demo", "ui", strings.Replace(manifest, "dist/app.js", "https://evil/app.js", 1)),
		fixture(t, "demo", "ui", strings.Replace(manifest, "main.css", "../main.css", 1)),
		fixture(t, "demo", "ui", strings.Replace(manifest, "main.css", "missing.css", 1)),
		fixture(t, "demo", "ui", strings.Replace(manifest, "1.0.0", "invalid", 1)),
	}}
	h := newHandler(nil, Config{}, c)
	prefix := "/ui/modules/demo/" + a.Digest + "/"
	w := request(h, "GET", "/ui/modules")
	var entries []map[string]any
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &entries) != nil || len(entries) != 1 {
		t.Fatal(w)
	}
	if len(entries[0]) != 7 || entries[0]["entry"] != prefix+"dist/app.js" ||
		!strings.Contains(w.Body.String(), prefix+"main.css") || strings.Contains(w.Body.String(), a.Dir) {
		t.Fatal(w)
	}
	for path, body := range map[string]string{"dist/app.js": "activate()", "main.css": "body{}"} {
		if w := request(h, "GET", prefix+path); w.Code != 200 || w.Body.String() != body {
			t.Fatal(w)
		}
	}
	for _, path := range []string{"manifest.json", "secret.js", "../main.css", "dist%2fapp.js", "%2e%2e/main.css", "config.yaml", ""} {
		if w := request(h, "GET", prefix+path); w.Code != 404 || w.Body.Len() != 0 {
			t.Fatal(w)
		}
	}
	if w := request(h, "GET", "/ui/modules/demo/stale/dist/app.js"); w.Code != 404 {
		t.Fatal(w)
	}
	c.assets = nil
	if w := request(h, "GET", prefix+"main.css"); w.Code != 404 {
		t.Fatal(w)
	}
	c.assets = []moduleproto.Asset{a}
	if err := os.WriteFile(filepath.Join(a.Dir, "dist/app.js"), []byte("altered"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := request(h, "GET", prefix+"dist/app.js"); w.Code != 404 {
		t.Fatal(w)
	}
	c.assets = nil
	if w := request(h, "GET", "/ui/modules"); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal(w)
	}
}

func TestUIStartup(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	schema := "assets/config/schema.json"
	config := filepath.Join(root, "package", schema)
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_MODULE_DATA_DIR", data)
	cfg, err := loadConfig()
	if err != nil || cfg.Listen != "127.0.0.1:8080" || cfg.DefaultServer != nil {
		t.Fatal(cfg, err)
	}
	if err := os.WriteFile(filepath.Join(data, "config.yaml"), []byte("default_server:\n  url: http://127.0.0.1:18081\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadConfig()
	if err != nil || cfg.DefaultServer == nil || *cfg.DefaultServer != (Server{"Local", "http://127.0.0.1:18081", "local"}) {
		t.Fatal(cfg, err)
	}
	c := &catalogClient{kind: "web", assets: []moduleproto.Asset{fixture(t, "other", "web", "{}"), fixture(t, "ui", "ui", "{}")}}
	if _, err := workbench(t.Context(), c); err == nil {
		t.Fatal("accepted another module or asset kind")
	}
	c.assets = append(c.assets, fixture(t, "ui", "web", "{}"))
	if _, err := workbench(t.Context(), c); err != nil {
		t.Fatal(err)
	}
}
