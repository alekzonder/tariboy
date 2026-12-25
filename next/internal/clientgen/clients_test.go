package clientgen

import (
	"os"
	"strings"
	"testing"
)

func TestOwnerPackages(t *testing.T) {
	for _, tt := range []struct{ file, owner, caller string }{
		{"../../api/core/openrpc.json", "core", "RpcClient"},
		{"../../api/openapi.json", "http", "Connection"},
		{"../../modules/tasks/api/openrpc.json", "tasks", "RpcClient"},
		{"../../modules/echo/api/openrpc.json", "echo", "RpcClient"},
	} {
		raw, err := os.ReadFile(tt.file)
		if err != nil {
			t.Fatal(err)
		}
		files, err := Generate(raw, "ts")
		if err != nil {
			t.Fatal(err)
		}
		code := string(files[tt.owner])
		for _, want := range []string{"from '@tariboy/client'", "export const version =", "export function create" + title(tt.owner) + "Client(c: " + tt.caller + ")"} {
			if len(files) != 1 || !strings.Contains(code, want) {
				t.Errorf("%s: expected one owner package with %s", tt.owner, want)
			}
		}
	}
}

func TestPrivateCorePackage(t *testing.T) {
	data, err := GeneratePeer()
	if err != nil {
		t.Fatal(err)
	}
	code := string(data)
	for _, want := range []string{"NewClient(c *rpckit.Peer)", "rpckit.WithAPIVersion(ctx, Version)", "core.thread.watch", "core.module.assets", "core.agent.snapshot"} {
		if !strings.Contains(code, want) {
			t.Errorf("missing private API: %s", want)
		}
	}
	for _, forbidden := range []string{"core.thread.respond", "core.iteration.respond", "core.transcript", "daemon.", "sdk.", "WatchEvents"} {
		if strings.Contains(code, forbidden) {
			t.Errorf("operator API exposed on private channel: %s", forbidden)
		}
	}
}

func TestThreadStreamAdapter(t *testing.T) {
	raw, err := os.ReadFile("../../api/core/openrpc.json")
	if err != nil {
		t.Fatal(err)
	}
	files, err := Generate(raw, "go")
	if err != nil {
		t.Fatal(err)
	}
	code := string(files["core"])
	if !strings.Contains(code, " WatchEvents(") || strings.Contains(code, `sdk.Watch(rpckit.WithAPIVersion(ctx, Version), v.c, "core.thread.watch"`) {
		t.Fatal("generated WatchEvents still uses legacy socket-fatal watch")
	}
	if !strings.Contains(code, "sdk.WithStreamDisconnect(ctx, onError)") {
		t.Fatal("generated WatchEvents omits the nonterminal disconnect callback")
	}
}

func TestThreadAttachments(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	for lang, fileType := range map[string]string{"ts": "File[]", "go": "[]io.Reader"} {
		out, err := Generate(raw, lang)
		if err != nil {
			t.Fatal(err)
		}
		for _, required := range []string{"UploadThreadAttachmentsParams", "ThreadAttachmentsInfoResult", fileType} {
			if !strings.Contains(string(out["http"]), required) {
				t.Errorf("%s client missing %s", lang, required)
			}
		}
	}
}
