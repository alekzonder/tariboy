package modproto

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

// MailSendRequest is the body of POST mail/send.
type MailSendRequest struct {
	// From is the sender, plugin:<name> or one of mail.senders.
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

// AgentView is the narrow agent projection of the module API.
type AgentView struct {
	// Name is the agent name.
	Name string `json:"name"`
	// Enabled tells whether the agent runs.
	Enabled bool `json:"enabled"`
	// Group is the agent group.
	Group string `json:"group"`
	// Image is the agent image.
	Image string `json:"image"`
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

// Event is one entry of the event log.
type Event struct {
	// Seq is the sequence number.
	Seq int64 `json:"seq"`
	// Type is the event type, one of the Event* constants.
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
	// row of this page, or the requested after when the page has no rows.
	Next int64 `json:"next"`
	// More tells that rows follow this page.
	More bool `json:"more"`
}

// Handover paging: the default and the largest page size of GET handover.
const (
	HandoverDefaultLimit = 1000
	HandoverMaxLimit     = 5000
)
