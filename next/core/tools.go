package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/mail"
	"github.com/alekzonder/tariboy/next/core/internal/service"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func (r *Runtime) socket(id, suffix string) string {
	h := sha256.Sum256([]byte(r.opts.BaseDir + "\x00" + id))
	return filepath.Join(r.opts.RuntimeDir, fmt.Sprintf("%x.%s", h[:10], suffix))
}
func (r *Runtime) toolPath(id string) string { return r.socket(id, "tools") }

func mailResult[T any](value T, err error) (T, error) {
	for _, limit := range []error{mailkit.ErrQueueFull, mailkit.ErrMessageTooLarge, mailkit.ErrTooLarge} {
		if errors.Is(err, limit) {
			return value, &rpckit.Error{Code: -32602, Message: limit.Error()}
		}
	}
	return value, err
}

func (m *Mail) register(reg *rpckit.Registry, as string) error {
	if m.agentName != "" {
		if err := errors.Join(
			rpckit.Register(reg, "core.mail.current", func(ctx context.Context, p mailkit.CurrentParams) ([]mailkit.Letter, error) {
				return mailResult(m.current(ctx, as, p.After))
			}),
			rpckit.Register(reg, "core.mail.ack", func(ctx context.Context, p mailkit.ReadParams) (mailkit.Letter, error) {
				return mailResult(m.markRead(ctx, as, p.ID))
			}),
		); err != nil {
			return err
		}
	}
	return errors.Join(
		rpckit.Register(reg, "core.mail.send", func(ctx context.Context, p mailkit.SendParams) ([]mailkit.Letter, error) {
			letters, err := m.Send(ctx, as, p)
			if errors.Is(err, mail.ErrUnknown) {
				return nil, &rpckit.Error{Code: moduleproto.MailboxUnavailable, Message: "unknown mailbox"}
			}
			if errors.Is(err, mailkit.ErrMessageTooLarge) {
				limit := m.r.opts.MailPolicy.MaxMessageSize
				if limit == 0 {
					limit = mailkit.DefaultPolicy().MaxMessageSize
				}
				data, _ := json.Marshal(map[string]int64{"max_message_size": limit})
				return nil, &rpckit.Error{Code: -32602, Message: err.Error(), Data: data}
			}
			return mailResult(letters, err)
		}),
		rpckit.Register(reg, "core.mail.reply", func(ctx context.Context, p mailkit.ReplyParams) (mailkit.Letter, error) {
			return mailResult(m.Reply(ctx, as, p))
		}),
		rpckit.Register(reg, "core.mail.read", func(ctx context.Context, p mailkit.ReadParams) (mailkit.Letter, error) {
			return mailResult(m.Read(ctx, as, p.ID))
		}),
		rpckit.Register(reg, "core.mail.list", func(ctx context.Context, p mailkit.ListParams) ([]mailkit.Letter, error) {
			return mailResult(m.List(ctx, as, p))
		}),
	)
}

func (r *Runtime) serveTools(name, id, token string) error {
	var reg rpckit.Registry
	if err := r.Mail.forIteration(name, id).register(&reg, "agent:"+name); err != nil {
		return err
	}
	if err := rpckit.Register(&reg, "core.tool.list", func(ctx context.Context, _ struct{}) ([]string, error) {
		return r.Services.Tools(ctx, name)
	}); err != nil {
		return err
	}
	type call struct {
		Name   string          `json:"name"`
		Params json.RawMessage `json:"params"`
	}
	if err := rpckit.Register(&reg, "core.tool.call", func(ctx context.Context, p call) (any, error) {
		return r.Services.tool(ctx, name, id, p.Name, p.Params)
	}); err != nil {
		return err
	}
	var limit service.BatchLimit
	if r.opts.Collect != nil {
		reg.SetRequestObserver(r.observeTool(id))
	}
	path := r.toolPath(id)
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return errors.New("expected tools socket")
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return err
	}
	srv := &http.Server{ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(q.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if q.URL.Path == "/telemetry" {
			r.toolTelemetry(w, q, name, id, &limit)
			return
		}
		if q.Method != http.MethodPost {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reg.ServeHTTP(w, q)
	})}
	r.tools[id] = srv
	go func() {
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.opts.Logger.Error("agent API", "err", err)
		}
	}()
	return nil
}

func (r *Runtime) restoreTools(name, id string) error {
	data, err := os.ReadFile(filepath.Join(r.spec(name, id).IterationDir, "tools.token"))
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("empty tools token")
	}
	return r.serveTools(name, id, string(data))
}

func (r *Runtime) release(name, id string) {
	if srv := r.tools[id]; srv != nil {
		srv.Close()
		delete(r.tools, id)
	}
	// Terminal iterations keep logs and results, but no longer need private program copies.
	if err := os.RemoveAll(filepath.Join(r.spec(name, id).IterationDir, "bin")); err != nil {
		r.opts.Logger.Warn("remove iteration programs", "id", id, "err", err)
	}
	if r.opts.Finished != nil {
		r.opts.Finished(name, id)
	}
}

func (r *Runtime) closeTools() {
	for id, srv := range r.tools {
		srv.Close()
		delete(r.tools, id)
	}
}

func (r *Runtime) newTools(name, id, dir string) (string, error) {
	token := rand.Text()
	if err := os.WriteFile(filepath.Join(dir, "tools.token"), []byte(token), 0600); err != nil {
		return "", err
	}
	return token, r.serveTools(name, id, token)
}
