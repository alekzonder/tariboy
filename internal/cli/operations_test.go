package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/apierror"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/operatorproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// fakeOperationCaller answers the CLI's build calls with a scripted operation.
type fakeOperationCaller struct {
	logs   []string
	reads  int
	final  modproto.Operation
	posted map[string]any
}

func (f *fakeOperationCaller) Call(method, route string, body any) (json.RawMessage, error) {
	switch {
	case method == http.MethodPost:
		f.posted = body.(map[string]any)
		return json.Marshal(modproto.OperationStarted{Operation: modproto.Operation{ID: 7, Title: "image build demo", Status: operations.StatusRunning}})
	case strings.HasSuffix(route, "/log"):
		chunk := operatorproto.OperationLog{ID: 7, Available: true, Offset: int64(f.reads)}
		if f.reads < len(f.logs) {
			chunk.Content = f.logs[f.reads]
		}
		f.reads++
		chunk.Next, chunk.Size, chunk.Finished = int64(f.reads), int64(f.reads), f.reads >= len(f.logs)
		return json.Marshal(chunk)
	default:
		return json.Marshal(f.final)
	}
}

func TestBuildLocalPrintsLogThenResult(t *testing.T) {
	t.Parallel()
	layers := 2
	fake := &fakeOperationCaller{
		logs:  []string{"parse x\n", "succeeded\n"},
		final: modproto.Operation{ID: 7, Status: operations.StatusSucceeded, ImageResult: &modproto.ImageBuildResult{Name: "demo", Tag: "latest", Digest: "abc", Layers: &layers}},
	}
	var out, errOut bytes.Buffer
	c := &Ctx{Out: &out, ErrOut: &errOut}
	if _, err := runBuildLocal(c, registry.Request{Ctx: context.Background(), Params: registry.Params{"name": "demo", "detach": false}}, fake, "/api/images/build"); err != nil {
		t.Fatal(err)
	}
	if fake.posted["initiator"] != "cli" || fake.posted["detach"] != nil {
		t.Fatalf("posted = %v", fake.posted)
	}
	if errOut.String() != "operation 7: image build demo\nparse x\nsucceeded\n" {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if !strings.Contains(out.String(), "digest: abc\n") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestBuildLocalFailsWithOperationError(t *testing.T) {
	t.Parallel()
	fake := &fakeOperationCaller{logs: []string{"failed\n"}, final: modproto.Operation{ID: 7, Status: operations.StatusFailed, ErrorCode: "bad_imagefile", ErrorMessage: "line 2"}}
	c := &Ctx{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}
	_, err := runBuildLocal(c, registry.Request{Ctx: context.Background(), Params: registry.Params{}}, fake, "/api/images/build")
	var ue apierror.UserError
	if !errors.As(err, &ue) || ue.Code != "bad_imagefile" || ue.Msg != "line 2" {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildLocalDetachPrintsOnlyTheID(t *testing.T) {
	t.Parallel()
	fake := &fakeOperationCaller{}
	var out bytes.Buffer
	c := &Ctx{Out: &out, ErrOut: &bytes.Buffer{}}
	if _, err := runBuildLocal(c, registry.Request{Ctx: context.Background(), Params: registry.Params{"detach": true}}, fake, "/api/images/build"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "operation: 7\n" || fake.reads != 0 {
		t.Fatalf("stdout = %q, log reads %d", out.String(), fake.reads)
	}
}
