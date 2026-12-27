package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	coreclient "github.com/alekzonder/tariboy/next/sdk/go/core"
	httpclient "github.com/alekzonder/tariboy/next/sdk/go/http"
)

func TestAttachmentClients(t *testing.T) {
	rpc := new(rpckit.Registry)
	rpc.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method != "core.thread.send" || rpckit.APIVersion(ctx) != "1.8.0" || strings.Contains(string(params), "attachment_batch_id") {
			t.Errorf("wrong send: %s %s", method, params)
		}
		return struct{}{}, nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openrpc.json":
			io.WriteString(w, `{"x-tariboy-apis":{"core":"1.8.0"},"methods":[{"name":"core.thread.send","x-tariboy-transports":["http"]}]}`)
		case "/rpc":
			rpc.ServeHTTP(w, r)
		case "/thread-attachments":
			var meta httpclient.UploadThreadAttachmentsParams
			if json.Unmarshal([]byte(r.FormValue("metadata")), &meta) != nil || meta.ThreadId != "t" || len(meta.Files) != 1 || meta.Files[0].Name != "log" {
				t.Error("missing typed metadata")
			}
			io.WriteString(w, `{"batch_id":"b","files":[{"name":"log","size":0,"path":"/tmp/1"}]}`)
		case "/thread-attachments/info":
			io.WriteString(w, `{"batches":[{"batch_id":"b","files":[{"name":"log","size":0,"path":"/tmp/1"}]}]}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	c, err := sdk.New(server.URL, sdk.Options{Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	h := httpclient.NewClient(c)
	batch, err := h.UploadThreadAttachments(t.Context(), httpclient.UploadThreadAttachmentsParams{
		ThreadId: "t", InstallationId: "i", PrincipalId: "p", Cwd: "/app", Files: []httpclient.SchemaAttachmentInput{{Name: "log"}},
	}, []io.Reader{strings.NewReader("")})
	if err != nil || batch.BatchId != "b" || len(batch.Files) != 1 {
		t.Fatal(batch, err)
	}
	info, err := h.ThreadAttachmentsInfo(t.Context(), httpclient.ThreadAttachmentsInfoParams{ThreadId: "t", BatchIds: []string{batch.BatchId}})
	if err != nil || len(info.Batches) != 1 || len(info.Batches[0].Files) != 1 || info.Batches[0].Files[0].Path != "/tmp/1" {
		t.Fatal(info, err)
	}
	send := coreclient.NewClient(c).Core.Thread.Send
	params := coreclient.CoreThreadSendParams{Id: "t", Text: "hello"}
	if _, err := send(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	params.AttachmentBatchId = &batch.BatchId
	if _, err := send(t.Context(), params); !errors.Is(err, sdk.ErrIncompatible) {
		t.Fatalf("attachment send reached old server: %v", err)
	}
}

func TestLibraryOldServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openrpc.json" {
			t.Error("old server received environment", r.URL.Path)
		}
		io.WriteString(w, `{"x-tariboy-apis":{"core":"1.12.0"},"methods":[{"name":"core.thread.send","x-tariboy-transports":["http"]}]}`)
	}))
	defer server.Close()
	c, err := sdk.New(server.URL, sdk.Options{Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p := coreclient.CoreThreadSendParams{Id: "id", Text: "test", AttachmentBatchId: new("a"), Environment: new(coreclient.SchemaCoreThreadEnvironmentChange)}
	if _, err := coreclient.NewClient(c).Core.Thread.Send(t.Context(), p); !errors.Is(err, sdk.ErrIncompatible) {
		t.Fatal(err)
	}
}
