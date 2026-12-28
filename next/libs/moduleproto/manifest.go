// Package moduleproto defines the contract between a module process and its host.
package moduleproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const Protocol = 1

type Program struct {
	Name  string   `json:"name"`
	Tools []string `json:"tools"`
}

type APIDependencies struct {
	Required map[string]string `json:"required,omitempty"`
	Optional map[string]string `json:"optional,omitempty"`
}

type Manifest struct {
	APIs          *APIDependencies  `json:"apis,omitempty"`
	Assets        map[string]string `json:"assets,omitempty"`
	PrivateAssets []string          `json:"private_assets,omitempty"`
	CallerContext bool              `json:"caller_context,omitempty"`
	Programs      []Program         `json:"programs,omitempty"`
	Name          string            `json:"name"`
	Version       string            `json:"version"`
	Protocol      int               `json:"protocol"`
	Binary        string            `json:"binary"`
	Services      []Service         `json:"services,omitempty"`
	Events        []string          `json:"events,omitempty"`
	Commands      []Binding         `json:"commands,omitempty"`
	Tools         []Binding         `json:"tools,omitempty"`
	Permissions   Permissions       `json:"permissions"`
}

type Service struct {
	Name    string   `json:"name"`
	Methods []string `json:"methods"`
}

// Binding maps a command or tool to a local service.method.
type Binding struct {
	Name      string              `json:"name"`
	Method    string              `json:"method"`
	Command   *commandkit.Command `json:"command,omitempty"`
	Operation *OperationSchema    `json:"operation,omitempty"`
}

type Permissions struct {
	Methods       []string `json:"methods,omitempty"`
	Subscriptions []string `json:"subscriptions,omitempty"`
}

var (
	identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	filename   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,126}$`)
)

func ValidName(name string) bool {
	return name != "rpc" && name != "core" && name != "daemon" && identifier.MatchString(name)
}

// Decode reads one bounded module.json and validates its requests against the host catalog.
func Decode(r io.Reader, available Permissions) (Manifest, error) {
	return decode(r, &available)
}

func decode(r io.Reader, available *Permissions) (Manifest, error) {
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return Manifest{}, err
	}
	if len(data) > limit || !json.Valid(data) {
		return Manifest{}, errors.New("oversized or invalid module.json")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, err
	}
	if err := checkKeys(json.NewDecoder(bytes.NewReader(data))); err != nil {
		return Manifest{}, err
	}
	if available == nil {
		available = &m.Permissions
	}
	if err := m.Validate(*available); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// encoding/json merges repeated fields and folds case. Walk the already
// type-checked document to check each object's decoded keys independently.
func checkKeys(dec *json.Decoder) error {
	return checkObjectKeys(dec, -1)
}

// After the contract envelope, schema keys may include punctuation and capitals.
func checkObjectKeys(dec *json.Decoder, strictLevels int) error {
	token, err := dec.Token()
	if err != nil || (token != json.Delim('{') && token != json.Delim('[')) {
		return err
	}
	next := strictLevels
	if next > 0 {
		next--
	}
	seen := map[string]bool{}
	for dec.More() {
		if token == json.Delim('{') {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name := key.(string)
			if (strictLevels != 0 && !identifier.MatchString(name)) || seen[name] {
				return fmt.Errorf("invalid or duplicate field %q", name)
			}
			seen[name] = true
		}
		if err := checkObjectKeys(dec, next); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// Validate checks declarations only. The host checks package files, ownership,
// registration conflicts with other modules, and operator grants separately.
func (m Manifest) Validate(available Permissions) error {
	if !ValidName(m.Name) || !filename.MatchString(m.Version) || m.Protocol != Protocol {
		return errors.New("invalid module name, version or protocol")
	}
	if m.APIs != nil {
		if err := m.validateAPIs(); err != nil {
			return err
		}
	}
	if err := m.validateAssets(); err != nil || m.Binary == "" {
		return err
	}
	if !filename.MatchString(m.Binary) || strings.EqualFold(m.Binary, "module.json") {
		return errors.New("invalid module binary")
	}
	services, methods := map[string]bool{}, map[string]bool{}
	for _, s := range m.Services {
		if s.Name == "rpc" || !identifier.MatchString(s.Name) || services[s.Name] || len(s.Methods) == 0 {
			return fmt.Errorf("invalid or duplicate service %q", s.Name)
		}
		services[s.Name] = true
		for _, name := range s.Methods {
			key := s.Name + "." + name
			if !identifier.MatchString(name) || methods[key] {
				return fmt.Errorf("invalid or duplicate method %q", key)
			}
			methods[key] = true
		}
	}
	if err := m.validateBindings(methods); err != nil {
		return err
	}
	if err := m.validatePrograms(); err != nil {
		return err
	}
	events := map[string]bool{}
	for _, name := range m.Events {
		if !identifier.MatchString(name) || events[name] {
			return fmt.Errorf("invalid or duplicate event %q", name)
		}
		events[name] = true
	}
	if err := checkRequests(m.Permissions.Methods, available.Methods, false); err != nil {
		return err
	}
	return checkRequests(m.Permissions.Subscriptions, available.Subscriptions, true)
}

// Dependency returns the minimum API version without granting any methods.
func (m Manifest) Dependency(name string) string {
	if m.APIs == nil {
		return ""
	}
	if v := m.APIs.Required[name]; v != "" {
		return v
	}
	return m.APIs.Optional[name]
}

func (m Manifest) validateAPIs() error {
	if m.Binary == "" {
		return errors.New("backend API dependencies require a binary")
	}
	seen := map[string]bool{}
	for _, deps := range []map[string]string{m.APIs.Required, m.APIs.Optional} {
		for name, version := range deps {
			if name != "core" && !ValidName(name) || !rpckit.ValidAPIVersion(version) || seen[name] {
				return fmt.Errorf("invalid or duplicate API dependency %q", name)
			}
			seen[name] = true
		}
	}
	return nil
}

func checkRequests(requested, available []string, subscription bool) error {
	seen := map[string]bool{}
	for _, name := range requested {
		parts := strings.Split(name, ".")
		if (len(parts) != 3 && !(subscription && len(parts) == 2)) || parts[0] == "daemon" || parts[0] == "rpc" || seen[name] || !slices.Contains(available, name) {
			return fmt.Errorf("invalid, unknown or duplicate permission %q", name)
		}
		for _, part := range parts {
			if !identifier.MatchString(part) {
				return fmt.Errorf("invalid permission %q", name)
			}
		}
		seen[name] = true
	}
	return nil
}

func validBindingName(name string, tool bool) bool {
	if tool {
		return identifier.MatchString(name)
	}
	for part := range strings.SplitSeq(name, ".") {
		if !identifier.MatchString(part) {
			return false
		}
	}
	return len(name) <= 255
}

func (m Manifest) validateBindings(methods map[string]bool) error {
	operations := map[string]bool{}
	for kind, bindings := range [][]Binding{m.Commands, m.Tools} {
		seen := map[string]bool{}
		for _, b := range bindings {
			if !validBindingName(b.Name, kind == 1) || seen[b.Name] || !methods[b.Method] {
				return fmt.Errorf("invalid or duplicate binding %q to %q", b.Name, b.Method)
			}
			if err := b.validateCommand(m.Name, kind == 1); err != nil {
				return err
			}
			if b.Operation != nil {
				if operations[b.Method] {
					return fmt.Errorf("duplicate operation method %q", b.Method)
				}
				operations[b.Method] = true
			}
			seen[b.Name] = true
		}
		for name := range seen {
			for i := range name {
				if name[i] == '.' && seen[name[:i]] {
					return fmt.Errorf("binding %q shadows a subcommand", name[:i])
				}
			}
		}
	}
	return nil
}

func (m Manifest) validatePrograms() error {
	tools := map[string]bool{}
	for _, tool := range m.Tools {
		tools[tool.Name] = true
	}
	names := map[string]bool{strings.ToLower(m.Binary): true}
	for _, p := range m.Programs {
		if !ValidProgramName(p.Name) || names[p.Name] || len(p.Tools) == 0 {
			return fmt.Errorf("invalid or duplicate program %q", p.Name)
		}
		names[p.Name] = true
		seen := map[string]bool{}
		for _, name := range p.Tools {
			if !tools[name] || seen[name] {
				return fmt.Errorf("unknown or duplicate tool %q for program %q", name, p.Name)
			}
			seen[name] = true
		}
	}
	return nil
}

func ValidProgramName(name string) bool {
	switch name {
	case "tariboy", "tariboyd", "tariboy-mail", "tariboy-shim", "ttool", "tmail",
		"version", "operation", "update", "rollback", "help", "completion", "config", "paths", "doctor", "agent", "iteration", "image", "mail", "module", "thread", "harness", "transcript", "tui", "auth", "context", "login", "logout", "user", "token", "cert", "ca", "server", "password", "session":
		return false
	}
	return ValidName(name)
}
