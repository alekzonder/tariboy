package plugins

import (
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/bundled"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

var senderRE = regexp.MustCompile(`^system:[a-z][a-z0-9-]*$`)

var (
	mailRefusalCodeRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	// mailPlaceholderRE finds every {...} of a refusal message or a prompt
	// hint; mailDataPlaceholderRE is the allowed {data.<name>} form.
	mailPlaceholderRE     = regexp.MustCompile(`\{[^{}]*\}`)
	mailDataPlaceholderRE = regexp.MustCompile(`^\{data\.[a-z][a-z0-9_]*\}$`)
	addressSchemeRE       = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// maxMailTemplateBytes bounds a refusal message and a prompt hint.
const maxMailTemplateBytes = 500

var (
	knownPermissions = []string{
		modproto.PermMailSend, modproto.PermAgentsRead, modproto.PermAgentsFields, modproto.PermAgentsRuntime, modproto.PermEventsRead,
		modproto.PermMailSendAs, modproto.PermMailClose, modproto.PermMailRead, modproto.PermMailAddresses,
		modproto.PermAILimits, modproto.PermAIUsage, modproto.PermIterationFocus, modproto.PermOperationsWrite, modproto.PermStoresWorkflowsRead,
		modproto.PermRuntimeEnvironment, modproto.PermAuditRedelivery, modproto.PermAgentsReferences,
		modproto.PermIterationsImages, modproto.PermImagesLatest, modproto.PermImagesPortable, modproto.PermStoresCallbacks,
		modproto.PermComposeCallbacks, modproto.PermTelegramCallbacks, modproto.PermSchedulerCallbacks,
	}
	knownAgentFields = []string{bundled.GoalField}
	knownHooks       = []string{
		modproto.HookAgentExport, modproto.HookAgentImport, modproto.HookDataSnapshot, modproto.HookModuleStop,
		modproto.HookIterationPrepare, modproto.HookMailTidy, modproto.HookAgentRemoveCheck, modproto.HookMaintenanceNightly,
	}
	knownEvents = []string{modproto.EventAgentCreated, modproto.EventAgentRemoved, modproto.EventAILimitExhausted,
		modproto.EventIterationFinished, modproto.EventAgentChanged, modproto.EventAgentConfigChanged, modproto.EventCustomerRenamed}
	knownArgTypes = []string{modproto.ArgString, modproto.ArgBool, modproto.ArgInt, modproto.ArgIntegerList, modproto.ArgSecretFile, modproto.ArgJSONObject}
)

// IsModule reports whether the manifest is a protocol 2 module manifest.
func (m Manifest) IsModule() bool { return m.ProtocolVersion == modproto.ProtocolV2 }

// HasHook reports whether the manifest declares the hook.
func (m Manifest) HasHook(name string) bool { return slices.Contains(m.Hooks, name) }

// HasPermission reports whether the manifest declares the permission.
func (m Manifest) HasPermission(name string) bool { return slices.Contains(m.Permissions, name) }

// hasV2Sections reports whether any protocol 2 only field is set.
func (m Manifest) hasV2Sections() bool {
	api := m.API
	return m.Requires.Core != "" || len(m.Requires.Modules) > 0 ||
		len(m.Permissions) > 0 || len(m.AgentFields) > 0 || len(m.Capabilities) > 0 ||
		len(api.Commands) > 0 || len(api.Groups) > 0 || len(api.RawRoutes) > 0 || len(api.AgentRoutes) > 0 ||
		len(api.ServiceRoutes) > 0 ||
		len(m.AgentBins) > 0 || len(m.Hooks) > 0 || len(m.Events) > 0 || len(m.Publishes) > 0 ||
		len(m.AgentData) > 0 || len(m.LegacyTables) > 0 || len(m.UI) > 0 ||
		len(m.Mail.Senders) > 0 || len(m.Mail.LegacyKeyPrefixes) > 0 ||
		len(m.Mail.Kinds) > 0 || len(m.Mail.AddressSchemes) > 0
}

// kindNames returns the kinds of mail.kinds.
func (c MailCaps) kindNames() []string {
	if len(c.Kinds) == 0 {
		return nil
	}
	out := make([]string, len(c.Kinds))
	for i, k := range c.Kinds {
		out[i] = k.Kind
	}
	return out
}

func (m Manifest) validateV2() error {
	for _, check := range []func() error{
		m.validateV2Names, m.validatePublicEvents, m.validateV2AgentFields, m.validateV2Requires,
		m.validateV2Mail, m.validateV2API, m.validateV2Bins, m.validateV2AgentData,
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (m Manifest) validateV2Names() error {
	for _, list := range []struct {
		what  string
		items []string
		known []string
	}{
		{"permission", m.Permissions, knownPermissions},
		{"agent field", m.AgentFields, knownAgentFields},
		{"hook", m.Hooks, knownHooks},
		{"event", m.Events, knownEvents},
	} {
		for _, item := range list.items {
			if list.what == "permission" && eventPermission(item) || list.what == "event" && strings.HasPrefix(item, "module.") {
				continue
			}
			if target, ok := strings.CutPrefix(item, modproto.PermServicesCallPrefix); ok && list.what == "permission" {
				provider, service, _ := strings.Cut(target, ":")
				if !ValidName(provider) || provider == m.Name || !modproto.ValidDottedName(service) {
					return fmt.Errorf("module %s declares invalid service permission %q", m.Name, item)
				}
				continue
			}
			if target, ok := strings.CutPrefix(item, modproto.PermModulesCallPrefix); ok && list.what == "permission" {
				if !ValidName(target) || target == m.Name {
					return fmt.Errorf("module %s declares invalid service target %q", m.Name, target)
				}
				continue
			}
			if !slices.Contains(list.known, item) {
				return fmt.Errorf("module %s declares unknown %s %q", m.Name, list.what, item)
			}
		}
	}
	if m.Mail.Send && !m.HasPermission(modproto.PermMailSend) {
		return fmt.Errorf("module %s declares mail.send without permission %s", m.Name, modproto.PermMailSend)
	}
	return nil
}

func (m Manifest) validateV2AgentFields() error {
	seen := map[string]bool{}
	for _, field := range m.AgentFields {
		if seen[field] {
			return fmt.Errorf("module %s declares agent field %q more than once", m.Name, field)
		}
		seen[field] = true
	}
	return nil
}

func (m Manifest) validateV2Requires() error {
	if m.Requires.Core == "" {
		return nil
	}
	if _, ok := parseCoreFloor(m.Requires.Core); !ok {
		return fmt.Errorf("module %s has invalid requires.core %q (want >=X.Y.Z)", m.Name, m.Requires.Core)
	}
	return nil
}

func (m Manifest) validateV2Mail() error {
	if len(m.Mail.Senders) > 0 && !m.HasPermission(modproto.PermMailSend) {
		return fmt.Errorf("module %s declares mail.senders without permission %s", m.Name, modproto.PermMailSend)
	}
	for _, sender := range m.Mail.Senders {
		if !senderRE.MatchString(sender) {
			return fmt.Errorf("module %s has invalid mail sender %q (want system:<component>)", m.Name, sender)
		}
	}
	if len(m.Mail.LegacyKeyPrefixes) > 0 && !m.HasPermission(modproto.PermMailSend) {
		return fmt.Errorf("module %s declares mail.legacy_key_prefixes without permission %s", m.Name, modproto.PermMailSend)
	}
	for _, prefix := range m.Mail.LegacyKeyPrefixes {
		if prefix == "" || !strings.HasSuffix(prefix, ":") && !strings.HasSuffix(prefix, "-") {
			return fmt.Errorf("module %s has invalid legacy key prefix %q (want a non-empty prefix ending with : or -)", m.Name, prefix)
		}
	}
	if err := m.validateV2MailKinds(); err != nil {
		return err
	}
	return m.validateV2AddressSchemes()
}

// validateV2MailKinds checks mail.kinds and the permissions that act on them.
func (m Manifest) validateV2MailKinds() error {
	if len(m.Mail.Kinds) == 0 {
		for _, perm := range []string{modproto.PermMailClose, modproto.PermMailRead} {
			if m.HasPermission(perm) {
				return fmt.Errorf("module %s declares permission %s without mail.kinds", m.Name, perm)
			}
		}
		return nil
	}
	seen := map[string]bool{}
	for _, k := range m.Mail.Kinds {
		switch {
		case !modproto.ValidDottedName(k.Kind):
			return fmt.Errorf("module %s has invalid mail kind %q (want <domain>.<name> in lower case)", m.Name, k.Kind)
		case seen[k.Kind]:
			return fmt.Errorf("module %s declares mail kind %q more than once", m.Name, k.Kind)
		case slices.Contains(CoreMailKinds, k.Kind):
			return fmt.Errorf("module %s may not declare mail kind %q: the core sends it", m.Name, k.Kind)
		}
		seen[k.Kind] = true
		if err := m.validateV2MailKindRule(k); err != nil {
			return err
		}
	}
	return nil
}

// validateV2MailKindRule checks the reply rule and the prompt hint of one kind.
func (m Manifest) validateV2MailKindRule(k modproto.MailKind) error {
	if k.Reply != nil {
		refuse := k.Reply.Refuse
		if refuse == nil {
			return fmt.Errorf("module %s mail kind %q has a reply rule without refuse", m.Name, k.Kind)
		}
		if !mailRefusalCodeRE.MatchString(refuse.Code) {
			return fmt.Errorf("module %s mail kind %q has invalid refusal code %q (want ^[a-z][a-z0-9_]*$)", m.Name, k.Kind, refuse.Code)
		}
		if refuse.Message == "" {
			return fmt.Errorf("module %s mail kind %q has an empty refusal message", m.Name, k.Kind)
		}
		if err := m.validateMailTemplate(k.Kind, "refusal message", refuse.Message); err != nil {
			return err
		}
	}
	if k.PromptHint == "" {
		return nil
	}
	if strings.ContainsAny(k.PromptHint, "\r\n") {
		return fmt.Errorf("module %s mail kind %q has a prompt hint with a line break", m.Name, k.Kind)
	}
	return m.validateMailTemplate(k.Kind, "prompt hint", k.PromptHint)
}

// validateMailTemplate checks the length and the placeholders of a refusal
// message or a prompt hint.
func (m Manifest) validateMailTemplate(kind, what, text string) error {
	if len(text) > maxMailTemplateBytes {
		return fmt.Errorf("module %s mail kind %q has a %s over %d bytes", m.Name, kind, what, maxMailTemplateBytes)
	}
	for _, ph := range mailPlaceholderRE.FindAllString(text, -1) {
		if ph != "{letter.id}" && !mailDataPlaceholderRE.MatchString(ph) {
			return fmt.Errorf("module %s mail kind %q has unknown placeholder %s in its %s (want {letter.id} or {data.<name>})", m.Name, kind, ph, what)
		}
	}
	return nil
}

// validateV2AddressSchemes checks mail.address_schemes.
func (m Manifest) validateV2AddressSchemes() error {
	if len(m.Mail.AddressSchemes) > 0 && !m.HasPermission(modproto.PermMailAddresses) {
		return fmt.Errorf("module %s declares mail.address_schemes without permission %s", m.Name, modproto.PermMailAddresses)
	}
	seen := map[string]bool{}
	for _, scheme := range m.Mail.AddressSchemes {
		switch {
		case !addressSchemeRE.MatchString(scheme):
			return fmt.Errorf("module %s has invalid address scheme %q (want ^[a-z][a-z0-9-]*$)", m.Name, scheme)
		case seen[scheme]:
			return fmt.Errorf("module %s declares address scheme %q more than once", m.Name, scheme)
		case slices.Contains(CoreAddressSchemes, scheme):
			return fmt.Errorf("module %s may not declare address scheme %q: the core owns it", m.Name, scheme)
		}
		seen[scheme] = true
	}
	return nil
}

func (m Manifest) validateV2API() error {
	seen := map[string]bool{}
	for _, c := range m.API.Commands {
		if err := m.validateV2Command(c, seen); err != nil {
			return err
		}
	}
	serviceSeen := map[string]bool{}
	for _, s := range m.API.ServiceRoutes {
		if err := m.validateV2ServiceRoute(s, serviceSeen); err != nil {
			return err
		}
	}
	for _, g := range m.API.Groups {
		if g.Path == "" || g.Summary == "" {
			return fmt.Errorf("module %s has a command group without path or summary", m.Name)
		}
	}
	for _, r := range m.API.RawRoutes {
		if r.Method == "" || !underPrefix(r.Path, "/api/") {
			return fmt.Errorf("module %s has invalid raw route %s %q (want a method and a path under /api/)", m.Name, r.Method, r.Path)
		}
		if r.Stream && r.Method != http.MethodGet {
			return fmt.Errorf("module %s has stream raw route %s %q (a stream route must be GET)", m.Name, r.Method, r.Path)
		}
		if r.Stream && strings.HasSuffix(r.Path, "/") {
			return fmt.Errorf("module %s has stream raw route %q (a stream route path cannot end in /: the router redirects the path without it and repeats the query)", m.Name, r.Path)
		}
	}
	for _, r := range m.API.AgentRoutes {
		if r.Method == "" || !underPrefix(r.Path, "/tools/") {
			return fmt.Errorf("module %s has invalid agent route %s %q (want a method and a path under /tools/)", m.Name, r.Method, r.Path)
		}
		if !slices.Contains(m.Capabilities, r.Capability) {
			return fmt.Errorf("module %s agent route %q names capability %q that the module does not declare", m.Name, r.Path, r.Capability)
		}
	}
	return nil
}

func (m Manifest) validateV2Command(c modproto.Command, seen map[string]bool) error {
	if c.Path == "" {
		return fmt.Errorf("module %s has a command without path", m.Name)
	}
	if seen[c.Path] {
		return fmt.Errorf("module %s declares command %q more than once", m.Name, c.Path)
	}
	seen[c.Path] = true
	if c.Summary == "" {
		return fmt.Errorf("module %s command %q has no summary", m.Name, c.Path)
	}
	if c.HTTP == nil || c.HTTP.Method == "" || !underPrefix(c.HTTP.Path, "/api/") {
		return fmt.Errorf("module %s command %q needs an HTTP route under /api/", m.Name, c.Path)
	}
	if c.HTTP.MaxBodyBytes < 0 {
		return fmt.Errorf("module %s command %q has negative max_body_bytes %d", m.Name, c.Path, c.HTTP.MaxBodyBytes)
	}
	// Commands return either a named result or a list of named results.
	result := c.ResultSchema
	if result["type"] == "array" {
		result, _ = result["items"].(map[string]any)
	}
	if ref, _ := result["$ref"].(string); ref == "" {
		return fmt.Errorf("module %s command %q needs a result_schema with $ref", m.Name, c.Path)
	}
	for _, arg := range c.Args {
		if arg.Name == "" || !slices.Contains(knownArgTypes, arg.Type) {
			return fmt.Errorf("module %s command %q has argument %q of unknown type %q", m.Name, c.Path, arg.Name, arg.Type)
		}
	}
	return nil
}

func (m Manifest) validateV2ServiceRoute(s modproto.ServiceRoute, seen map[string]bool) error {
	if !modproto.ValidDottedName(s.Name) {
		return fmt.Errorf("module %s has invalid service route name %q (want <domain>.<name> in lower case)", m.Name, s.Name)
	}
	if seen[s.Name] {
		return fmt.Errorf("module %s declares service route %q more than once", m.Name, s.Name)
	}
	seen[s.Name] = true
	if s.Summary == "" {
		return fmt.Errorf("module %s service route %q has no summary", m.Name, s.Name)
	}
	if ref, _ := s.RequestSchema["$ref"].(string); ref == "" {
		return fmt.Errorf("module %s service route %q needs a request_schema with $ref", m.Name, s.Name)
	}
	if ref, _ := s.ResultSchema["$ref"].(string); ref == "" {
		return fmt.Errorf("module %s service route %q needs a result_schema with $ref", m.Name, s.Name)
	}
	return nil
}

func (m Manifest) validateV2Bins() error {
	for _, bin := range m.AgentBins {
		if !ValidName(bin.Name) {
			return fmt.Errorf("module %s has invalid agent bin name %q", m.Name, bin.Name)
		}
		if bin.Exec == "" || filepath.IsAbs(bin.Exec) {
			return fmt.Errorf("module %s agent bin %q exec must be a relative file name, got %q", m.Name, bin.Name, bin.Exec)
		}
		clean := filepath.Clean(bin.Exec)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("module %s agent bin %q exec escapes the module dir: %q", m.Name, bin.Name, bin.Exec)
		}
	}
	return nil
}

func (m Manifest) validateV2AgentData() error {
	for _, data := range m.AgentData {
		if data.Name == "" || data.OnRemove != "delete" {
			return fmt.Errorf("module %s agent_data %q needs on_remove \"delete\", got %q", m.Name, data.Name, data.OnRemove)
		}
	}
	return nil
}

// underPrefix reports whether path starts with prefix, is longer than it and
// has no dot segments.
func underPrefix(path, prefix string) bool {
	if !strings.HasPrefix(path, prefix) || len(path) == len(prefix) {
		return false
	}
	return !slices.Contains(strings.Split(path, "/"), "..")
}

// Keep historic declarations readable for inspection and repair. Check their
// previously ignored constraints before install and launch.
func checkProvider(consumer, name, required string, provider Manifest) error {
	if provider.Name != name || !ValidName(name) {
		return unmet("module %s requires module %s", consumer, name)
	}
	if required == "" || required == "*" {
		return nil
	}
	value, floor := strings.CutPrefix(required, ">=")
	want, ok := parseVersionTriple(value)
	if !ok {
		return unmet("module %s has invalid requires.modules constraint %q for %s", consumer, required, name)
	}
	have, known := parseVersionTriple(provider.Version)
	if !known || (have != want && (!floor || slices.Compare(have[:], want[:]) < 0)) {
		return unmet("module %s requires %s %s (installed %s)", consumer, name, required, provider.Version)
	}
	return nil
}

func eventPermission(p string) bool {
	return strings.HasPrefix(p, modproto.PermEventsPublishPrefix) || strings.HasPrefix(p, modproto.PermEventsSubscribePrefix)
}

// A module name never contains a dot. Compare the entire first component.
func eventOwner(typ string) string {
	suffix, ok := strings.CutPrefix(typ, "module.")
	owner, event, _ := strings.Cut(suffix, ".")
	if !ok || !ValidName(owner) || !modproto.ValidDottedName("event."+event) {
		return ""
	}
	return owner
}

func (m Manifest) validatePublicEvents() error {
	pubs, err := m.compilePublications()
	if err != nil {
		return err
	}
	for _, typ := range m.Events {
		if strings.HasPrefix(typ, "module.") && (eventOwner(typ) == "" || !m.HasPermission(modproto.PermEventsRead) || !m.HasPermission(modproto.PermEventsSubscribePrefix+typ)) {
			return fmt.Errorf("invalid or unauthorized subscription %q", typ)
		}
	}
	for _, p := range m.Permissions {
		if typ, ok := strings.CutPrefix(p, modproto.PermEventsPublishPrefix); ok && pubs[typ].schema == nil {
			return fmt.Errorf("undeclared publication %q", typ)
		}
		if typ, ok := strings.CutPrefix(p, modproto.PermEventsSubscribePrefix); ok && (eventOwner(typ) == "" || !slices.Contains(m.Events, typ)) {
			return fmt.Errorf("invalid subscription %q", typ)
		}
	}
	return nil
}

type publication struct {
	version int
	schema  *jsonschema.Schema
}

func (m Manifest) compilePublications() (map[string]publication, error) {
	if len(m.Publishes) == 0 {
		return nil, nil
	}
	pubs := make(map[string]publication)
	for _, decl := range m.Publishes {
		if eventOwner(decl.Type) != m.Name || decl.Version <= 0 || decl.Schema["type"] != "object" || pubs[decl.Type].schema != nil || !m.HasPermission(modproto.PermEventsPublishPrefix+decl.Type) {
			return nil, fmt.Errorf("invalid event declaration %q", decl.Type)
		}
		c := jsonschema.NewCompiler()
		c.UseLoader(jsonschema.SchemeURLLoader{})
		const uri = "urn:tariboy:event"
		if err := c.AddResource(uri, decl.Schema); err != nil {
			return nil, err
		}
		schema, err := c.Compile(uri)
		if err != nil {
			return nil, fmt.Errorf("event %q schema: %w", decl.Type, err)
		}
		pubs[decl.Type] = publication{decl.Version, schema}
	}
	return pubs, nil
}

// Publication returns the approved contract for the authenticated issuer.
func (id Identity) Publication(typ string) (int, *jsonschema.Schema) {
	if !id.Approved(modproto.PermEventsPublishPrefix+typ) || eventOwner(typ) != id.Name {
		return 0, nil
	}
	pub := id.publications[typ]
	return pub.version, pub.schema
}
