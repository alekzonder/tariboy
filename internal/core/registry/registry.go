// Package registry is the single source of truth for every user-facing
// command: the CLI parser, the daemon HTTP router, --help-json and
// /api/openapi.json are all derived from registered Commands.
package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

type ArgType string

const (
	String      ArgType = "string"
	Bool        ArgType = "bool"
	Int         ArgType = "int"
	IntegerList ArgType = "integer-list"
	SecretFile  ArgType = "secret-file"
	JSONObject  ArgType = "json-object"
)

type Arg struct {
	Name       string
	Flag       string
	Short      string // explicit one-letter alias, e.g. "a" for -a
	Type       ArgType
	Default    any
	Required   bool
	Repeatable bool
	// Rest takes every remaining positional as a []string. A Rest arg is a
	// Repeatable string; args declared after it are filled only by their flag.
	Rest bool
	Help string
	// Schema optionally supplies the OpenAPI JSON schema for HTTP-only object or
	// array inputs that do not have a CLI scalar representation.
	Schema map[string]any
}

type HTTPRoute struct {
	Method, Path string
	// MaxBodyBytes bounds JSON decoding when positive; zero keeps the 1 MiB API default.
	MaxBodyBytes int64 `json:"-"`
}

type HandlerFunc[C any] func(c C, p Request) (any, error)

// ExitCode is the error a Local handler returns after it has reported its own
// failure: the CLI prints nothing more and exits with this code.
type ExitCode int

func (e ExitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// FollowFunc is a CLI-local streaming/polling composite. cli.Run invokes it —
// with the daemon socket path — when a command's follow flag is set, instead of
// the normal remote/local dispatch. It prints to out and returns when ctx is
// cancelled (Ctrl-C) or the stream ends.
type FollowFunc func(ctx context.Context, sock string, p Params, out io.Writer) error

type Command[C any] struct {
	Path    string
	Summary string
	Help    string
	Args    []Arg
	// ResultSchema constrains the value stored under the standard result
	// envelope in generated OpenAPI. Nil keeps the backward-compatible free
	// result value for commands that have not declared a schema yet.
	ResultSchema map[string]any
	// Schemas contributes reusable OpenAPI component schemas referenced by this
	// command's request or result metadata.
	Schemas map[string]map[string]any
	HTTP    *HTTPRoute
	Handler HandlerFunc[C]
	// Local runs in the CLI process instead of the HTTP call; Handler and HTTP
	// still serve the API. It prints its own output and its result
	// only feeds ExitCodeFrom. A command with only Local has no route and the
	// daemon never runs it. Used for verbs that must work while the daemon is
	// down: daemon start/stop/status, update and compose.
	Local HandlerFunc[C]
	// AbsPathArgs names string args the CLI makes absolute against its own
	// working directory before it sends them, because the daemon resolves
	// paths against another one.
	AbsPathArgs []string
	// ExitCodeFrom derives the CLI exit code from a successful result, for a
	// command that reports failure in its result rather than as an error.
	ExitCodeFrom func(result json.RawMessage) int
	// FollowFlag names a Bool arg that switches this (otherwise remote) command
	// into follow mode; when that arg is true, cli.Run runs Follow (a CLI-local
	// composite over the daemon socket) instead of the HTTP dispatch. Used by
	// `logs -f` (SSE stream) and `channel tail -f` (poll for new messages).
	FollowFlag string
	Follow     FollowFunc
	// CLIHidden keeps a command off the CLI surface entirely: it is not
	// resolvable as an argv path and is omitted from CLI help. The daemon HTTP
	// route (and openapi) is unaffected. Used for endpoints that are called only
	// by CLI-local composites (e.g. secret.store, whose value must never land in
	// argv/ps/shell history — see secret.set).
	CLIHidden bool
	// Module is the name of the module that contributed the command; empty
	// for core commands. The API server keeps module commands out of its
	// route table: the module gateway serves them while the module is active.
	Module string
}

// Registry is safe for concurrent use: the gateway registers and removes
// module commands while the server reads the registry.
type Registry[C any] struct {
	mu      sync.RWMutex
	byPath  map[string]Command[C]
	byRoute map[string]string // "GET /api/x" -> path
	byGroup map[string]string // dotted group path -> summary
}

func New[C any]() *Registry[C] {
	return &Registry[C]{
		byPath:  map[string]Command[C]{},
		byRoute: map[string]string{},
		byGroup: map[string]string{},
	}
}

func (r *Registry[C]) Register(c Command[C]) error {
	if c.Path == "" {
		return fmt.Errorf("command path must not be empty")
	}
	if c.Summary == "" {
		return fmt.Errorf("command %s: summary required", c.Path)
	}
	if c.Handler == nil && c.Local == nil {
		return fmt.Errorf("command %s: handler required", c.Path)
	}
	if c.Handler == nil && c.HTTP != nil {
		return fmt.Errorf("command %s: an HTTP route needs a handler", c.Path)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byPath[c.Path]; dup {
		return fmt.Errorf("duplicate command path %s", c.Path)
	}
	if c.HTTP != nil {
		key := c.HTTP.Method + " " + c.HTTP.Path
		if owner, dup := r.byRoute[key]; dup {
			return fmt.Errorf("route %s already owned by %s", key, owner)
		}
		r.byRoute[key] = c.Path
	}
	r.byPath[c.Path] = c
	return nil
}

// Unregister removes the command at path and frees its HTTP route. An unknown
// path is a no-op.
func (r *Registry[C]) Unregister(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byPath[path]
	if !ok {
		return
	}
	if c.HTTP != nil {
		delete(r.byRoute, c.HTTP.Method+" "+c.HTTP.Path)
	}
	delete(r.byPath, path)
}

// UnregisterGroup removes the group at path. An unknown path is a no-op.
func (r *Registry[C]) UnregisterGroup(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byGroup, path)
}

func (r *Registry[C]) Get(path string) (Command[C], bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byPath[path]
	return c, ok
}

func (r *Registry[C]) Commands() []Command[C] {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.commandsLocked()
}

func (r *Registry[C]) commandsLocked() []Command[C] {
	out := make([]Command[C], 0, len(r.byPath))
	for _, c := range r.byPath {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

type Group struct{ Path, Summary string }

// RegisterGroup describes an intermediate command-tree node (agent, agent.status).
func (r *Registry[C]) RegisterGroup(path, summary string) error {
	if path == "" {
		return fmt.Errorf("group path must not be empty")
	}
	if summary == "" {
		return fmt.Errorf("group %s: summary required", path)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byGroup[path]; dup {
		return fmt.Errorf("duplicate group path %s", path)
	}
	if _, clash := r.byPath[path]; clash {
		return fmt.Errorf("group %s collides with command of the same path", path)
	}
	r.byGroup[path] = summary
	return nil
}

func (r *Registry[C]) Group(path string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.byGroup[path]
	return s, ok
}

func (r *Registry[C]) Groups() []Group {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Group, 0, len(r.byGroup))
	for p, s := range r.byGroup {
		out = append(out, Group{Path: p, Summary: s})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Validate enforces the group model: every ancestor prefix of a multi-segment
// command OR group path must be a registered group, and no command path may
// equal a group path. Run once after all Register/RegisterGroup calls.
func (r *Registry[C]) Validate() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for path := range r.byPath {
		if _, isGroup := r.byGroup[path]; isGroup {
			return fmt.Errorf("command %s has the same path as a group", path)
		}
		parts := strings.Split(path, ".")
		for i := 1; i < len(parts); i++ {
			prefix := strings.Join(parts[:i], ".")
			if _, ok := r.byGroup[prefix]; !ok {
				return fmt.Errorf("command %s: parent group %q has no registered summary", path, prefix)
			}
		}
	}
	// A group path is itself a tree node, so its ancestors must exist too:
	// registering "a.b" with no "a" group leaves "tariboy a" unknown and
	// "a.b" unreachable. Hold groups to the same ancestry rule as commands.
	for path := range r.byGroup {
		parts := strings.Split(path, ".")
		for i := 1; i < len(parts); i++ {
			prefix := strings.Join(parts[:i], ".")
			if _, ok := r.byGroup[prefix]; !ok {
				return fmt.Errorf("group %s: parent group %q has no registered summary", path, prefix)
			}
		}
	}
	return nil
}

// Tree renders {"daemon": {"status": {"summary": ..., "args": [...]}}}.
func (r *Registry[C]) Tree() map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	root := map[string]any{}
	for _, c := range r.commandsLocked() {
		// CLIHidden commands are off the CLI surface (not in -h), so keep them
		// out of --help-json too — otherwise the two disagree on what's exposed.
		if c.CLIHidden {
			continue
		}
		node := root
		parts := strings.Split(c.Path, ".")
		for i, p := range parts[:len(parts)-1] {
			child, ok := node[p].(map[string]any)
			if !ok {
				child = map[string]any{}
				node[p] = child
			}
			if s, ok := r.byGroup[strings.Join(parts[:i+1], ".")]; ok {
				child["summary"] = s
			}
			node = child
		}
		leaf := map[string]any{"summary": c.Summary}
		if c.Help != "" {
			leaf["help"] = c.Help
		}
		if c.HTTP != nil {
			leaf["http"] = map[string]string{"method": c.HTTP.Method, "path": c.HTTP.Path}
		}
		args := []map[string]any{}
		for _, a := range c.Args {
			arg := map[string]any{
				"name": a.Name, "flag": a.Flag, "short": a.Short, "type": string(a.Type),
				"required": a.Required, "repeatable": a.Repeatable, "default": a.Default, "help": a.Help,
			}
			if a.Rest {
				arg["rest"] = true
			}
			args = append(args, arg)
		}
		leaf["args"] = args
		node[parts[len(parts)-1]] = leaf
	}
	return root
}
