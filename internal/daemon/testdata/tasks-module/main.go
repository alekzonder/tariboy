// The supervised Tasks sibling exists only in daemon integration tests.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/version"
)

func main() {
	tasksmodule.DispatchWorkflowRecorder()
	if len(os.Args) == 2 && os.Args[1] == "manifest" {
		m := tasksmodule.ProcessManifest(version.Version)
		if err := json.NewEncoder(os.Stdout).Encode(m); err != nil {
			panic(err)
		}
		return
	}
	probe(context.Background(), "probe")
	var recovery sync.Once
	p := tasksmodule.NewProcess(tasksmodule.RuntimeConfig{
		Hooks: tasksmodule.RuntimeHooks{
			BeforeInstallationCheck: func(ctx context.Context) { probe(ctx, "verify") },
			BeforeDefaultQueue:      func(ctx context.Context) { probe(ctx, "seed") },
			BeforeDrain: func(ctx context.Context) error {
				recovery.Do(func() { probe(ctx, "recovery") })
				return ctx.Err()
			}},
		Version: version.Version, CustomerLogin: os.Getenv("TARIBOY_TASKS_CUSTOMER_LOGIN"),
		BaseDir: os.Getenv("TARIBOY_TASKS_BASE_DIR"), WorkflowsDir: os.Getenv("TARIBOY_TASKS_WORKFLOWS_DIR"),
	}, os.Getenv("TARIBOY_TASKS_INSTALLATION_ID"))
	if _, err := os.Stat("deliver.log"); err == nil {
		recordDelivery(p.Module)
	}
	modkit.Main(p.Module, p.Start)
}

// Tests can hold the child before health or during recovery without persisting credentials.
func probe(parent context.Context, name string) {
	socket := filepath.Join(filepath.Dir(os.Getenv("TARIBOY_PLUGIN_SOCKET")), name)
	c, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return
	}
	defer c.Close()
	stop := context.AfterFunc(parent, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	client := modkit.NewClient(os.Getenv("TARIBOY_DAEMON_SOCKET"), os.Getenv("TARIBOY_PLUGIN_TOKEN"))
	refs, err := client.AgentReferences(ctx)
	if err != nil {
		panic(err)
	}
	if err := json.NewEncoder(c).Encode(map[string]any{
		"pid": os.Getpid(), "login": os.Getenv("TARIBOY_TASKS_CUSTOMER_LOGIN"), "id": os.Getenv("TARIBOY_TASKS_INSTALLATION_ID"),
		"base": os.Getenv("TARIBOY_TASKS_BASE_DIR"), "workflows": os.Getenv("TARIBOY_TASKS_WORKFLOWS_DIR"), "references": refs.Version,
	}); err != nil {
		panic(err)
	}
	var release [1]byte
	if _, err := c.Read(release[:]); err != nil && parent.Err() == nil {
		panic(err)
	}
}

// Capture the real process's answer after its transactions finish. The
// restart test can interrupt just that answer before the host receives it.
func recordDelivery(m *modkit.Module) {
	handler, routes := m.Handler(), m.Routes
	m.Routes = func(mux *http.ServeMux) {
		routes(mux)
		mux.HandleFunc("POST /deliver", func(w http.ResponseWriter, r *http.Request) {
			var request modproto.DeliverRequest
			raw, err := io.ReadAll(r.Body)
			if err != nil || json.Unmarshal(raw, &request) != nil {
				panic("invalid delivery")
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			answer := httptest.NewRecorder()
			handler.ServeHTTP(answer, r)
			f, err := os.OpenFile("deliver.log", os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				panic(err)
			}
			_, _ = fmt.Fprintf(f, "%d %d %d\n", os.Getpid(), request.Letter.Seq, answer.Code)
			_ = f.Close()
			if _, err := os.Stat("interrupt"); err == nil {
				w.Header().Set("Content-Length", "9")
				w.WriteHeader(answer.Code)
				_, _ = w.Write([]byte("ok"))
				return
			}
			w.WriteHeader(answer.Code)
			_, _ = w.Write(answer.Body.Bytes())
		})
	}
}
