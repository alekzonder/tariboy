package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestDefinitions(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range a.Commands {
		c := cmd.Definition
		if c == nil || c.Path != strings.Join(cmd.Path, ".") || c.Validate() != nil || c.Description == "" || len(c.Examples) == 0 {
			t.Fatalf("incomplete %s", cmd.Method)
		}
		for _, f := range c.Fields {
			if f.Help == "" {
				t.Error(cmd.Method, f.Key)
			}
		}
		if cmd.Method == "core.image.build" {
			p, e := c.Parse([]string{".", "-n", "test", "--tag", "a", "-t", "b", "--no-cache"})
			if e != nil || p["no_cache"] != true || p["name"] != "test" || len(p["tags"].([]string)) != 2 {
				t.Fatal(e, p)
			}
			if _, e := c.Parse([]string{".", "test"}); e == nil {
				t.Fatal("name accepted positionally")
			}
		}
	}
	var e *rpckit.Error
	if err := a.Registry.Call(t.Context(), "core.image.build", map[string]string{"source": "."}, nil); !errors.As(err, &e) || e.Code != -32602 || !strings.Contains(e.Message, "name") {
		t.Fatal(err)
	}
}
func TestFindings(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	secret := errors.New("private-cause-123")
	problem := diagnostickit.New("image.prompt_not_found", "Missing prompt").WithField("prompts[0].file").WithCause(secret)
	err = a.publicError(t.Context(), "core.image.build", errors.Join(problem, secret))
	var rpc *rpckit.Error
	if !errors.As(err, &rpc) || rpc.Message != "Missing prompt" {
		t.Fatal(err)
	}
	b, _ := json.Marshal(rpc)
	if strings.Contains(string(b), secret.Error()) || !strings.Contains(string(b), "image.prompt_not_found") {
		t.Fatal(string(b))
	}
	if a.publicError(t.Context(), "core.image.build", secret).Error() == "core.image.build failed" {
		t.Fatal("no actionable fallback")
	}
}
func TestLogErrorCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	l, err := logkit.Open(path, logkit.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	a := &API{Registry: new(rpckit.Registry), logger: l.Logger}
	if err := bind(a, "core.image.list", "List images", "", "", func(context.Context, struct{}) (int, error) { return 0, errors.New("private-cause-123") }); err != nil {
		t.Fatal(err)
	}
	var rpc *rpckit.Error
	ctx := logkit.WithIDs(t.Context(), "req99", 0)
	if !errors.As(a.Registry.Call(ctx, "core.image.list", nil, nil), &rpc) {
		t.Fatal("no error")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{string(data), string(rpc.Data)} {
		if strings.Contains(s, "private-cause-123") || !strings.Contains(s, "core.image.list") || !strings.Contains(s, "internal_error") || !strings.Contains(s, "req99") {
			t.Fatal(s)
		}
	}
}

func TestMissingImageDiagnostic(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var rpc *rpckit.Error
	if !errors.As(a.publicError(t.Context(), "core.image.inspect", imgstore.ErrNotFound), &rpc) || !strings.Contains(string(rpc.Data), "image.not_found") {
		t.Fatal(rpc)
	}
}

func TestIterationDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		method string
		err    error
		code   string
	}{
		{"send", harnesskit.ErrBusy, "iteration.busy"},
		{"send", harnesskit.ErrUnsupported, "iteration.no_steering"},
		{"send-keys", errors.New(harnesskit.ErrInvalid.Error()), "iteration.invalid_keys"},
		{"screen", harnesskit.ErrUnsupported, "iteration.no_terminal"},
		{"history", harnesskit.ErrSessionLost, "iteration.unavailable"},
		{"resize", errors.New(harnesskit.ErrClosed.Error()), "iteration.detached"},
		{"resize", errors.New(harnesskit.ErrInvalid.Error()), "iteration.dimensions"},
	} {
		if got := fallback("core.iteration."+tc.method, tc.err); got.Code != tc.code {
			t.Errorf("%s: got %s, want %s", tc.method, got.Code, tc.code)
		}
	}
}
