package modkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestLatestImagesClient(t *testing.T) {
	t.Parallel()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.RequestURI != "/api/module/v1/images/latest" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request %s %s or missing authentication", r.Method, r.RequestURI)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"names":["writer","absent","legacy","broken"]}` {
			t.Errorf("body=%s err=%v", body, err)
		}
		io.WriteString(w, `{"ok":true,"result":{"rows":[
			{"name":"writer","status":"built","version":"1.2.3","error":""},
			{"name":"absent","status":"missing","version":"","error":""},
			{"name":"legacy","status":"unversioned","version":"","error":""},
			{"name":"broken","status":"error","version":"","error":"bad archive"}
		]}}`)
	}))
	req := modproto.LatestImagesRequest{Names: []string{"writer", "absent", "legacy", "broken"}}
	got, err := NewClient(sock, "test-token").LatestImages(t.Context(), req)
	want := []modproto.LatestImage{
		{Name: "writer", Status: "built", Version: "1.2.3"},
		{Name: "absent", Status: "missing"},
		{Name: "legacy", Status: "unversioned"},
		{Name: "broken", Status: "error", Error: "bad archive"},
	}
	if err != nil || !slices.Equal(got.Rows, want) {
		t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
}

func TestLatestImagesClientRejectsBadReplies(t *testing.T) {
	t.Parallel()
	req := modproto.LatestImagesRequest{Names: []string{"a", "b"}}
	const a = `{"name":"a","status":"built","version":"1.0.0","error":""}`
	const b = `{"name":"b","status":"missing","version":"","error":""}`
	for name, rows := range map[string]string{
		"malformed":    a + `,{"name":"b","status":"missing","version":""}`,
		"missing":      a,
		"reordered":    b + "," + a,
		"extra":        a + "," + b + "," + a,
		"inconsistent": a + `,{"name":"b","status":"missing","version":"1.0.0","error":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := readClient(t, "images/latest", readReply(200, `{"ok":true,"result":{"rows":[`+rows+`]}}`))
			if got, err := c.LatestImages(t.Context(), req); err == nil || got.Rows != nil {
				t.Fatalf("invalid response yielded %+v, %v", got, err)
			}
		})
	}
}

func TestLatestImagesClientErrors(t *testing.T) {
	t.Parallel()
	req := modproto.LatestImagesRequest{Names: []string{"a"}}
	c := readClient(t, "images/latest", readReply(503, `{"ok":false,"error":{"code":"unavailable","message":"down"}}`))
	got, err := c.LatestImages(t.Context(), req)
	var core *modproto.ServiceError
	if !errors.As(err, &core) || core.Status != 503 || core.Code != "unavailable" || got.Rows != nil {
		t.Fatalf("core refusal yielded %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := c.LatestImages(ctx, req); !errors.Is(err, context.Canceled) || got.Rows != nil {
		t.Fatalf("cancelled request yielded %+v, %v", got, err)
	}
}
