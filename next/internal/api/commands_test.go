package api

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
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
			p, e := c.Parse([]string{".", "-n", "test", "--tag", "a", "-t", "b"})
			if e != nil || p["name"] != "test" || len(p["tags"].([]string)) != 2 {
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
	secret := errors.New("private-cause-123")
	problem := diagnostickit.New("image.prompt_not_found", "Missing prompt").WithField("prompts[0].file").WithCause(secret)
	err := publicError(t.Context(), "core.image.build", errors.Join(problem, secret))
	var rpc *rpckit.Error
	if !errors.As(err, &rpc) || rpc.Message != "Missing prompt" {
		t.Fatal(err)
	}
	b, _ := json.Marshal(rpc)
	if strings.Contains(string(b), secret.Error()) || !strings.Contains(string(b), "image.prompt_not_found") {
		t.Fatal(string(b))
	}
	if publicError(t.Context(), "core.image.build", secret).Error() == "core.image.build failed" {
		t.Fatal("no actionable fallback")
	}
}
