package sdk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAttachmentTransport(t *testing.T) {
	large := strings.Repeat("x", 1<<20+1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test" {
			t.Errorf("wrong method or credentials")
		}
		switch r.URL.Path {
		case "/proxy/thread-attachments":
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			for i, want := range []string{`{"thread_id":"t"}`, "", large} {
				p, err := reader.NextPart()
				if err != nil {
					t.Error(err)
					return
				}
				b, err := io.ReadAll(p)
				if err != nil || p.FormName() != []string{"metadata", "file", "file"}[i] || string(b) != want {
					t.Errorf("wrong multipart part %d", i)
				}
			}
			if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
				t.Error("unexpected multipart tail")
			}
			io.WriteString(w, `{"batch_id":"b"}`)
		case "/proxy/thread-attachments/info":
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != `{"thread_id":"t"}` || r.Header.Get("Content-Type") != "application/json" {
				t.Error("wrong info payload")
			}
			io.WriteString(w, `{"batches":[]}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	c := client(t, server.URL+"/proxy", Options{Bearer: "test"})
	meta := map[string]string{"thread_id": "t"}
	var result map[string]string
	check(t, c.UploadThreadAttachments(t.Context(), meta, []io.Reader{strings.NewReader(""), strings.NewReader(large)}, &result))
	if result["batch_id"] != "b" {
		t.Fatal(result)
	}
	check(t, c.HTTP(t.Context(), "/thread-attachments/info", meta, nil))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.UploadThreadAttachments(ctx, meta, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestAttachmentUploadStopsOnConnectionClose(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-release
	}))
	defer server.Close()
	defer close(release)
	c := client(t, server.URL, Options{Anonymous: true})
	done := make(chan error, 1)
	go func() {
		done <- c.UploadThreadAttachments(t.Context(), struct{}{}, []io.Reader{strings.NewReader("x")}, nil)
	}()
	await(t, started)
	check(t, c.Close())
	if err := await(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("close did not interrupt the request: %v", err)
	}
}
