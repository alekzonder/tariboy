package modkit

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const imagePayload = "\x1f\x8b\x00\xffrunnable"
const imageInstalled = `{"ok":true,"result":{"ref":"demo:latest","digest":"image-id","reused":false}}`
const imageValidated = `{"ok":true,"result":{"valid":true}}`
const imageRefused = `{"ok":false,"error":{"code":"image_import_failed","message":"capability missing","details":{"id":9007199254740993}}}`

func transferArtifact() modproto.ImageArtifact {
	return modproto.ImageArtifact{
		Ref: "demo:latest", Digest: "image-id", Capabilities: []string{"tasks", "context"},
		Size: int64(len(imagePayload)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(imagePayload))),
	}
}

func transferFrame(t *testing.T, target *string) string {
	t.Helper()
	header, err := modproto.ImageTransferHeader(transferArtifact(), target)
	if err != nil {
		t.Fatal(err)
	}
	return string(header) + imagePayload
}

// Exercise the real transport and require one authenticated attempt.
func transferClient(t *testing.T, op string, reply http.HandlerFunc) *Client {
	t.Helper()
	var attempts atomic.Int32
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) != 1 || r.Method != "POST" || r.URL.RequestURI() != modproto.APIPrefix+"images/"+op || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request %s %s or missing authentication", r.Method, r.URL)
			return
		}
		reply(w, r)
	}))
	t.Cleanup(func() {
		if n := attempts.Load(); n != 1 {
			t.Errorf("got %d attempts, want one", n)
		}
	})
	return NewClient(sock, "test-token")
}

func TestImageArtifactTransfer(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"export", "validate", "apply"} {
		t.Run(op, func(t *testing.T) {
			target := ""
			frame := transferFrame(t, nil)
			request, media, reply := frame, "application/octet-stream", imageValidated
			switch op {
			case "apply":
				request, reply = transferFrame(t, &target), imageInstalled
			case "export":
				request, media, reply = `{"ref":"demo:latest"}`, "application/json", frame
			}
			c := transferClient(t, op, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != request || r.ContentLength != int64(len(request)) || len(r.TransferEncoding) != 0 || r.Header.Get("Content-Type") != media {
					t.Errorf("request headers %v, length %d, body %q, err=%v", r.Header, r.ContentLength, body, err)
				}
				w.Header().Set("Content-Type", "application/json")
				if op == "export" {
					w.Header().Set("Content-Type", "application/octet-stream")
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(reply)))
				io.WriteString(w, reply)
			})
			artifact := transferArtifact()
			upload := &borrowedImage{Reader: strings.NewReader(imagePayload)}
			switch op {
			case "export":
				got, body, err := c.OpenImageArtifact(t.Context(), artifact.Ref)
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(body)
				if closeErr := body.Close(); closeErr != nil || err != nil || !reflect.DeepEqual(got, artifact) || string(data) != imagePayload {
					t.Fatalf("got %+v %q read=%v close=%v", got, data, err, closeErr)
				}
			case "validate":
				if err := c.ValidateImageArtifact(t.Context(), artifact, upload); err != nil {
					t.Fatal(err)
				}
			case "apply":
				got, err := c.InstallImageArtifact(t.Context(), artifact, target, upload)
				if err != nil || got != (modproto.ImageInstallResult{Ref: artifact.Ref, Digest: artifact.Digest}) {
					t.Fatalf("got %+v err=%v", got, err)
				}
			}
			if upload.closed.Load() {
				t.Fatal("closed caller's upload")
			}
		})
	}
}

type borrowedImage struct {
	io.Reader
	closed atomic.Bool
}

func (r *borrowedImage) Close() error { r.closed.Store(true); return nil }

func TestImageArtifactServiceError(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"export", "validate", "apply"} {
		t.Run(op, func(t *testing.T) {
			c := transferClient(t, op, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				io.WriteString(w, imageRefused)
			})
			var err error
			switch op {
			case "export":
				_, _, err = c.OpenImageArtifact(t.Context(), "demo")
			case "validate":
				err = c.ValidateImageArtifact(t.Context(), transferArtifact(), strings.NewReader(imagePayload))
			case "apply":
				_, err = c.InstallImageArtifact(t.Context(), transferArtifact(), "other", strings.NewReader(imagePayload))
			}
			var se *modproto.ServiceError
			if !errors.As(err, &se) || se.Status != 409 || se.Code != "image_import_failed" || se.Msg != "capability missing" || se.Data["id"] != json.Number("9007199254740993") || errors.Is(err, ErrImageInstallUnknown) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestImageArtifactUploadReplies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, op string
		status   int
		reply    string
	}{
		{"false", "validate", 200, `{"ok":true,"result":{"valid":false}}`},
		{"missing valid", "validate", 200, `{"ok":true,"result":{}}`},
		{"missing reuse", "apply", 200, `{"ok":true,"result":{"ref":"demo:latest","digest":"image-id"}}`},
		{"missing ref", "apply", 200, `{"ok":true,"result":{"digest":"image-id","reused":false}}`},
		{"duplicate", "apply", 200, `{"ok":false,"ok":true,"result":{"ref":"demo:latest","digest":"image-id","reused":false}}`},
		{"trailing", "apply", 200, imageInstalled + " {}"},
		{"wrong media", "apply", 200, imageInstalled},
		{"cut", "apply", 200, imageInstalled},
		{"large", "apply", 200, imageInstalled},
		{"partial", "apply", 206, imageInstalled},
		{"redirect", "apply", 303, imageRefused},
		{"malformed error", "apply", 409, imageRefused + " {}"},
		{"large error", "apply", 409, imageRefused + strings.Repeat(" ", modproto.MaxServiceErrorBody)},
		{"lost reply", "apply", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := transferClient(t, tc.op, func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Errorf("upload: %v", err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch tc.name {
				case "lost reply":
					panic(http.ErrAbortHandler)
				case "wrong media":
					w.Header().Set("Content-Type", "text/plain")
				case "cut":
					w.Header().Set("Content-Length", strconv.Itoa(len(tc.reply)+1))
				case "large":
					w.Header().Set("Content-Length", strconv.Itoa(modproto.MaxServiceResponseBody+1))
				case "redirect":
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.reply)
			})
			if tc.op == "validate" {
				if c.ValidateImageArtifact(t.Context(), transferArtifact(), strings.NewReader(imagePayload)) == nil {
					t.Fatal("accepted invalid validation reply")
				}
				return
			}
			got, err := c.InstallImageArtifact(t.Context(), transferArtifact(), "", strings.NewReader(imagePayload))
			var se *modproto.ServiceError
			if !errors.Is(err, ErrImageInstallUnknown) || errors.As(err, &se) || IsUnreachable(err) || got != (modproto.ImageInstallResult{}) {
				t.Fatalf("expected unknown outcome, got %+v err=%v", got, err)
			}
		})
	}
}

func TestImageArtifactExportReplies(t *testing.T) {
	t.Parallel()
	frame := transferFrame(t, nil)
	for _, name := range []string{"redirect", "partial", "wrong media", "duplicate media", "encoded", "chunked", "bad prefix", "wrong length", "short payload"} {
		t.Run(name, func(t *testing.T) {
			c := transferClient(t, "export", func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(frame)))
				switch name {
				case "redirect":
					w.Header().Set("Location", "/other")
					w.WriteHeader(307)
				case "partial":
					w.WriteHeader(206)
				case "wrong media":
					w.Header().Set("Content-Type", "application/json")
				case "duplicate media":
					w.Header().Add("Content-Type", "application/json")
				case "encoded":
					w.Header().Set("Content-Encoding", "deflate")
				case "chunked":
					w.Header().Del("Content-Length")
					w.(http.Flusher).Flush()
				case "bad prefix":
					io.WriteString(w, "\x00\x00\x00\x00"+frame[4:])
					return
				case "wrong length":
					w.Header().Set("Content-Length", strconv.Itoa(len(frame)+1))
				case "short payload":
					io.WriteString(w, frame[:len(frame)-1])
					return
				}
				io.WriteString(w, frame)
			})
			_, body, err := c.OpenImageArtifact(t.Context(), "demo")
			if body != nil {
				defer body.Close()
			}
			if name == "short payload" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.ReadAll(body); !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("expected short read, got %v", err)
				}
			} else if err == nil || body != nil {
				t.Fatalf("expected failure before returning a stream, got %v", err)
			}
		})
	}
}

func TestImageArtifactStreamLifetime(t *testing.T) {
	t.Parallel()
	frame := transferFrame(t, nil)
	for _, name := range []string{"cancel", "close", "finish"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			disconnected := make(chan struct{})
			finish := make(chan struct{})
			c := transferClient(t, "export", func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(frame)))
				io.WriteString(w, frame[:len(frame)-len(imagePayload)])
				w.(http.Flusher).Flush()
				select {
				case <-finish:
					io.WriteString(w, imagePayload)
				case <-r.Context().Done():
					close(disconnected)
				}
			})
			_, body, err := c.OpenImageArtifact(ctx, "demo")
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "finish":
				close(finish)
				data, err := io.ReadAll(body)
				if err != nil || string(data) != imagePayload {
					t.Fatalf("read %q err=%v", data, err)
				}
			case "cancel":
				cancel()
				if _, err := io.ReadAll(body); !errors.Is(err, context.Canceled) {
					t.Fatalf("read err=%v", err)
				}
			}
			if err := body.Close(); err != nil {
				t.Fatal(err)
			}
			if name != "finish" {
				select {
				case <-disconnected:
				case <-time.After(3 * time.Second):
					t.Fatal("server did not see stream close")
				}
			}
		})
	}
}

func TestImageArtifactUploadLifetime(t *testing.T) {
	t.Parallel()
	for _, early := range []bool{false, true} {
		t.Run(fmt.Sprintf("early=%v", early), func(t *testing.T) {
			var sent io.ReadCloser
			c := NewClient("", "")
			c.http.Transport = readTransport(func(r *http.Request) (*http.Response, error) {
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 30*time.Second {
					t.Error("missing 30-second upload deadline")
				}
				sent = r.Body
				if early {
					reply := readReply(403, imageRefused)
					reply.Header = http.Header{"Content-Type": {"application/json"}}
					return reply, nil
				}
				return nil, io.EOF
			})
			src := strings.NewReader(imagePayload)
			_, err := c.InstallImageArtifact(t.Context(), transferArtifact(), "other", src)
			var se *modproto.ServiceError
			if early != errors.As(err, &se) || early == errors.Is(err, ErrImageInstallUnknown) {
				t.Fatalf("err=%v", err)
			}
			// RoundTrip may return before its background writer has finished.
			io.Copy(io.Discard, sent)
			sent.Close()
			if src.Len() != len(imagePayload) {
				t.Error("read upload after return")
			}
		})
	}
}

func TestImageArtifactUploadSize(t *testing.T) {
	t.Parallel()
	for name, payload := range map[string]string{"short": imagePayload[:3], "long": imagePayload + "x"} {
		t.Run(name, func(t *testing.T) {
			c := NewClient("", "")
			c.http.Transport = readTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				n, err := io.CopyN(io.Discard, r.Body, r.ContentLength)
				if err == nil || n == r.ContentLength {
					t.Fatal("sent a complete frame despite size mismatch")
				}
				return nil, err
			})
			if _, err := c.InstallImageArtifact(t.Context(), transferArtifact(), "", strings.NewReader(payload)); err == nil {
				t.Fatal("accepted wrong size")
			}
		})
	}
}

func TestImageArtifactCanceledUpload(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := transferClient(t, "apply", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	})
	_, err := c.InstallImageArtifact(ctx, transferArtifact(), "", strings.NewReader(imagePayload))
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrImageInstallUnknown) {
		t.Fatalf("got %v", err)
	}
}

func TestImageArtifactCanceledBeforeTransfer(t *testing.T) {
	t.Parallel()
	c := NewClient("", "")
	c.http.Transport = readTransport(func(*http.Request) (*http.Response, error) {
		t.Error("dispatched canceled request")
		return nil, io.EOF
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := c.OpenImageArtifact(ctx, "demo"); !errors.Is(err, context.Canceled) {
		t.Errorf("export: %v", err)
	}
	if _, err := c.InstallImageArtifact(ctx, transferArtifact(), "", strings.NewReader(imagePayload)); !errors.Is(err, context.Canceled) || errors.Is(err, ErrImageInstallUnknown) {
		t.Errorf("install: %v", err)
	}
}
