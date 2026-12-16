package tasksmodule

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// BenchmarkIterationPrepare measures what asking the module for an
// iteration's focus costs: Preparer.Prepare called in process (direct); the
// same request through modulehost.Host.PrepareIteration, the module's unix
// socket and modkit's hook handler, as the daemon wired the loop before the
// end of an iteration became an event (hook); and what the start of an
// iteration costs now (start): modulehost.Host.TidyMail, then the same
// iteration.prepare, each with a drain of the iteration events that finds
// none, read through the real module API. The request carries ten open
// letters; flexible is a Goal without a workflow, workflow a Goal that
// follows one.
func BenchmarkIterationPrepare(b *testing.B) {
	for _, mode := range []struct {
		name string
		goal func(b *testing.B, e *prepareEnv) string
	}{
		{"flexible", func(b *testing.B, e *prepareEnv) string {
			return e.task(b, "FLEX-goal", tasks.CreateTaskInput{Title: "Write the report",
				Description: "Two pages on the release.", Assignee: prepareAgent}).Key
		}},
		{"workflow", func(b *testing.B, e *prepareEnv) string {
			return e.workflowTask(b, "DEV-work", "Add login", "Build the login form.").Key
		}},
	} {
		b.Run("direct/"+mode.name, func(b *testing.B) {
			p, req, _ := benchPrepare(b, mode.goal)
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.Prepare(ctx, req); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("hook/"+mode.name, func(b *testing.B) {
			p, req, _ := benchPrepare(b, mode.goal)
			host := benchHookHost(b, p)
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				if _, handled, err := host.PrepareIteration(ctx, req); err != nil || !handled {
					b.Fatalf("iteration.prepare: handled %v, %v", handled, err)
				}
			}
		})
		b.Run("start/"+mode.name, func(b *testing.B) {
			p, req, e := benchPrepare(b, mode.goal)
			p.Drain = benchEmptyDrain(b, e)
			host := benchHookHost(b, p)
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				if handled, err := host.TidyMail(ctx, req.Agent); err != nil || !handled {
					b.Fatalf("mail.tidy: handled %v, %v", handled, err)
				}
				if _, handled, err := host.PrepareIteration(ctx, req); err != nil || !handled {
					b.Fatalf("iteration.prepare: handled %v, %v", handled, err)
				}
			}
		})
	}
}

// benchEmptyDrain is the Drain of an iteration reader over the real module
// API on e's store, with the tasks module's identity, after one drain that
// loaded its cursor: the log holds no iteration event, so each later drain is
// one read of the log that finds none.
func benchEmptyDrain(b *testing.B, e *prepareEnv) func(context.Context) error {
	b.Helper()
	core := moduleapitest.NewCore(b, e.st, e.mail, moduleapitest.TasksIdentity())
	reader := &IterationEvents{Core: core, Cursor: e.svc, End: e.svc.RecordIterationEnd,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := reader.Drain(context.Background()); err != nil {
		b.Fatalf("drain: %v", err)
	}
	return reader.Drain
}

// benchPrepare is a Preparer over a fresh env whose agent has the Goal goal
// makes, a request with ten open letters: five about the Goal, five about no
// task, and the env.
func benchPrepare(b *testing.B, goal func(*testing.B, *prepareEnv) string) (*Preparer, modproto.IterationPrepareRequest, *prepareEnv) {
	b.Helper()
	e := newPrepareEnv(b)
	key := goal(b, e)
	var letters []mail.Letter
	for range 5 {
		letters = append(letters, e.send(b, "task.question", key), e.send(b, "", ""))
	}
	p := &Preparer{Goals: e.goals, Tasks: e.svc, Workflow: e.images, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	req := request(letters...)
	resp, err := p.Prepare(context.Background(), req)
	if err != nil || resp.Focus.Key != key {
		b.Fatalf("prepare = %+v, %v; want the focus %s", resp.Focus, err, key)
	}
	return p, req, e
}

// benchHookHost serves the module with p on a real unix socket as the
// embedded module of a modulehost.Host, as the daemon does, and returns the
// host.
func benchHookHost(b *testing.B, p *Preparer) *modulehost.Host {
	b.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	host := modulehost.NewHost(modulehost.HostConfig{
		Store: modulehost.NewStore(storetest.Open(b), nil), Tokens: modulehost.NewTokenRegistry(nil),
		ModulesDir:        filepath.Join(testutil.ShortDir(b), "modules"),
		EmbeddedSocketDir: filepath.Join(testutil.ShortDir(b), "modules"),
		DaemonSocket:      filepath.Join(testutil.ShortDir(b), "d.sock"), Log: log,
	})
	m := New(Config{Version: "0.200.0", Prepare: p, Log: log})
	manifest, err := modulehost.ManifestOf(m.FullManifest())
	if err != nil {
		b.Fatal(err)
	}
	env, err := host.AddEmbedded(manifest)
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan struct{})
	served := make(chan error, 1)
	go func() {
		served <- modkit.Serve(ctx, m.Module, nil, modkit.ServeConfig{Socket: env.Socket, Workdir: env.Workdir,
			DaemonSocket: env.DaemonSocket, Token: env.Token, OnListening: func() { close(listening) }})
	}()
	select {
	case <-listening:
	case err := <-served:
		cancel()
		b.Fatalf("modkit.Serve: %v", err)
	}
	b.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			b.Errorf("modkit.Serve: %v", err)
		}
	})
	if err := host.ServeEmbedded(env.Name); err != nil {
		b.Fatal(err)
	}
	return host
}
