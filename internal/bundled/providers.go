// Package bundled supplies the daemon's trusted module declarations and launch rules.
package bundled

import (
	"context"
	_ "embed"
	"time"

	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/telegramproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

//go:embed tasks-manifest.json
var tasks string

//go:embed assessments-manifest.json
var assessments string

//go:embed stores-manifest.json
var stores string

//go:embed compose-manifest.json
var compose string

//go:embed scheduler-manifest.json
var scheduler string

//go:embed groups-manifest.json
var groups string

type OperatorDeclaration struct{ Name, Manifest string }

// OperatorDeclarations supplies offline command metadata without launch policy.
func OperatorDeclarations() []OperatorDeclaration {
	return []OperatorDeclaration{{"tasks", tasks}, {"assessments", assessments}, {"stores", stores}, {"compose", compose}}
}

const (
	tasksLogin        = "TARIBOY_TASKS_CUSTOMER_LOGIN"
	tasksInstallation = "TARIBOY_TASKS_INSTALLATION_ID"
	tasksBase         = "TARIBOY_TASKS_BASE_DIR"
	tasksWorkflows    = "TARIBOY_TASKS_WORKFLOWS_DIR"
	storesDir         = "TARIBOY_STORES_PLUGINS_DIR"
)

// PrivateEnv identifies settings that only the selected provider may inherit.
func PrivateEnv(key string) bool {
	switch key {
	case tasksLogin, tasksInstallation, tasksBase, tasksWorkflows, storesDir:
		return true
	}
	return false
}

// Provider is supplied by the daemon before any child starts. Only the
// declaration is compared with the executable's manifest.
type Provider struct {
	Name, Exec, Declaration string
	RequireCurrentCore      bool
	Deadlines               func() map[string]modproto.OperatorDeadline
	Environment             func(installationID string) []string
	Probe                   func(context.Context) (attempted, ready bool, err error)
	Attempted               chan struct{}
	ToolTimeout             time.Duration
	StopAdmissionOnCancel   bool
}

type TaskConfig struct {
	BaseDir, WorkflowsDir, CustomerLogin string
	CallService                          taskproto.ServiceCallFunc
	Attempted                            chan struct{}
}

func Tasks(c TaskConfig) Provider {
	return Provider{Name: "tasks", Declaration: tasks, Deadlines: TasksOperatorDeadlines,
		Environment: func(id string) []string {
			return []string{
				tasksLogin + "=" + c.CustomerLogin,
				tasksInstallation + "=" + id,
				tasksBase + "=" + c.BaseDir,
				tasksWorkflows + "=" + c.WorkflowsDir,
			}
		},
		Attempted: c.Attempted,
		Probe: func(ctx context.Context) (bool, bool, error) {
			status, err := (taskproto.Services{Call: c.CallService}).StartupStatus(ctx)
			return status.Attempted, status.Ready, err
		},
	}
}

func Stores(dir string) Provider {
	return Provider{Name: "stores", Declaration: stores, Deadlines: StoresOperatorDeadlines,
		StopAdmissionOnCancel: true,
		Environment:           func(string) []string { return []string{storesDir + "=" + dir} },
	}
}

func Assessments() Provider { return Provider{Name: "assessments", Declaration: assessments} }

func Compose() Provider {
	return Provider{Name: "compose", Declaration: compose, Deadlines: ComposeOperatorDeadlines}
}

func Telegram(version string) Provider {
	return Provider{Name: "telegram", Exec: "tariboy-plugin-telegram", Declaration: string(telegramproto.ManifestJSON(version))}
}

func Providers(version, dir string, config TaskConfig) []Provider {
	return []Provider{Tasks(config), Assessments(), Stores(dir), Compose(),
		{Name: "scheduler", Declaration: scheduler, RequireCurrentCore: true},
		{Name: "groups", Declaration: groups, RequireCurrentCore: true},
		Telegram(version)}
}

// TasksOperatorDeadlines returns fresh host rules for verified Tasks.
// Manifests cannot declare these rules.
func TasksOperatorDeadlines() map[string]modproto.OperatorDeadline {
	return map[string]modproto.OperatorDeadline{
		"POST /api/workflow-images/validate":           modproto.DeadlineCaller,
		"POST /api/workflow-images/build":              modproto.DeadlineWait,
		"GET /api/workflow-images":                     modproto.DeadlineCaller,
		"GET /api/workflow-images/{name}/{tag}":        modproto.DeadlineCaller,
		"DELETE /api/workflow-images/{name}/{tag}":     modproto.DeadlineCaller,
		"GET /api/workflow-images/{name}/{tag}/export": modproto.DeadlineCaller,
		"POST /api/workflow-image-imports":             modproto.DeadlineCaller,
	}
}

// StoresOperatorDeadlines returns fresh host rules for verified Stores.
func StoresOperatorDeadlines() map[string]modproto.OperatorDeadline {
	return map[string]modproto.OperatorDeadline{
		"POST /api/stores":                   modproto.DeadlineCaller,
		"GET /api/stores":                    modproto.DeadlineCaller,
		"GET /api/stores/{name}":             modproto.DeadlineCaller,
		"POST /api/stores/{name}/refresh":    modproto.DeadlineCaller,
		"POST /api/stores/{name}/auto":       modproto.DeadlineCaller,
		"POST /api/stores/{name}/ref":        modproto.DeadlineCaller,
		"DELETE /api/stores/{name}":          modproto.DeadlineCaller,
		"GET /api/images/{ref}/export":       modproto.DeadlineCaller,
		"POST /api/image-imports":            modproto.DeadlineCaller,
		"POST /api/image-imports/{id}/apply": modproto.DeadlineCaller,
	}
}

// ComposeOperatorDeadlines lets team transfers use the caller's deadline.
func ComposeOperatorDeadlines() map[string]modproto.OperatorDeadline {
	return map[string]modproto.OperatorDeadline{
		"GET /api/groups/{name}/compose":      modproto.DeadlineCaller,
		"GET /api/groups/{name}/export":       modproto.DeadlineCaller,
		"POST /api/team-imports":              modproto.DeadlineCaller,
		"POST /api/team-imports/preview-yaml": modproto.DeadlineCaller,
		"GET /api/team-imports/{id}/plan":     modproto.DeadlineCaller,
		"POST /api/team-imports/{id}/apply":   modproto.DeadlineCaller,
		"GET /api/team-imports/{id}":          modproto.DeadlineCaller,
	}
}

// Keep the Tasks display name in operator errors that use it. Other
// diagnostics and command examples use the lowercase module identifier.
func Label(name string) string {
	if name == "tasks" {
		return "Tasks"
	}
	return name
}
