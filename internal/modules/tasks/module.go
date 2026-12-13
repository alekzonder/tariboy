// Package tasksmodule is the Native Tasks module: the task operator commands,
// the task event stream and the agent task actions served over the module
// protocol 2. Its embedded runtime builds the service in the tasks subpackage
// using the daemon's database pools.
package tasksmodule

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

// Name is the module name.
const Name = "tasks"

// capability is the agent capability the module provides.
const capability = "tasks"

// Control is the task service the module serves.
type Control interface {
	CustomerLogin() string
	CreateQueue(context.Context, tasks.Actor, tasks.CreateQueueInput) (tasks.Queue, error)
	ListQueues(context.Context, tasks.Actor) ([]tasks.Queue, error)
	GetQueue(context.Context, tasks.Actor, string) (tasks.Queue, error)
	UpdateQueue(context.Context, tasks.Actor, string, tasks.UpdateQueueInput) (tasks.Queue, error)
	CreateTask(context.Context, tasks.Actor, tasks.CreateTaskInput) (tasks.Task, error)
	GetTask(context.Context, tasks.Actor, string) (tasks.TaskDetail, error)
	ListTasks(context.Context, tasks.Actor, tasks.ListFilter) (tasks.TaskPage, error)
	UpdateTask(context.Context, tasks.Actor, string, tasks.UpdateTaskInput) (tasks.Task, error)
	MoveTask(context.Context, tasks.Actor, string, tasks.MoveInput) (tasks.Task, error)
	CompleteTask(context.Context, tasks.Actor, string, tasks.CompleteInput) (tasks.Task, error)
	ClaimTask(context.Context, tasks.Actor, string, int64) (tasks.Task, error)
	ExportTask(context.Context, tasks.Actor, string) (tasks.TransferBundle, error)
	ImportTask(context.Context, tasks.Actor, tasks.TransferBundle) (tasks.Task, error)
	Ready(context.Context, tasks.Actor, tasks.ReadyFilter) ([]tasks.Task, error)
	ClaimReady(context.Context, tasks.Actor, tasks.ReadyFilter, string) (tasks.Task, error)
	AddComment(context.Context, tasks.Actor, string, tasks.AddCommentInput) (tasks.CommentResult, error)
	DismissWaits(context.Context, tasks.Actor, string) (tasks.DismissWaitsResult, error)
	AddRelation(context.Context, tasks.Actor, string, tasks.RelationInput) (tasks.Relation, error)
	DeleteRelation(context.Context, tasks.Actor, string, tasks.DeleteRelationInput) error
	ListEvents(context.Context, tasks.Actor, string, int64, int) ([]tasks.Event, error)
	TaskActivity(context.Context, tasks.Actor, tasks.ActivityFilter) ([]tasks.TaskActivity, error)
	Principals(context.Context, tasks.Actor) (tasks.PrincipalInfo, error)
	AgentAction(context.Context, tasks.Actor, string, map[string]any) (any, error)
	RebindAgentPool(context.Context, tasks.Actor, string, string, []string, int64, string) (tasks.AgentPool, error)
	DeleteAgentPool(context.Context, tasks.Actor, string, string, int64, string) (tasks.AgentPoolDeleted, error)
	GetAgentPool(context.Context, tasks.Actor, string, string) (tasks.AgentPool, error)
	ListAgentPools(context.Context, tasks.Actor, string) ([]tasks.AgentPool, error)
	CreateQueueWorkflowTrigger(context.Context, tasks.Actor, string, tasks.CreateQueueWorkflowTriggerInput) (tasks.QueueWorkflowTrigger, error)
	ListQueueWorkflowTriggers(context.Context, tasks.Actor, string) ([]tasks.QueueWorkflowTrigger, error)
	DeleteQueueWorkflowTrigger(context.Context, tasks.Actor, string, int64) error
	Advance(context.Context, tasks.Actor, string, tasks.AdvanceInput) (tasks.TransitionRequest, error)
	SetArtifact(context.Context, tasks.Actor, string, string, string) (tasks.Artifact, error)
	ListArtifacts(context.Context, tasks.Actor, string) ([]tasks.Artifact, error)
	GetArtifact(context.Context, tasks.Actor, string, string) (tasks.Artifact, []tasks.Artifact, error)
	GetWorkflow(context.Context, tasks.Actor, string) (tasks.WorkflowView, error)
	TaskBudget(context.Context, tasks.Actor, string) (tasks.TaskBudget, error)
	GetTransitionRequest(context.Context, tasks.Actor, string, int64) (tasks.TransitionRequest, error)
	RetryTransitionRequest(context.Context, tasks.Actor, string, int64) (tasks.TransitionRequest, error)
	ListScriptRuns(context.Context, tasks.Actor, string) ([]tasks.ScriptRun, error)
	GetScriptRun(context.Context, tasks.Actor, string, int64) (tasks.ScriptRun, error)
	ScriptRunLog(context.Context, tasks.Actor, string, int64, int) (string, bool, error)
	MoveWorkflow(context.Context, tasks.Actor, string, string, string) (tasks.Task, error)
	UpgradeWorkflow(context.Context, tasks.Actor, string, string) (tasks.Task, error)
	CancelWorkflowTask(context.Context, tasks.Actor, string) (tasks.Task, error)
	RequeueTask(context.Context, tasks.Actor, string, tasks.RequeueInput) (tasks.Task, error)
	ResumeWorkflow(context.Context, tasks.Actor, string, string) (tasks.Task, error)
	ReassignWorkflow(context.Context, tasks.Actor, string, string) (tasks.Task, error)
	RunWatchNow(context.Context, tasks.Actor, string) (tasks.ScriptRun, error)
	SetQueueWorkflow(context.Context, tasks.Actor, string, string, int64) (tasks.QueueWorkflow, error)
	FollowQueueWorkflows(context.Context, string) error
	GetQueueWorkflow(context.Context, tasks.Actor, string) (tasks.QueueWorkflow, error)
	ClearQueueWorkflow(context.Context, tasks.Actor, string, int64) error
	SetQueueSecret(context.Context, tasks.Actor, string, string, string) error
	SetQueueSecretInfo(context.Context, tasks.Actor, string, string, string) (tasks.QueueSecretInfo, error)
	ListQueueSecrets(context.Context, tasks.Actor, string) ([]tasks.QueueSecretInfo, error)
	QueueSecretsInGlobalEnv(context.Context, tasks.Actor, string) ([]string, error)
	RemoveQueueSecret(context.Context, tasks.Actor, string, string) error
	SetQueueEnvInfo(context.Context, tasks.Actor, string, string, string) (tasks.QueueEnvVar, error)
	ListQueueEnv(context.Context, tasks.Actor, string) ([]tasks.QueueEnvVar, error)
	RemoveQueueEnv(context.Context, tasks.Actor, string, string) error
	ListQueueSources(context.Context, tasks.Actor, string) ([]tasks.QueueSource, error)
	QueueSourceRunLog(context.Context, tasks.Actor, string, int64, int) (string, bool, error)
}

// QueueLetters applies a letter the core delivers to a queue's address:
// tasks.WorkflowEngine.
type QueueLetters interface {
	DeliverQueueLetter(context.Context, modproto.Letter) error
}

// Config configures the module.
type Config struct {
	// Version is the module version.
	Version string
	// Control is the task service. It is required to serve; nil builds a
	// module that only declares its manifest, and its commands answer 503
	// module_unavailable.
	Control Control
	// WorkflowImages is shared with the prompt preparer and script worker.
	WorkflowImages *tasks.WorkflowImages
	// BaseDir holds temporary workflow image uploads and exports.
	BaseDir string
	// Letters applies the letters the core delivers to the queues'
	// addresses. Nil makes POST /deliver answer 503 module_unavailable, so
	// the core keeps the letter.
	Letters QueueLetters
	// Events is the task event source of the event stream. Nil makes the
	// stream answer 503 module_unavailable.
	Events tasks.EventSource
	// Ledger is the AI accounting of the core (the module API, ai.usage):
	// tasks.activity reads the AI usage per task and agent through its
	// AIUsageByLabel, and fails with the error of the call. Nil means no
	// usage rows.
	Ledger tasks.Ledger
	// Metrics serves read-only task and workflow snapshots for core metrics.
	Metrics taskproto.MetricsSnapshots
	// Assessment serves read-only task subjects for core assessments.
	Assessment taskproto.AssessmentSubjects
	// Titles serves task and epic titles for core usage reports.
	Titles taskproto.TaskTitles
	// Prepare answers the hooks iteration.prepare and mail.tidy. Nil
	// declares neither hook.
	Prepare *Preparer
	// RemoveCheck answers the hook agent.remove.check. Nil declares no
	// such hook; it is composed independently of Prepare.
	RemoveCheck *RemovalChecker
	// Nightly cleans up expired tasks. Nil omits maintenance.nightly.
	Nightly func(context.Context, time.Time) (map[string]int64, error)
	// GoalSet serves POST /tools/goal/set, an agent's Goal selection in the
	// middle of its iteration. Nil makes the route answer 503
	// module_unavailable.
	GoalSet *GoalSetter
	// Log receives the errors that have no public answer; nil means
	// slog.Default().
	Log *slog.Logger
}

// Module is the tasks module: the modkit description of its surface.
type Module struct {
	*modkit.Module
	cfg            Config
	workflowMu     sync.Mutex
	workflowCtx    context.Context
	workflowCancel context.CancelFunc
	workflowCore   *modkit.Client
	workflowWG     sync.WaitGroup
}

// New returns the module.
func New(cfg Config) *Module {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	m := &Module{cfg: cfg}
	m.Module = &modkit.Module{
		Name: Name, Version: cfg.Version,
		Manifest: func() modproto.Manifest { return manifest(cfg.Version) },
		Commands: append(m.commands(), m.workflowCommands()...),
		Services: m.services(),
		Routes:   m.routes,
		Deliver:  m.deliver,
	}
	hooks := map[string]modkit.HookFunc{}
	if cfg.Prepare != nil {
		hooks[modproto.HookIterationPrepare] = modkit.IterationPrepareHook(m.prepareIteration)
		hooks[modproto.HookMailTidy] = modkit.MailTidyHook(m.tidyMail)
	}
	if cfg.RemoveCheck != nil {
		hooks[modproto.HookAgentRemoveCheck] = modkit.AgentRemoveCheckHook(m.checkAgentRemoval)
	}
	if cfg.Nightly != nil {
		hooks[modproto.HookMaintenanceNightly] = modkit.MaintenanceNightlyHook(m.nightly)
	}
	if len(hooks) > 0 {
		m.Module.Hooks = hooks
	}
	return m
}

// checkAgentRemoval serves agent.remove.check; an error is answered with
// its own text.
func (m *Module) checkAgentRemoval(ctx context.Context, req modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error) {
	resp, err := m.cfg.RemoveCheck.Check(ctx, req)
	return resp, hookError(err)
}

// prepareIteration serves iteration.prepare. An error is answered with its
// own text, which the core puts in the error of the preparation.
func (m *Module) prepareIteration(ctx context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error) {
	resp, err := m.cfg.Prepare.Prepare(ctx, req)
	return resp, hookError(err)
}

// tidyMail serves mail.tidy; an error is answered with its own text.
func (m *Module) tidyMail(ctx context.Context, req modproto.MailTidyRequest) (modproto.MailTidyResponse, error) {
	resp, err := m.cfg.Prepare.Tidy(ctx, req)
	return resp, hookError(err)
}

// hookError is the answer to a failed hook: 500 internal with the error's
// text, so that the core's error names the hook, the module and the cause.
func hookError(err error) error {
	if err == nil {
		return nil
	}
	return modkit.Error{Status: http.StatusInternalServerError, Code: "internal", Msg: err.Error()}
}

// Manifest returns the protocol 2 manifest of the module at version.
func Manifest(version string) modproto.Manifest {
	return New(Config{Version: version}).FullManifest()
}

// ProcessManifest describes the private startup fixture without opening a
// database. The host compares discovery with these declarations before launch.
func ProcessManifest(version string) modproto.Manifest {
	// The declarations use the same typed handlers as a live runtime.
	svc := tasks.NewService(nil, "", nil)
	m := New(Config{Version: version, Metrics: svc, Assessment: svc, Titles: svc, Prepare: &Preparer{}, RemoveCheck: &RemovalChecker{}, Nightly: svc.CleanupExpired})
	a := goalArchive{}
	(&Process{}).configureModule(m, nil, a.hooks())
	return m.FullManifest()
}

func (p *Process) configureModule(m *Module, db *database, archive map[string]modkit.HookFunc) {
	m.Manifest = func() modproto.Manifest {
		out := manifest(m.Version)
		out.Exec = "tariboy-module-tasks"
		out.Permissions = append(out.Permissions, modproto.PermAgentsReferences)
		out.Events = append(out.Events, modproto.EventAgentCreated, modproto.EventAgentRemoved)
		return out
	}
	m.Services = append(m.Services, p.startupService())
	m.Hooks[modproto.HookModuleStop] = p.stop
	m.Hooks[modproto.HookDataSnapshot] = db.snapshotHook
	maps.Copy(m.Hooks, archive)
}

// Commands returns the operator commands of the manifest at version.
func Commands(version string) []modproto.Command {
	return Manifest(version).API.Commands
}

// manifest is the part of the manifest the code does not derive: everything
// but the commands. The embedded module has no executable.
func manifest(version string) modproto.Manifest {
	return modproto.Manifest{
		Name: Name, Version: version, Exec: "",
		Description: "Native Tasks: task queues, tasks, workflows and their operator commands",
		Requires:    modproto.Requires{Modules: map[string]string{}},
		// Tasks sends its notifications as the principal that caused them
		// (mail.send_as) and as its system senders, keeps the idempotency
		// keys it sent with before it became a module, and closes and reads
		// the letters of its kinds. Each queue is its address
		// queue:<prefix> (mail.addresses): the core delivers a letter to it
		// at POST /deliver. The budget of each task is a spending limit of
		// the core Tasks registers (ai.limits), Tasks reads the AI usage of
		// its tasks (ai.usage), and it reads the event of a request the AI
		// proxy refused for a spent limit (events.read), to pause or block
		// the task, and the events of an iteration's end and of an agent's
		// change, to record the end and wake the Goal reconciler. agents.read
		// covers the narrow agent, group and iteration projections. An agent's
		// Goal selection in the middle of an iteration (the capability goal)
		// sets the iteration's lease labels and focus key (iteration.focus).
		// Workflow builds use core operations and read locked Store sources.
		Permissions: []string{
			modproto.PermMailSend, modproto.PermMailSendAs, modproto.PermMailClose, modproto.PermMailRead,
			modproto.PermMailAddresses, modproto.PermAILimits, modproto.PermAIUsage, modproto.PermEventsRead,
			modproto.PermIterationFocus, modproto.PermAgentsRead, modproto.PermAgentsFields,
			modproto.PermOperationsWrite, modproto.PermStoresWorkflowsRead, modproto.PermRuntimeEnvironment,
			modproto.PermAuditRedelivery,
		},
		AgentFields:  []string{modproto.AgentFieldCurrentGoalTaskKey},
		Events:       []string{modproto.EventAILimitExhausted, modproto.EventIterationFinished, modproto.EventAgentChanged, modproto.EventAgentConfigChanged},
		Capabilities: []string{capability, goalCapability},
		Mail: modproto.MailV2{
			Senders:           []string{"system:budget", "system:goal", "system:tasks", "system:workflow"},
			LegacyKeyPrefixes: []string{"task-goal:", "tn-"},
			Kinds:             mailKinds(),
			AddressSchemes:    []string{"queue"},
		},
		API: modproto.API{Groups: groups(), RawRoutes: rawRoutes(), AgentRoutes: agentRoutes()},
	}
}

// mailKinds are the letter kinds the module owns. The core refuses a reply to
// a task question, whose answer belongs on the task, and shows the agent the
// command that answers it.
func mailKinds() []modproto.MailKind {
	return []modproto.MailKind{
		{
			Kind: "task.question",
			Reply: &modproto.MailReplyRule{Refuse: &modproto.MailRefusal{
				Code:    "answer_on_task",
				Message: `letter {letter.id} is a task question; answer it on the task: ttasks comment {data.task_key} "<answer>"`,
			}},
			PromptHint: `answer: ttasks comment {data.task_key} "<answer>"`,
		},
		{Kind: "task.answered"},
		{Kind: "task.assigned"},
		{Kind: "task.triage"},
		{Kind: "task.goal"},
		{Kind: "task.budget_exhausted"},
	}
}

// groups are the command groups of the task commands, with the summaries the
// daemon registered for them.
func groups() []modproto.Group {
	return []modproto.Group{
		{Path: "tasks", Summary: "Manage native Tariboy tasks"},
		{Path: "tasks.queue", Summary: "Manage native task queues"},
		{Path: "tasks.queue.pool", Summary: "Manage task queue agent pools"},
		{Path: "tasks.queue.trigger", Summary: "Manage task queue workflow triggers"},
		{Path: "tasks.queue.workflow", Summary: "Bind a workflow image to a task queue"},
		{Path: "tasks.queue.secret", Summary: "Manage the secrets workflow scripts of a task queue receive"},
		{Path: "tasks.queue.env", Summary: "Manage the plain env vars workflow scripts of a task queue receive"},
		{Path: "tasks.queue.source", Summary: "Inspect the workflow sources that create tasks in a task queue"},
		{Path: "tasks.artifacts", Summary: "Manage workflow task artifacts"},
		{Path: "tasks.workflow", Summary: "Inspect and move workflow tasks"},
		{Path: "tasks.workflow.requests", Summary: "Read transition requests of workflow tasks"},
		{Path: "tasks.workflow.runs", Summary: "Read script runs of workflow tasks"},
		{Path: "tasks.comments", Summary: "Manage native task comments"},
		{Path: "tasks.waits", Summary: "Manage the open questions of native tasks"},
		{Path: "tasks.relations", Summary: "Manage native task relations"},
	}
}

// errUnavailable is the answer of a command on a module without a Control.
var errUnavailable = modkit.Error{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable,
	Msg: "module " + Name + " is unavailable"}

// errUnknownPrincipal is the answer to a call whose principal is neither a
// user nor an agent.
var errUnknownPrincipal = modkit.Error{Status: http.StatusForbidden, Code: "forbidden", Msg: "unknown principal"}

// actorOf maps the principal the gateway sets to the task actor:
// user:<login> is the customer, agent:<name> that agent.
func actorOf(principal string) (tasks.Actor, error) {
	kind, name, _ := strings.Cut(principal, ":")
	switch {
	case name == "":
	case kind == "user":
		return tasks.CustomerActor(name), nil
	case kind == "agent":
		return tasks.AgentActor(name), nil
	}
	return tasks.Actor{}, errUnknownPrincipal
}
