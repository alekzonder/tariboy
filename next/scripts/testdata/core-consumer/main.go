// A standalone host using only the public Go API and two helper binaries.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func must[T any](v T, err error) T {
	check(err)
	return v
}

func build(r *core.Runtime, name string) core.Image {
	check(os.Mkdir(name, 0700))
	check(os.WriteFile(name+"/Tariboyfile.yaml", []byte("schema_version: 4\ncapabilities:\n  - name: mail\nprompts:\n  - file: ./role.md\n"), 0600))
	check(os.WriteFile(name+"/role.md", []byte(name), 0600))
	return must(r.Images.Build(name, name, nil))
}

func await(ctx context.Context, r *core.Runtime, name, trigger, digest string) core.Iteration {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		rows := must(r.Iterations.List(ctx, name))
		for _, it := range rows {
			if it.Trigger != trigger || it.Status == "running" {
				continue
			}
			if it.Status != "completed" || it.Digest != digest {
				logs, _ := r.Iterations.Logs(ctx, it.ID, "stderr")
				panic(fmt.Sprintf("unexpected iteration %+v: %s", it, logs))
			}
			return it
		}
		select {
		case <-ctx.Done():
			panic(fmt.Sprintf("waiting for %s %s: %+v", name, trigger, rows))
		case <-ticker.C:
		}
	}
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	opts := core.Options{
		BaseDir:    os.Getenv("TARIBOY_BASE_DIR"),
		RuntimeDir: os.Getenv("TARIBOY_RUNTIME_DIR"),
		ShimBin:    "tariboy-shim",
		MailBin:    "tariboy-mail",
	}
	r := must(core.Open(opts))
	defer r.Close()
	check(r.Start(ctx))
	first := build(r, "exchange")
	for _, name := range []string{"alice", "bob"} {
		must(r.Agents.Create(ctx, core.AgentConfig{
			Name: name, Harness: "stub", Image: "exchange",
			TimeoutSeconds: 8, Capabilities: []string{"mail"},
		}))
	}
	check(r.Agents.Start(ctx, "bob"))
	manual := must(r.Iterations.Start(ctx, "alice"))
	if await(ctx, r, "alice", "manual", first.Digest).ID != manual.ID {
		panic("manual iteration replaced")
	}
	wake := await(ctx, r, "bob", "mail", first.Digest)

	second := build(r, "scheduled")
	bob := must(r.Agents.Assign(ctx, "bob", "scheduled"))
	bob.IntervalSeconds = 1
	must(r.Agents.Update(ctx, bob.Config))
	interval := await(ctx, r, "bob", "interval", second.Digest)
	check(r.Agents.Stop(ctx, "bob"))
	check(r.Shutdown(ctx))
	check(r.Close())

	r = must(core.Open(opts))
	defer r.Close()
	check(r.Start(ctx))
	bob = must(r.Agents.Get(ctx, "bob"))
	history := must(r.Iterations.List(ctx, "bob"))
	if bob.Running || bob.Digest != second.Digest || first.Digest == second.Digest ||
		len(history) != 2 || history[0].ID != interval.ID || history[1].ID != wake.ID || history[1].Digest != first.Digest {
		panic(fmt.Sprintf("restart lost assignment or history: %+v %+v", bob, history))
	}
	request := must(r.Mail.List(ctx, "agent:bob", mailkit.ListParams{}))
	reply := must(r.Mail.List(ctx, "agent:alice", mailkit.ListParams{}))
	if len(request) != 1 || request[0].Text != "ping" || request[0].From != "agent:alice" || !slices.Equal(wake.Letters, []int64{request[0].ID}) ||
		len(reply) != 1 || reply[0].Text != "pong" || reply[0].From != "agent:bob" || reply[0].InReplyTo != request[0].ID {
		panic(fmt.Sprintf("unexpected mail: %+v %+v", request, reply))
	}
	// The published image library must recognize the database of the embedded runtime.
	store := imgstore.Store{Dir: filepath.Join(opts.BaseDir, "images"), Shared: true}
	if err := store.Remove(imgstore.Ref{Name: "scheduled", Tag: "latest"}); err == nil {
		panic("imagekit removed an agent's pinned image")
	}
	must(r.Images.Inspect("scheduled"))
	check(r.Close())
	fmt.Println("standalone core consumer passed")
}
