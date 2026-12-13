// The supervised Tasks sibling exists only in daemon integration tests.
package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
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
	probe()
	p := tasksmodule.NewProcess(tasksmodule.RuntimeConfig{
		Version: version.Version, CustomerLogin: os.Getenv("TARIBOY_TASKS_CUSTOMER_LOGIN"),
		BaseDir: os.Getenv("TARIBOY_TASKS_BASE_DIR"), WorkflowsDir: os.Getenv("TARIBOY_TASKS_WORKFLOWS_DIR"),
	}, os.Getenv("TARIBOY_TASKS_INSTALLATION_ID"))
	modkit.Main(p.Module, p.Start)
}

// Tests can hold the child before first health without persisting credentials.
func probe() {
	socket := filepath.Join(filepath.Dir(os.Getenv("TARIBOY_PLUGIN_SOCKET")), "probe")
	c, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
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
	if _, err := c.Read(release[:]); err != nil {
		panic(err)
	}
}
