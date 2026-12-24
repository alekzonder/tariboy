package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func newHandler(web fs.FS, cfg Config, client moduleproto.Client) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		name := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case cfg.Listen != "" && r.Host != cfg.Listen && (r.TLS != nil || r.Host+":80" != cfg.Listen):
			w.WriteHeader(http.StatusForbidden)
		case r.Method != "GET" && r.Method != "HEAD":
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
		case r.URL.RawPath != "" || strings.ContainsAny(name, "\\%\x00") || (name != "" && !fs.ValidPath(name)):
			w.WriteHeader(http.StatusNotFound)
		case name == "ui/config":
			serveJSON(w, r, cfg)
		case name == "ui/modules" || moduleRoute.MatchString(name):
			serveModules(w, r, client)
		case name == "" || name == "index.html", strings.HasPrefix(name, "w/") && path.Ext(name) == "", moduleScreen.MatchString(name):
			serveFile(w, r, web, "index.html")
		case strings.HasPrefix(name, "_next/static/") && webAsset.MatchString(name):
			serveFile(w, r, web, name)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

var webAsset = regexp.MustCompile(`\.(js|css|woff2?|ttf|svg|ico|png|jpe?g|webp|avif)$`)

// Module screen paths can include opaque resource IDs with file extensions.
var moduleScreen = regexp.MustCompile(`^w/[\w-]+/(s/[\w-]+/)?m/[\w-]+/.+`)
var moduleRoute = regexp.MustCompile(`^ui/modules/[a-z][a-z0-9_-]{0,62}/[0-9a-f]{64}/.+\.(js|css)$`)

func serveJSON(w http.ResponseWriter, r *http.Request, data any) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "GET" {
		_ = json.NewEncoder(w).Encode(data)
	}
}

func serveFile(w http.ResponseWriter, r *http.Request, files fs.FS, name string) {
	data, err := fs.ReadFile(files, name)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method == "GET" {
		_, _ = w.Write(data)
	}
}

func discover(ctx context.Context, client moduleproto.Client, kind string) ([]moduleproto.Asset, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var assets []moduleproto.Asset
	err := client.Call(ctx, "core.module.assets", map[string]string{"kind": kind}, &assets)
	return assets, err
}

type manifest struct {
	ID      string   `json:"id"`
	Version string   `json:"version"`
	SDK     string   `json:"sdk"`
	Entry   string   `json:"entry"`
	Styles  []string `json:"styles,omitempty"`
	APIs    struct {
		Required map[string]string `json:"required"`
		Optional map[string]string `json:"optional"`
	} `json:"apis"`
}

type catalogEntry struct {
	manifest
	Digest string `json:"digest"`
}

func serveModules(w http.ResponseWriter, r *http.Request, client moduleproto.Client) {
	assets, err := discover(r.Context(), client, "ui")
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	catalog := r.URL.Path == "/ui/modules"
	list := []catalogEntry{}
	for _, a := range assets {
		prefix := "/ui/modules/" + a.Name + "/" + a.Digest + "/"
		if a.Name == "ui" || filepath.Base(a.Dir) != "ui" || !catalog && !strings.HasPrefix(r.URL.Path, prefix) {
			continue
		}
		files, err := moduleproto.ReadAssets(a)
		if err != nil {
			continue
		}
		m, ok := readManifest(files, a)
		if !ok {
			continue
		}
		m.Entry = prefix + m.Entry
		for i := range m.Styles {
			m.Styles[i] = prefix + m.Styles[i]
		}
		if catalog {
			list = append(list, catalogEntry{m, a.Digest})
		} else if m.Entry == r.URL.Path || slices.Contains(m.Styles, r.URL.Path) {
			serveFile(w, r, files, strings.TrimPrefix(r.URL.Path, prefix))
			return
		}
	}
	if catalog {
		serveJSON(w, r, list)
	} else {
		w.WriteHeader(http.StatusNotFound)
	}
}

var modulePath = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

func readManifest(files fs.FS, a moduleproto.Asset) (manifest, bool) {
	var m manifest
	data, err := fs.ReadFile(files, "manifest.json")
	if err != nil || !json.Valid(data) {
		return m, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || m.ID != a.Name || m.Version != a.Version || !rpckit.ValidAPIVersion(m.SDK) {
		return m, false
	}
	for _, versions := range []map[string]string{m.APIs.Required, m.APIs.Optional} {
		if versions == nil {
			return m, false
		}
		for owner, version := range versions {
			if owner != "core" && !moduleproto.ValidName(owner) || !rpckit.ValidAPIVersion(version) {
				return m, false
			}
		}
	}
	valid := func(name, extension string) bool {
		if !fs.ValidPath(name) || !modulePath.MatchString(name) || path.Ext(name) != extension {
			return false
		}
		info, err := fs.Stat(files, name)
		return err == nil && info.Mode().IsRegular()
	}
	for _, style := range m.Styles {
		if !valid(style, ".css") {
			return m, false
		}
	}
	return m, valid(m.Entry, ".js")
}
