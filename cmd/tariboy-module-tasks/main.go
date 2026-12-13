// Command tariboy-module-tasks serves Native Tasks, Goal and workflows.
// The daemon discovers it with "manifest" and starts it without arguments.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/internal/modkit"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/version"
)

func main() {
	tasksmodule.DispatchWorkflowRecorder()
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "version", "--version":
			fmt.Println(version.Version)
			return
		case "manifest":
			// Discovery needs all the handlers that become available after
			// recovery. The SDK initially serves only startup and stop.
			if err := json.NewEncoder(os.Stdout).Encode(tasksmodule.ProcessManifest(version.Version)); err != nil {
				fmt.Fprintln(os.Stderr, "manifest:", err)
				os.Exit(1)
			}
			return
		}
	}
	p := tasksmodule.NewProcess(tasksmodule.RuntimeConfig{
		Version:       version.Version,
		CustomerLogin: os.Getenv("TARIBOY_TASKS_CUSTOMER_LOGIN"),
		BaseDir:       os.Getenv("TARIBOY_TASKS_BASE_DIR"),
		WorkflowsDir:  os.Getenv("TARIBOY_TASKS_WORKFLOWS_DIR"),
	}, os.Getenv("TARIBOY_TASKS_INSTALLATION_ID"))
	modkit.Main(p.Module, p.Start)
}
