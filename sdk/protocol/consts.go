// Package protocol is the wire contract between the daemon and its modules:
// the protocol 2 manifest, the module API request and response types, the hook
// payloads and the fixed strings both sides agree on. The daemon and a module
// may both import it, so it imports only the standard library.
package protocol

import (
	"fmt"
	"os"
	"time"
)

// ProtocolV2 is the manifest protocol version that declares an API, hooks and
// events.
const ProtocolV2 = 2

// TimeLayout is the canonical stored UTC format with nine fractional digits.
const TimeLayout = "2006-01-02T15:04:05.000000000Z"

// APIPrefix is the path prefix of the module API the daemon serves.
const APIPrefix = "/api/module/v1/"

// The binary limit includes the directory and all NUL separators. The
// response limit includes the base64 encoding and the entire JSON envelope.
const (
	MaxEnvironmentBytes         = 8 << 20
	MaxEnvironmentEntries       = 1 << 16
	MaxEnvironmentResponseBytes = 12 << 20
)

// OperatorDeadline selects a host-only exception to the gateway timeout.
type OperatorDeadline string

const (
	DeadlineCaller OperatorDeadline = "caller"
	DeadlineWait   OperatorDeadline = "wait"
)

// Headers the daemon sets on a request it proxies to a module. A client's own
// values are removed first, so a module sees only the daemon's.
const (
	// HeaderCaller identifies the caller as operator, agent, core or module:<name>.
	HeaderCaller = "X-Tariboy-Caller"
	// HeaderPrincipal names the authenticated principal of the call.
	HeaderPrincipal = "X-Tariboy-Principal"
	// HeaderAgent names the calling agent on an agent route.
	HeaderAgent = "X-Tariboy-Agent"
	// HeaderIteration carries the iteration id of the calling agent.
	HeaderIteration = "X-Tariboy-Iteration"
)

// Permissions a manifest declares and the daemon checks on every module API call.
const (
	// PermMailSend allows sending letters.
	PermMailSend = "mail.send"
	// PermAgentsRead allows reading the agent list and one agent.
	PermAgentsRead = "agents.read"
	// PermAgentsReferences allows an embedded module to hold and release its own agent references.
	PermAgentsReferences = "agents.references"
	// PermAgentsFields allows projecting the agent fields declared in agent_fields.
	// Shipped modules only.
	PermAgentsFields = "agents.fields"
	// PermAgentsRuntime allows requesting a launch environment for an agent.
	PermAgentsRuntime = "agents.runtime"
	// PermRuntimeEnvironment allows a bundled module to obtain a prepared
	// global or agent environment, including secrets, without daemon access.
	PermRuntimeEnvironment = "runtime.environment"
	// PermAuditRedelivery allows a module to report a redelivery for audit.
	PermAuditRedelivery = "audit.redelivery"
	// PermEventsRead allows reading the event log.
	PermEventsRead = "events.read"
	// PermMailSendAs allows sending letters as an agent or a user. Core
	// modules only.
	PermMailSendAs = "mail.send_as"
	// PermMailClose allows closing letters of the module's own kinds.
	PermMailClose = "mail.close"
	// PermMailRead allows reading letters of the module's own kinds. Core
	// modules only.
	PermMailRead = "mail.read"
	// PermMailAddresses allows registering addresses of the module's own
	// address schemes.
	PermMailAddresses = "mail.addresses"
	// PermAILimits allows replacing the module's AI spending limits. Core
	// modules only.
	PermAILimits = "ai.limits"
	// PermAIUsage allows reading the AI spending of a label's values. Core
	// modules only.
	PermAIUsage = "ai.usage"
	// PermIterationsImages grants a trusted module iteration image snapshots.
	PermIterationsImages = "iterations.images"
	// PermImagesLatest allows a trusted module to read published latest tag versions.
	PermImagesLatest = "images.latest"
	// PermImagesPortable allows the trusted Stores module to transfer runnable images.
	PermImagesPortable = "images.portable"
	// PermServicesCallPrefix takes an exact provider:service pair.
	PermServicesCallPrefix = "services.call:"
	// PermModulesCallPrefix must be followed by the exact target module name.
	PermModulesCallPrefix = "modules.call:"
	// PermIterationFocus allows setting and taking back the AI lease labels
	// and the focus key of an agent's running iteration. Core modules only:
	// it relabels an iteration's AI spending.
	PermIterationFocus = "iteration.focus"
	// PermOperationsWrite allows a core module to create, log and finish its own workflow builds.
	PermOperationsWrite = "operations.write"
	// PermStoresWorkflowsRead allows a bundled module to lease a Store workflow source.
	PermStoresWorkflowsRead = "stores.workflows.read"
	// PermStoresCallbacks allows trusted Stores to request builds and report removals.
	PermStoresCallbacks = "stores.callbacks"
	// PermComposeCallbacks lets bundled Compose provision teams and run first-time setup.
	PermComposeCallbacks = "compose.callbacks"
	// PermTelegramCallbacks is reserved for the bundled Telegram provider.
	PermTelegramCallbacks = "telegram.callbacks"
)

// Agent fields a shipped module may declare in agent_fields and project through
// the module API.
const (
	// AgentFieldCurrentGoalTaskKey is the current Goal projection. Its write
	// also carries the last delivery time and Goal configuration revision.
	AgentFieldCurrentGoalTaskKey = "current_goal_task_key"
)

// Hooks the daemon calls on a module socket.
const (
	// HookAgentExport exports the module's data of one agent.
	HookAgentExport = "agent.export"
	// HookAgentImport imports the module's data of one agent.
	HookAgentImport = "agent.import"
	// HookDataSnapshot writes a consistent copy of the module's data.
	HookDataSnapshot = "data.snapshot"
	// HookMaintenanceNightly asks each provider to clean up its expired data.
	HookMaintenanceNightly = "maintenance.nightly"
	// HookModuleStop asks the module to stop.
	HookModuleStop = "module.stop"
	// HookIterationPrepare asks the module what an iteration works on: its
	// focus, the letters it renders, the labels of its AI lease and the
	// prompt slots. Shipped modules only; one module provides it.
	HookIterationPrepare = "iteration.prepare"
	// HookMailTidy lets the module close an agent's letters that must not
	// start an iteration, before the core counts them. Shipped modules only;
	// one module provides it.
	HookMailTidy = "mail.tidy"
	// HookAgentRemoveCheck asks a module whether an agent may be removed or
	// purged before the core tears it down. Shipped modules only; every
	// module that declares it is consulted, in module-name order.
	HookAgentRemoveCheck = "agent.remove.check"
)

// HookTimeout is how long the daemon waits for a hook to answer; it bounds
// module.stop. The data hooks have their own, longer limits below.
const HookTimeout = 5 * time.Second

// AgentDataHookTimeout is how long the daemon waits for agent.export and
// agent.import: a backup or restore of one agent.
const AgentDataHookTimeout = 60 * time.Second

// SnapshotHookTimeout is how long the daemon waits for data.snapshot: a copy
// of the module's whole database during the nightly backup.
const SnapshotHookTimeout = 5 * time.Minute

// StopGrace is how long the daemon waits for a module process to exit after
// SIGTERM before it sends SIGKILL.
const StopGrace = 5 * time.Second

// StopBudget is the worst-case time one module takes to stop: the module.stop
// hook, then the SIGTERM grace, then SIGKILL. Modules stop in parallel, so a
// caller that waits for the daemon to stop (daemon stop, restart) waits at
// least this long plus a margin before it kills the daemon.
const StopBudget = HookTimeout + StopGrace

// Reasons carried by StopRequest.
const (
	// StopReasonStop is a plain stop of the module.
	StopReasonStop = "stop"
	// StopReasonHandoff is a stop before another process takes over.
	StopReasonHandoff = "handoff"
	// StopReasonDisable is a stop because the module is disabled.
	StopReasonDisable = "disable"
)

// Event types in the event log.
const (
	// EventAgentCreated is written when an agent is created.
	EventAgentCreated = "agent.created"
	// EventAgentRemoved is written when an agent is removed.
	EventAgentRemoved = "agent.removed"
	// EventAILimitExhausted is written when the AI proxy refuses a request
	// because a module's spending limit is exhausted. A module declares it
	// only with the permission ai.limits.
	EventAILimitExhausted = "ai.limit.exhausted"
	// EventIterationFinished is written in the transaction that ends an
	// iteration; its data is IterationFinished. It carries the focus key, so
	// only a module shipped with tariboy may declare it.
	EventIterationFinished = "iteration.finished"
	// EventAgentChanged is written after an operation that may change what an
	// agent works on: start, stop, a loop configuration change, a restart or
	// an image change. Its data is AgentChanged.
	EventAgentChanged = "agent.changed"
	// EventAgentConfigChanged is written in the same transaction as a
	// goal_enabled transition and its configuration revision increment; its
	// data is AgentConfigChanged and never carries a task key. Only a module
	// shipped with tariboy may declare it.
	EventAgentConfigChanged = "agent.config_changed"
	// EventCustomerRenamed remains reserved for shipped modules. The core
	// does not emit it when the configured customer login changes.
	EventCustomerRenamed = "customer.renamed"
)

// Reasons carried by AgentChanged.
const (
	ChangedStart   = "start"
	ChangedStop    = "stop"
	ChangedConfig  = "config"
	ChangedRestart = "restart"
	ChangedImage   = "image"
)

// Error codes of the module API and of the gateway.
const (
	// CodeModuleUnavailable is answered with 503 when the module is down or hung.
	CodeModuleUnavailable = "module_unavailable"
	// CodeCursorExpired is answered with 410 when an event cursor is older than the kept log or ahead of the last issued seq.
	CodeCursorExpired = "cursor_expired"
	// CodeLaunchFailed is answered with 422 when launch preparation fails.
	// Only agents/{name}/runtime includes error.details.agent_dir.
	CodeLaunchFailed = "launch_failed"
	// CodeAgentNotFound confirms a missing agent to runtime/environment.
	CodeAgentNotFound = "agent_not_found"
	// CodeHandoverRestarted is answered with 409 by handover/{table} to a
	// page after the first one when the database was compacted since the
	// first page of the pass, or when no pass of the table began in this
	// daemon process: the rowid cursor may point at another row. The module
	// drops what it read of the table and reads it again from after=0.
	CodeHandoverRestarted = "handover_restarted"
	// CodeNotFound is answered with 404 when the named resource does not exist.
	CodeNotFound = "not_found"
	// CodeInboxFull is answered with 409 by mail/send when the recipient's
	// inbox is full: the letter is stored dead and error.details.letter
	// carries it.
	CodeInboxFull = "inbox_full"
)

// LaunchError is the failure to build the launch of an existing agent: its
// secrets cannot be loaded, bash is missing, and the like. Msg is the text a
// script log records for it.
type LaunchError struct {
	// AgentDir is the absolute root of the agent directory.
	AgentDir string
	// Msg is the cause.
	Msg string
}

func (e *LaunchError) Error() string { return e.Msg }

// Values of Arg.Type.
const (
	// ArgString is a string argument.
	ArgString = "string"
	// ArgBool is a boolean flag.
	ArgBool = "bool"
	// ArgInt is an integer argument.
	ArgInt = "int"
	// ArgIntegerList is a list of integers.
	ArgIntegerList = "integer_list"
	// ArgSecretFile is a secret read from a file.
	ArgSecretFile = "secret_file"
	// ArgJSONObject is a JSON object.
	ArgJSONObject = "json_object"
)

// LaunchVariable pairs the current and previous spelling for protocol 2.
type LaunchVariable struct{ Current, Legacy string }

var (
	ModuleNameEnv    = LaunchVariable{"TARIBOY_MODULE_NAME", "TARIBOY_PLUGIN_NAME"}
	ModuleSocketEnv  = LaunchVariable{"TARIBOY_MODULE_SOCKET", "TARIBOY_PLUGIN_SOCKET"}
	ModuleWorkdirEnv = LaunchVariable{"TARIBOY_MODULE_WORKDIR", "TARIBOY_PLUGIN_WORKDIR"}
	ModuleTokenEnv   = LaunchVariable{"TARIBOY_MODULE_TOKEN", "TARIBOY_PLUGIN_TOKEN"}
)

// Append sets both names for compatibility with existing executables.
func (v LaunchVariable) Append(env []string, value string) []string {
	return append(env, v.Current+"="+value, v.Legacy+"="+value)
}

// Lookup accepts either spelling. Even an explicitly empty value must agree.
func (v LaunchVariable) Lookup() (string, error) {
	current, ok := os.LookupEnv(v.Current)
	legacy, old := os.LookupEnv(v.Legacy)
	if !ok {
		return legacy, nil
	}
	if old && current != legacy {
		return "", fmt.Errorf("conflicting values for %s and %s", v.Current, v.Legacy)
	}
	return current, nil
}

// ModuleLaunchEnv lists private module variables excluded from agent launches.
var ModuleLaunchEnv = []string{
	ModuleNameEnv.Current, ModuleNameEnv.Legacy,
	ModuleSocketEnv.Current, ModuleSocketEnv.Legacy,
	ModuleWorkdirEnv.Current, ModuleWorkdirEnv.Legacy,
	ModuleTokenEnv.Current, ModuleTokenEnv.Legacy,
}

// DaemonAccessEnv lists the variables excluded from isolated script environments.
var DaemonAccessEnv = append([]string{"TARIBOY_TOOLS_SOCKET", "TARIBOY_DAEMON_SOCKET"}, ModuleLaunchEnv...)
