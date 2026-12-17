// Package moduleapi is the API the daemon offers to modules under
// /api/module/v1/. A module authenticates with its per-life module token; each
// route needs a permission the module declared in its manifest. The package
// depends on small interfaces, so it imports neither the loop nor the daemon.
package moduleapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/groupproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type moduleIdentity = modulehost.Identity

// Sender is the slice of the mail service the module API needs.
type Sender interface {
	Send(mail.Letter) ([]mail.Letter, error)
	CloseMatching(match mail.Match, note string) (int, error)
	ListMatching(match mail.Match) ([]mail.Letter, error)
}

// AgentReader reads the agent projection a module may see.
type AgentReader interface {
	ListAgents() ([]modproto.AgentView, error)
	// GetAgent returns false, with a nil error, for an unknown agent.
	GetAgent(name string) (modproto.AgentView, bool, error)
	RecentIterations(name string) ([]modproto.IterationView, error)
	TerminalIterations(name string) ([]modproto.IterationView, error)
}

// RuntimeFunc builds the launch environment of an agent. It returns an error
// wrapping agent.ErrNotFound for an unknown agent.
type RuntimeFunc func(agent string, argv []string, toolsSocket bool) (modproto.RuntimeResponse, error)

// EnvironmentFunc prepares a script environment. An empty agent name
// selects the global profile and returns an empty working directory.
type EnvironmentFunc func(ctx context.Context, agent string) (cwd string, env []string, err error)

// EventReader provides access to the durable event log.
type EventReader interface {
	Publish(context.Context, string, int, modproto.PublishEventRequest, func() error) (int64, error)
	Read(ctx context.Context, after int64, types []string, limit int, wait time.Duration) ([]modproto.Event, error)
}

// ImageArtifacts is the core's runnable image service on the private socket.
type ImageArtifacts interface {
	OpenImageArtifact(context.Context, string) (modproto.ImageArtifact, io.ReadCloser, error)
	ValidateImageArtifact(context.Context, modproto.ImageArtifact, io.Reader) error
	InstallImageArtifact(context.Context, modproto.ImageArtifact, string, io.Reader) (modproto.ImageInstallResult, error)
}

// Config holds the dependencies of the API. A nil dependency makes the
// routes that need it answer 503 unavailable.
type Config struct {
	Tokens *modulehost.TokenRegistry
	Mail   Sender
	// Removing reads the host's destructive-operation marker under the mail writer.
	Removing func(name string) bool
	// RestoreRevision looks up the active restore for a committed agent view.
	RestoreRevision func(name, incarnation string) *uint64
	// Addresses serves the mail/addresses and mail/position routes; the
	// daemon fills it with the mail service, as Mail.
	Addresses       Addresses
	Agents          AgentReader
	GroupServices   groupproto.Services
	Fields          AgentFieldWriter
	References      AgentReferences
	Runtime         RuntimeFunc
	Environment     EnvironmentFunc
	AuditRedelivery func(name string, req modproto.RedeliveryAuditRequest)
	Events          EventReader
	Handover        Handover
	// KindOwner names the owner of a letter kind (modulehost.Host.MailKindOwner):
	// mail/send refuses a kind another module or the core owns. Nil lets
	// every kind pass.
	KindOwner func(kind string) (string, bool)
	// AI serves the ai/limits and ai/usage routes; the daemon fills it with
	// the AI limits store and the AI proxy's request log.
	AI AI
	// Reader supplies the core's read-only pool for iteration snapshots.
	Reader *sql.DB

	// AutomaticIteration submits a timer to the loop manager.
	AutomaticIteration automaticIteration
	// LatestImages reads published tags directly from the core image store.
	LatestImages LatestImageReader
	// ImageArtifacts transfers runnable images exclusively on the callback socket.
	ImageArtifacts  ImageArtifacts
	StoreCallbacks  StoreCallbacks
	Private         bundled.PrivateHandlers
	TelegramCommand func(http.ResponseWriter, *http.Request, modproto.TelegramCommand)
	// Public and trusted calls use separate service visibility checks.
	CallPublicService func(ctx context.Context, caller, module, name string, in, out any) error
	CallModuleService func(ctx context.Context, caller, module, name string, in, out any) error
	// Focus serves the iterations/focus route; the daemon fills it with the
	// loop manager.
	Focus      Focus
	Operations *operations.Runner
	Stores     *storesource.Provider
	// DaemonDone closes before parent cancellation can revoke a module token.
	DaemonDone     <-chan struct{}
	HasActiveTools func(moduleIdentity) bool
	Log            *slog.Logger
}

// API serves /api/module/v1/.
type API struct {
	cfg Config
	mux *http.ServeMux

	sourceMu sync.Mutex
	source   *workflowSourceLease

	operationsMu      sync.Mutex
	activeOperations  map[int64]*operationLease
	operationsStopped chan struct{}
	stopOperations    sync.Once
}

// New builds the API and its router from the route table.
func New(cfg Config) *API {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	a := &API{
		cfg: cfg, mux: http.NewServeMux(),
		activeOperations:  make(map[int64]*operationLease),
		operationsStopped: make(chan struct{}),
	}
	for _, rt := range routes {
		a.mux.HandleFunc(rt.method+" "+rt.pattern(), a.guard(rt))
	}
	return a
}

// queryParam is one documented query parameter.
type queryParam struct {
	name, typ, description string
}

// route is one entry of the route table. The router and the OpenAPI document
// both read it, so a later task adds a route by adding one entry.
type route struct {
	method string
	// path is relative to modproto.APIPrefix; {name} marks a wildcard.
	path string
	// permission is the manifest permission the route needs.
	permission  string
	private     *bundled.PrivateOperation
	trustedRead bool
	summary     string
	operation   string
	handler     func(*API, http.ResponseWriter, *http.Request, moduleIdentity)
	// query documents the query parameters in the OpenAPI model.
	query []queryParam
	// request is a zero value of the body type, or nil.
	request any
	// result is a zero value of the result type; list tells the result is an
	// array of it.
	result any
	list   bool
}

func (rt route) pattern() string { return modproto.APIPrefix + rt.path }

func (rt route) resultType() reflect.Type { return reflect.TypeOf(rt.result) }

var eventsQuery = []queryParam{
	{"after", "integer", "Cursor: return events with a greater sequence number."},
	{"types", "string", "Comma-separated event types; empty means every type the manifest declares."},
	{"limit", "integer", "Most events to return, 1 to 500; default 100."},
	{"wait_s", "integer", "Seconds to wait for an event when none is ready, 0 to 25."},
}

var lettersQuery = []queryParam{
	{"to", "string", "The recipient; required."},
	{"kinds", "string", "Comma-separated letter kinds, each one of the module's mail.kinds; required."},
	{"state", "string", "open (default): the open letters; any: open, closed and dead."},
	{"idempotency_key", "string", "The key the letter was sent with, mapped as on mail/send."},
	{"order", "string", "oldest (default) or newest first."},
	{"limit", "integer", "Most letters to return, 1 to 500; default 100."},
}

var handoverQuery = []queryParam{
	{"after", "integer", "Cursor: return rows with a greater rowid; the next of the previous page. Default 0. A cursor above 0 is refused with 409 handover_restarted when the database was compacted since the first page or the daemon restarted; read again from 0."},
	{"limit", "integer", "Most rows to return, 1 to 5000; default 1000."},
	{"include_sequence", "integer", "Set to 1 to include the SQLite AUTOINCREMENT counter on the first page (after=0) of an unfinished handover. Default 0."},
}

var aiUsageQuery = []queryParam{
	{"label", "string", "The lease label to group by; required, and only task_id is accepted."},
	{"agent", "string", "Keep the requests of one agent."},
	{"since", "string", "Inclusive lower bound of the request time, in the stored time format."},
	{"until", "string", "Exclusive upper bound of the request time, in the stored time format."},
}

const servicePermission = modproto.PermModulesCallPrefix + "{module}"
const publishPermission = modproto.PermEventsPublishPrefix + "{type}"

// routes is the route table of module API version 1.
var routes = slices.Concat([]route{
	{method: http.MethodPost, path: "scheduler/iteration", permission: modproto.PermSchedulerCallbacks,
		summary: "Arm, check or cancel one automatic iteration", operation: "scheduler.iteration",
		handler: (*API).postAutomaticIteration, request: modproto.AutomaticIterationRequest{}, result: modproto.AutomaticIterationResult{}},
	{method: http.MethodPost, path: "scheduler/mail", permission: modproto.PermSchedulerCallbacks,
		summary: "Deliver one scheduled letter or confirm its committed occurrence", operation: "scheduler.mail",
		handler: (*API).postScheduledMail, request: modproto.ScheduledMailRequest{}, result: modproto.ScheduledMailResult{}},
	{method: http.MethodPost, path: "scheduler/disabled-periods", permission: modproto.PermSchedulerCallbacks,
		summary: "Read up to 500 periods of explicit disablement after a cursor", operation: "scheduler.disabledPeriods",
		handler: (*API).postDisabledPeriods, request: modproto.DisabledPeriodsRequest{}, result: modproto.DisabledPeriodsResult{}},
	{method: http.MethodPost, path: "telegram/command", permission: modproto.PermTelegramCallbacks,
		summary: "Run an agent or task command supported by Telegram", operation: "telegram.command",
		handler: (*API).telegramCommand, request: modproto.TelegramCommand{}, result: json.RawMessage{}},
	{method: http.MethodPost, path: "modules/{module}/services/{service}", permission: servicePermission,
		summary: "Call a shared module service or a public service with services.call:{module}:{service}", operation: "modules.call",
		handler: (*API).postModuleCall, request: json.RawMessage{}, result: json.RawMessage{}},
	{method: http.MethodPost, path: "iterations/images", permission: modproto.PermIterationsImages, trustedRead: true,
		summary: "Read image snapshots of one or two iterations", operation: "iterations.images",
		handler: (*API).postIterationImages, request: modproto.IterationImagesRequest{}, result: modproto.IterationImagesResponse{}},
	{method: http.MethodPost, path: "images/latest", permission: modproto.PermImagesLatest, trustedRead: true,
		summary: "Read latest tag statuses and versions for 1 to 512 distinct image names in request order", operation: "images.latest",
		handler: (*API).postLatestImages, request: modproto.LatestImagesRequest{}, result: modproto.LatestImagesResponse{}},
	{method: http.MethodPost, path: "images/export", permission: modproto.PermImagesPortable,
		summary: "Export a runnable image with its metadata on the private socket", operation: "images.export",
		handler: (*API).postImageExport, request: modproto.ImageExportRequest{}, result: imageTransferFrame{}},
	{method: http.MethodPost, path: "images/validate", permission: modproto.PermImagesPortable,
		summary: "Validate a runnable image on the private socket", operation: "images.validate",
		handler: (*API).postImageValidate, request: imageTransferFrame{}, result: modproto.ImageValidationResult{}},
	{method: http.MethodPost, path: "images/apply", permission: modproto.PermImagesPortable,
		summary: "Install a runnable image at its requested target on the private socket", operation: "images.apply",
		handler: (*API).postImageApply, request: imageTransferFrame{}, result: modproto.ImageInstallResult{}},
	{method: http.MethodPost, path: "images/agent-build", permission: modproto.PermStoresCallbacks,
		summary: "Build an image for an agent on the private socket", operation: "images.agentBuild",
		handler: (*API).postAgentImageBuild, request: modproto.AgentImageBuildRequest{}, result: modproto.AgentImageBuildResult{}},
	{method: http.MethodPost, path: "images/auto-build", permission: modproto.PermStoresCallbacks,
		summary: "Run one automatic Store image build on the private socket", operation: "images.autoBuild",
		handler: (*API).postAutoImageBuild, request: modproto.AutoImageBuildRequest{}, result: modproto.StoreCallbackResult{}},
	{method: http.MethodPost, path: "stores/removed", permission: modproto.PermStoresCallbacks,
		summary: "Report a removed Store registration on the private socket", operation: "stores.removed",
		handler: (*API).postStoreRemoved, request: modproto.StoreRemovedRequest{}, result: modproto.StoreCallbackResult{}},
	{method: http.MethodPost, path: "ai/usage/by-iteration", permission: modproto.PermAIUsage, trustedRead: true,
		summary: "Read AI usage by iteration for a period or task keys", operation: "ai.usage.by_iteration",
		handler: (*API).postAIUsageByIteration, request: modproto.AIUsageByIterationRequest{}, result: modproto.AIUsageByIterationResponse{}},
	{method: http.MethodPost, path: "mail/send", permission: modproto.PermMailSend,
		summary: "Send a letter as the module", operation: "mail.send",
		handler: (*API).sendMail, request: modproto.MailSendRequest{}, result: mail.MailSendResult{}},
	{method: http.MethodPost, path: "mail/close", permission: modproto.PermMailClose,
		summary: "Close open letters of the module's kinds", operation: "mail.close",
		handler: (*API).closeMail, request: modproto.MailCloseRequest{}, result: modproto.MailCloseResponse{}},
	{method: http.MethodGet, path: "mail/letters", permission: modproto.PermMailRead,
		summary: "Read letters of the module's kinds", operation: "mail.letters",
		handler: (*API).readLetters, query: lettersQuery, result: MailLettersResponse{}},
	{method: http.MethodPut, path: "mail/addresses", permission: modproto.PermMailAddresses,
		summary: "Replace the module's mail addresses", operation: "mail.addresses.set",
		handler: (*API).putAddresses, request: modproto.MailAddressesRequest{}, result: modproto.MailAddressesResponse{}},
	{method: http.MethodPost, path: "mail/addresses", permission: modproto.PermMailAddresses,
		summary: "Add a mail address of the module", operation: "mail.addresses.add",
		handler: (*API).postAddress, request: modproto.MailAddressRequest{}, result: modproto.MailAddressesResponse{}},
	{method: http.MethodDelete, path: "mail/addresses/{address}", permission: modproto.PermMailAddresses,
		summary: "Remove a mail address of the module", operation: "mail.addresses.remove",
		handler: (*API).deleteAddress, result: modproto.MailAddressesResponse{}},
	{method: http.MethodGet, path: "mail/position", permission: modproto.PermMailAddresses,
		summary: "Read the highest letter sequence number", operation: "mail.position",
		handler: (*API).getPosition, result: modproto.MailPositionResponse{}},
	{method: http.MethodGet, path: "agents", permission: modproto.PermAgentsRead,
		summary: "List agents", operation: "agents.list",
		handler: (*API).listAgents, result: modproto.AgentView{}, list: true},
	{method: http.MethodGet, path: "agents/{name}", permission: modproto.PermAgentsRead,
		summary: "Get one agent", operation: "agents.get",
		handler: (*API).getAgent, result: modproto.AgentView{}},
	{method: http.MethodGet, path: "agent-references", permission: modproto.PermAgentsReferences,
		summary: "Read a versioned page of the module's agent references", operation: "agents.references.list",
		handler: (*API).getAgentReferences, query: referenceQuery, result: modproto.AgentReferencePage{}},
	{method: http.MethodPatch, path: "agent-references", permission: modproto.PermAgentsReferences,
		summary: "Conditionally hold or release the module's agent references", operation: "agents.references.patch",
		handler: (*API).patchAgentReferences, request: modproto.AgentReferencePatch{}, result: modproto.AgentReferenceResult{}},
	{method: http.MethodGet, path: "groups", permission: modproto.PermAgentsRead,
		summary: "List stored groups", operation: "groups.list",
		handler: (*API).listGroups, result: modproto.GroupView{}, list: true},
	{method: http.MethodGet, path: "agents/{name}/iterations", permission: modproto.PermAgentsRead,
		summary: "List recent agent iterations", operation: "agents.iterations.recent",
		handler: (*API).recentAgentIterations, result: modproto.IterationView{}, list: true},
	{method: http.MethodGet, path: "agents/{name}/iterations/terminal", permission: modproto.PermAgentsRead,
		summary: "List terminal agent iterations", operation: "agents.iterations.terminal",
		handler: (*API).terminalAgentIterations, result: modproto.IterationView{}, list: true},
	{method: http.MethodPut, path: "agents/{name}/fields/{field}", permission: modproto.PermAgentsFields,
		summary: "Project a declared agent field", operation: "agents.fields.project",
		handler: (*API).projectAgentField, request: modproto.AgentFieldProjectionRequest{}, result: modproto.AgentView{}},
	{method: http.MethodPost, path: "agents/{name}/audit/redelivery", permission: modproto.PermAuditRedelivery,
		summary: "Attempt an audit entry for a redelivery after a failed iteration", operation: "audit.redelivery",
		handler: (*API).postRedeliveryAudit, request: modproto.RedeliveryAuditRequest{}, result: modproto.RedeliveryAuditResponse{}},
	{method: http.MethodPost, path: "events", permission: publishPermission,
		summary: "Publish a declared module event", operation: "events.publish",
		handler: (*API).publishEvent, request: modproto.PublishEventRequest{}, result: modproto.PublishEventResponse{}},
	{method: http.MethodGet, path: "events", permission: modproto.PermEventsRead,
		summary: "Read the event log after a cursor", operation: "events.read",
		handler: (*API).readEvents, query: eventsQuery, result: modproto.EventsResponse{}},
	{method: http.MethodPost, path: "agents/{name}/runtime", permission: modproto.PermAgentsRuntime,
		summary: "Get the launch environment of an agent", operation: "agents.runtime",
		handler: (*API).agentRuntime, request: modproto.RuntimeRequest{}, result: modproto.RuntimeResponse{}},
	{method: http.MethodPost, path: "runtime/environment", permission: modproto.PermRuntimeEnvironment,
		summary: "Prepare a global or agent script environment", operation: "runtime.environment",
		handler: (*API).postEnvironment, request: modproto.EnvironmentRequest{}, result: modproto.EnvironmentResponse{}},
	{method: http.MethodPut, path: "ai/limits", permission: modproto.PermAILimits,
		summary: "Replace the module's AI spending limits", operation: "ai.limits.set",
		handler: (*API).putAILimits, request: modproto.AILimitsRequest{}, result: modproto.AILimitsResponse{}},
	{method: http.MethodPost, path: "ai/usage/sum", permission: modproto.PermAIUsage,
		summary: "Sum the AI spending of sets of label values", operation: "ai.usage.sum",
		handler: (*API).postAIUsageSum, request: modproto.AIUsageSumRequest{}, result: modproto.AIUsageSumResponse{}},
	{method: http.MethodGet, path: "ai/usage/by-label", permission: modproto.PermAIUsage,
		summary: "Read the AI work per label value and agent", operation: "ai.usage.by_label",
		handler: (*API).getAIUsageByLabel, query: aiUsageQuery, result: modproto.AIUsageByLabelResponse{}},
	{method: http.MethodPost, path: "iterations/focus", permission: modproto.PermIterationFocus,
		summary: "Set or take back the focus of an agent's running iteration", operation: "iterations.focus",
		handler: (*API).postIterationFocus, request: modproto.IterationFocusRequest{}, result: modproto.IterationFocusResponse{}},
	{method: http.MethodPost, path: "operations", permission: modproto.PermOperationsWrite,
		summary: "Open a workflow build and hold the response until it ends", operation: "operations.create",
		handler: (*API).postOperation, request: modproto.OperationCreateRequest{}, result: modproto.OperationStarted{}},
	{method: http.MethodPost, path: "operations/{id}/log", permission: modproto.PermOperationsWrite,
		summary: "Append a log line to the module's build", operation: "operations.log",
		handler: (*API).postOperationLog, request: modproto.OperationAppendRequest{}, result: modproto.OperationAppendResponse{}},
	{method: http.MethodPost, path: "operations/{id}/finish", permission: modproto.PermOperationsWrite,
		summary: "Record the outcome of the module's build", operation: "operations.finish",
		handler: (*API).postOperationFinish, request: modproto.OperationFinishRequest{}, result: modproto.OperationStarted{}},
	{method: http.MethodPost, path: "stores/workflow-source", permission: modproto.PermStoresWorkflowsRead,
		summary: "Lease a Store workflow source directory", operation: "stores.workflowSource.open",
		handler: (*API).postWorkflowSource, request: modproto.WorkflowSourceRequest{}, result: modproto.WorkflowSourceResponse{}},
	{method: http.MethodPost, path: "stores/workflow-source/{id}/check", permission: modproto.PermStoresWorkflowsRead,
		summary: "Confirm a Store workflow source lease", operation: "stores.workflowSource.check",
		handler: (*API).checkWorkflowSource, request: modproto.WorkflowSourceCheckRequest{}, result: modproto.WorkflowSourceCheckResponse{}},
	// The handover routes need no permission: the token's legacy tables and
	// the core's list of tables per module decide.
	{method: http.MethodGet, path: "handover/{table}",
		summary: "Read a page of a legacy table the module takes over", operation: "handover.rows",
		handler: (*API).getHandover, query: handoverQuery, result: modproto.HandoverResponse{}},
	{method: http.MethodPost, path: "handover/{table}/done",
		summary: "Mark a legacy table as taken over", operation: "handover.done",
		handler: (*API).postHandoverDone, result: modproto.HandoverResponse{}},
}, privateRoutes())

type privateListenerKey struct{}

// PrivateHandler marks only requests from the private callback listener.
func (a *API) PrivateHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), privateListenerKey{}, true)))
	})
}

// ServeHTTP routes a request below modproto.APIPrefix.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, pattern := a.mux.Handler(r); pattern == "" {
		api.WriteErr(w, http.StatusNotFound, "not_found", "unknown module API route "+r.Method+" "+r.URL.Path)
		return
	}
	a.mux.ServeHTTP(w, r)
}

// guard authenticates the call and checks the route permission, then runs the
// handler.
func (a *API) guard(rt route) http.HandlerFunc {
	if rt.private != nil {
		return a.guardPrivate(rt)
	}
	switch rt.permission {
	case modproto.PermSchedulerCallbacks, modproto.PermImagesPortable, modproto.PermStoresCallbacks, modproto.PermTelegramCallbacks:
		return a.guardPrivate(rt)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if rt.trustedRead || boundedUpload(rt.permission) {
			// Even an early refusal can drain part of the body in net/http.
			ctrl := http.NewResponseController(w)
			deadline := time.Now().Add(operationIOTimeout)
			_ = ctrl.SetReadDeadline(deadline)
			_ = ctrl.SetWriteDeadline(deadline)
		}
		permission := rt.permission
		if permission == servicePermission || permission == publishPermission {
			permission = "" // access depends on both identity and target
		}
		id, ok := a.authenticate(w, r, permission)
		if !ok {
			return
		}
		if rt.trustedRead && !id.TrustedModule() {
			api.WriteErr(w, http.StatusForbidden, "forbidden", "read requires a trusted module")
			return
		}
		rt.handler(a, w, r, id)
	}
}

func boundedUpload(permission string) bool {
	switch permission {
	case publishPermission, servicePermission, modproto.PermOperationsWrite, modproto.PermStoresWorkflowsRead, modproto.PermRuntimeEnvironment,
		modproto.PermAuditRedelivery, modproto.PermAgentsFields, modproto.PermAgentsReferences:
		return true
	}
	return false
}

// token extracts the module token from Authorization: Bearer or X-Module-Token.
func token(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(h[len("Bearer "):])
	}
	return strings.TrimSpace(r.Header.Get("X-Module-Token"))
}

func (a *API) authenticate(w http.ResponseWriter, r *http.Request, permission string) (moduleIdentity, bool) {
	if a.cfg.Tokens == nil {
		unavailable(w, "module API tokens")
		return moduleIdentity{}, false
	}
	id, ok := a.cfg.Tokens.Resolve(token(r))
	if !ok {
		api.WriteErr(w, http.StatusUnauthorized, "unauthorized", "invalid module token")
		return moduleIdentity{}, false
	}
	if id.Protocol != modproto.ProtocolV2 {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" is not a protocol 2 module")
		return moduleIdentity{}, false
	}
	if permission != "" && !slices.Contains(id.Permissions, permission) {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" does not declare "+permission)
		return moduleIdentity{}, false
	}
	return id, true
}

func unavailable(w http.ResponseWriter, what string) {
	api.WriteErr(w, http.StatusServiceUnavailable, "unavailable", what+" is not available")
}

// liveIdentity rechecks the token after a request has waited for the writer.
func (a *API) liveIdentity(r *http.Request, id moduleIdentity) (moduleIdentity, error) {
	// Resolve releases its lock before returning. Compare the original
	// lifetime even if a later registration has reused the token string.
	current, ok := a.cfg.Tokens.Resolve(token(r))
	if !ok || current.Lifetime() != id.Lifetime() {
		return moduleIdentity{}, api.UserError{Status: http.StatusUnauthorized, Code: "unauthorized", Msg: "invalid module token"}
	}
	return current, nil
}

func (a *API) stopping(r *http.Request) bool {
	select {
	case <-a.operationsStopped:
	case <-a.cfg.DaemonDone:
	case <-r.Context().Done():
	default:
		return false
	}
	return true
}

// During shutdown an already admitted tool may still need a guarded write.
// The caller has rechecked the token under the writer first.
func (a *API) toolCallbackAllowed(r *http.Request, id moduleIdentity) bool {
	return !a.stopping(r) || r.Context().Err() == nil && a.cfg.HasActiveTools != nil && a.cfg.HasActiveTools(id)
}
