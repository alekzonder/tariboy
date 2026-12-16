package protocol

// API is the part of a manifest that declares what the daemon proxies.
type API struct {
	// Commands are the operator commands, the serializable part of a registry command.
	Commands []Command `json:"commands"`
	// Groups are the command groups the module adds.
	Groups []Group `json:"groups"`
	// RawRoutes are operator routes outside the command registry.
	RawRoutes []Route `json:"raw_routes"`
	// AgentRoutes are the routes agent tools call.
	AgentRoutes []AgentRoute `json:"agent_routes"`
	// ServiceRoutes are typed services on the module socket.
	ServiceRoutes []ServiceRoute `json:"service_routes,omitempty"`
}

// Command declares one operator command.
type Command struct {
	// Path is the dotted command path, for example "script.ls".
	Path string `json:"path"`
	// Summary is the one-line description.
	Summary string `json:"summary"`
	// Help is the long description.
	Help string `json:"help,omitempty"`
	// Args are the command arguments.
	Args []Arg `json:"args,omitempty"`
	// HTTP is the HTTP route of the command, if it has one.
	HTTP *HTTPRoute `json:"http,omitempty"`
	// ResultSchema is the OpenAPI schema of the result.
	ResultSchema map[string]any `json:"result_schema,omitempty"`
	// Schemas are the OpenAPI component schemas the result reaches.
	Schemas map[string]map[string]any `json:"schemas,omitempty"`
	// CLIHidden hides the command from the command line.
	CLIHidden bool `json:"cli_hidden,omitempty"`
}

// Arg declares one command argument.
type Arg struct {
	// Name is the argument name.
	Name string `json:"name"`
	// Flag is the long flag name, if it differs from Name.
	Flag string `json:"flag,omitempty"`
	// Short is the one-letter flag.
	Short string `json:"short,omitempty"`
	// Type is one of the Arg* constants.
	Type string `json:"type"`
	// Default is the default value.
	Default any `json:"default,omitempty"`
	// Required marks a required argument.
	Required bool `json:"required,omitempty"`
	// Repeatable marks an argument that may repeat.
	Repeatable bool `json:"repeatable,omitempty"`
	// Rest marks an argument that takes the rest of the command line.
	Rest bool `json:"rest,omitempty"`
	// Help is the description.
	Help string `json:"help,omitempty"`
	// Schema is an optional JSON schema of the value.
	Schema map[string]any `json:"schema,omitempty"`
}

// HTTPRoute is the HTTP method and path of a command.
type HTTPRoute struct {
	// Method is the HTTP method.
	Method string `json:"method"`
	// Path is the route path with {name} placeholders.
	Path string `json:"path"`
	// MaxBodyBytes bounds the JSON body of the command when positive; zero
	// keeps the core's default of 1 MiB.
	MaxBodyBytes int64 `json:"max_body_bytes,omitempty"`
}

// Group declares a command group.
type Group struct {
	// Path is the group path, for example "script".
	Path string `json:"path"`
	// Summary is the one-line description.
	Summary string `json:"summary"`
}

// Route is an operator route proxied as is.
type Route struct {
	// Method is the HTTP method.
	Method string `json:"method"`
	// Path is the route path with {name} placeholders.
	Path string `json:"path"`
	// Stream marks a GET route that a browser opens as a WebSocket or an
	// event stream: the core accepts the daemon token as the token query
	// parameter, checks the Origin of an unauthenticated request, and passes
	// a 101 Switching Protocols answer through.
	Stream bool `json:"stream,omitempty"`
}

// AgentRoute is a route that an agent tool calls.
type AgentRoute struct {
	// Method is the HTTP method.
	Method string `json:"method"`
	// Path is the route path.
	Path string `json:"path"`
	// Capability is the agent capability the route needs.
	Capability string `json:"capability"`
}

// ServiceRoute declares one typed service on a module socket.
type ServiceRoute struct {
	// Name is the dotted service name, for example "metrics.snapshot".
	Name string `json:"name"`
	// Summary is the one-line description.
	Summary string `json:"summary"`
	// Public exposes this service to modules with an exact operator grant.
	Public bool `json:"public,omitempty"`
	// ModuleCallable shares this service with trusted bundled callers.
	ModuleCallable bool `json:"module_callable,omitempty"`
	// RequestSchema is the OpenAPI schema of the request.
	RequestSchema map[string]any `json:"request_schema"`
	// ResultSchema is the OpenAPI schema of the result.
	ResultSchema map[string]any `json:"result_schema"`
	// Schemas are the component schemas the request and result reach.
	Schemas map[string]map[string]any `json:"schemas,omitempty"`
}

// MailSendRequest is the body of POST mail/send.
type MailSendRequest struct {
	// IfGoal restricts the send to the captured agent and Goal configuration.
	IfGoal *GoalMailCondition `json:"if_goal,omitempty"`
	// From is the sender, module:<name> or one of mail.senders.
	From string `json:"from"`
	// To is the recipient.
	To string `json:"to"`
	// Subject is the letter subject.
	Subject string `json:"subject"`
	// Text is the letter text.
	Text string `json:"text"`
	// Kind is the letter kind.
	Kind string `json:"kind"`
	// Data is the structured payload of the letter.
	Data map[string]any `json:"data,omitempty"`
	// Notice marks a notice letter.
	Notice bool `json:"notice,omitempty"`
	// Instant asks for an immediate delivery.
	Instant bool `json:"instant,omitempty"`
	// IdempotencyKey makes a repeated send return the first letter.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// Letter is the part of a letter a module reads. Its JSON names are those of
// mail.Letter; the daemon answers the whole letter and a module decodes this
// part of it.
type Letter struct {
	// ID is the letter id.
	ID string `json:"id"`
	// Seq is the sequence number of the letter.
	Seq int64 `json:"seq"`
	// From is the sender.
	From string `json:"from"`
	// To is the recipient.
	To string `json:"to"`
	// Subject is the letter subject.
	Subject string `json:"subject"`
	// Body is the letter text.
	Body string `json:"body"`
	// Kind is the letter kind.
	Kind string `json:"kind"`
	// Data is the structured payload of the letter.
	Data map[string]any `json:"data"`
	// NeedsReply marks a request; false is a notice.
	NeedsReply bool `json:"needs_reply"`
	// CreatedAt is the time the letter was written.
	CreatedAt string `json:"created_at"`
	// AnsweredAt is the time the letter was closed, empty while it is open.
	AnsweredAt string `json:"answered_at"`
	// CloseNote is the note of a letter closed without a reply.
	CloseNote string `json:"close_note"`
	// DeadAt is the time the letter was stored dead, empty otherwise.
	DeadAt string `json:"dead_at"`
	// DeadReason is why the letter is dead.
	DeadReason string `json:"dead_reason"`
}

// MailSendResponse is the answer of POST mail/send.
type MailSendResponse struct {
	// Letters are the letters written, one per recipient.
	Letters []Letter `json:"letters"`
}

// MailCloseRequest is the body of POST mail/close. It closes the open letters
// of the module's kinds that every set field selects; IDs or Kinds is required.
type MailCloseRequest struct {
	// IfRecipient restricts the close to the lifetime of the source event.
	IfRecipient *RecipientCondition `json:"if_recipient,omitempty"`
	// IDs are letter ids.
	IDs []string `json:"ids,omitempty"`
	// Kinds are letter kinds, each one of the module's mail.kinds; empty
	// means all of them.
	Kinds []string `json:"kinds,omitempty"`
	// To is the recipient.
	To string `json:"to,omitempty"`
	// Data are top-level data keys (^[a-z][a-z0-9_]*$) and the string value
	// each must hold.
	Data map[string]string `json:"data,omitempty"`
	// Author are the principals the letters speak for: data.from when it is
	// a non-empty string, else the sender. An empty list means no author
	// filter: a caller that means "letters of these authors" and has no
	// authors must not make the call. An empty entry is refused.
	Author []string `json:"author,omitempty"`
	// CreatedBefore keeps the letters created at or before this RFC 3339
	// time; the zero time (year 1) is refused.
	CreatedBefore string `json:"created_before,omitempty"`
	// Note is the close note, at most 200 bytes.
	Note string `json:"note"`
}

// MailCloseResponse is the answer of POST mail/close.
type MailCloseResponse struct {
	// Closed is how many letters the call closed.
	Closed int `json:"closed"`
}

// MailLettersQuery is the query of GET mail/letters.
type MailLettersQuery struct {
	// To is the recipient; required.
	To string
	// Kinds are letter kinds, each one of the module's mail.kinds; required.
	Kinds []string
	// State is "open" (the default) or "any".
	State string
	// IdempotencyKey is the key the module sent the letter with.
	IdempotencyKey string
	// Newest orders newest first; the default is oldest first.
	Newest bool
	// Limit is the most letters to return, 1 to 500; zero means 100.
	Limit int
}

// MailLettersResponse is the answer of GET mail/letters.
type MailLettersResponse struct {
	// Letters are the letters selected, in the requested order.
	Letters []Letter `json:"letters"`
}

// MailAddressesRequest is the body of PUT mail/addresses: the whole set of
// the module's addresses, which replaces the set it holds.
type MailAddressesRequest struct {
	// Addresses are <scheme>:<name> with a scheme of the module's
	// mail.address_schemes; at most 10 000.
	Addresses []string `json:"addresses"`
}

// MailAddressRequest is the body of POST mail/addresses: one address to add.
type MailAddressRequest struct {
	// Address is <scheme>:<name> with a scheme of the module's
	// mail.address_schemes.
	Address string `json:"address"`
}

// MailAddressesResponse is the answer of the mail/addresses routes.
type MailAddressesResponse struct {
	// Addresses is how many addresses the module holds after the call.
	Addresses int `json:"addresses"`
}

// MailPositionResponse is the answer of GET mail/position.
type MailPositionResponse struct {
	// Seq is the highest letter sequence number written, 0 when none.
	Seq int64 `json:"seq"`
}

// DeliverRequest is the body of the module's POST /deliver: one letter to an
// address the module registered.
type DeliverRequest struct {
	// Letter is the letter delivered.
	Letter Letter `json:"letter"`
}

// AgentView is the narrow agent projection of the module API.
type AgentView struct {
	// Name is the agent name.
	Name string `json:"name"`
	// Incarnation identifies this lifetime of the agent on the current host.
	Incarnation string `json:"incarnation"`
	// EventAfter is the last event sequence allocated before this lifetime,
	// or zero for agents that predate lifetime tracking.
	EventAfter int64 `json:"event_after"`
	// Enabled tells whether the agent runs.
	Enabled bool `json:"enabled"`
	// Group is the agent group.
	Group string `json:"group"`
	// Image is the agent image.
	Image string `json:"image"`
	// GoalEnabled tells whether Goal selection is enabled.
	GoalEnabled bool `json:"goal_enabled"`
	// GoalWaitCustomerTimeoutS is the customer-wait grace period in seconds.
	GoalWaitCustomerTimeoutS int `json:"goal_wait_customer_timeout_s"`
	// GoalDeliveryCooldownS is the minimum delay between Goal deliveries.
	GoalDeliveryCooldownS int `json:"goal_delivery_cooldown_s"`
	// CurrentGoalTaskKey is the currently projected Goal task key.
	CurrentGoalTaskKey string `json:"current_goal_task_key"`
	// LastGoalDeliveryAt is the stored time of the last Goal delivery.
	LastGoalDeliveryAt string `json:"last_goal_delivery_at"`
	// GoalConfigRevision changes whenever Goal is enabled or disabled.
	GoalConfigRevision uint64 `json:"goal_config_revision"`
	// RestoreRevision is the initial Goal revision during an active restore.
	RestoreRevision *uint64 `json:"restore_revision,omitempty"`
	// PolicyHalted reports an error-reason halt only.
	PolicyHalted bool `json:"policy_halted"`
	// Halted reports either an error-reason or an idle-limit halt.
	Halted bool `json:"halted"`
}

// ValidAgentIncarnation reports whether id encodes 16 bytes as lowercase hex.
func ValidAgentIncarnation(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// AgentFieldProjectionRequest is the body of PUT agents/{name}/fields/{field}.
// For current_goal_task_key it is one complete Goal projection: every write
// carries the key, its delivery time and the configuration revision it read.
type AgentFieldProjectionRequest struct {
	Value              string `json:"value"`
	LastDeliveryAt     string `json:"last_delivery_at"`
	GoalConfigRevision uint64 `json:"goal_config_revision"`
	// Incarnation and GoalConfigRevision come from the same agent view.
	// Older v1 clients omit the incarnation.
	Incarnation string `json:"incarnation,omitempty"`
}

// GroupView is the narrow stored-group projection of the module API.
type GroupView struct {
	Name string `json:"name"`
}

// IterationView is the narrow iteration-history projection of the module API.
type IterationView struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	EndedAt string `json:"ended_at"`
}

// RuntimeRequest is the body of POST agents/{name}/runtime.
type RuntimeRequest struct {
	// Argv is the command to run as the agent.
	Argv []string `json:"argv"`
	// ToolsSocket turns the daemon access variables on or off.
	ToolsSocket bool `json:"tools_socket"`
}

// RuntimeResponse is the launch environment of an agent.
type RuntimeResponse struct {
	// Cwd is the working directory.
	Cwd string `json:"cwd"`
	// Env is the environment as KEY=VALUE entries.
	Env []string `json:"env"`
	// Argv is the command wrapped in the agent's shell scripts.
	Argv []string `json:"argv"`
	// AgentDir is the root of the agent directory.
	AgentDir string `json:"agent_dir"`
}

// RedeliveryAuditRequest identifies one delivery after a failed iteration.
// Subject and IterationID are opaque strings of 1 to 256 bytes each.
type RedeliveryAuditRequest struct {
	IterationID string `json:"iteration_id" jsonschema:"minLength=1,maxLength=256,description=ID of the latest failed iteration (1 to 256 UTF-8 bytes)."`
	Subject     string `json:"subject" jsonschema:"minLength=1,maxLength=256,description=Delivered task key (1 to 256 UTF-8 bytes)."`
	Failures    int    `json:"failures" jsonschema:"minimum=1,maximum=64"`
	PauseS      int    `json:"pause_s" jsonschema:"minimum=1"`
	LastStatus  string `json:"last_status" jsonschema:"enum=harness_error,enum=timeout,enum=no_i_am_done"`
}

// RedeliveryAuditResponse acknowledges the attempt even when the log could not be written.
type RedeliveryAuditResponse struct {
	Attempted bool `json:"attempted"`
}

// EnvironmentRequest selects a global or agent environment. Agent is
// required only for the agent scope and forbidden for the global scope.
type EnvironmentRequest struct {
	Scope string `json:"scope" jsonschema:"enum=global,enum=agent"`
	Agent string `json:"agent,omitempty"`
}

// EnvironmentResponse carries standard base64 of the working directory
// (empty for global) followed by NAME=value entries, each terminated by NUL.
type EnvironmentResponse struct {
	Data string `json:"data"`
}

// Event is one entry of the event log.
type Event struct {
	// ID and Version are present only for public module events.
	ID      string `json:"id,omitempty"`
	Version int    `json:"version,omitempty"`
	// Seq is the sequence number.
	Seq int64 `json:"seq"`
	// Type is the core or module event type.
	Type string `json:"type"`
	// Agent is the agent the event is about.
	Agent string `json:"agent"`
	// TS is the event time in RFC 3339.
	TS string `json:"ts"`
	// Data is the event payload.
	Data map[string]any `json:"data,omitempty"`
}

// EventsResponse is the answer of GET events.
type EventsResponse struct {
	// Events are the events after the cursor, in order.
	Events []Event `json:"events"`
}

// HandoverResponse is one page of a legacy table.
type HandoverResponse struct {
	// Rows are the table rows of the page as column maps, in rowid order.
	Rows []map[string]any `json:"rows"`
	// Done tells that the table was handed over: it gives no rows any more.
	Done bool `json:"done"`
	// Next is the cursor of the next page (its after): the rowid of the last
	// row of this page, the requested after for an empty page, or zero when done.
	Next int64 `json:"next"`
	// More tells that rows follow this page.
	More bool `json:"more"`
	// Sequence is the AUTOINCREMENT counter on a requested first page before completion.
	Sequence *int64 `json:"sequence,omitempty"`
}

// Handover paging: the default and the largest page size of GET handover.
const (
	HandoverDefaultLimit = 1000
	HandoverMaxLimit     = 5000
)
