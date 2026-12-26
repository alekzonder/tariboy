package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

type threadPreferences struct {
	path        string
	failed      bool
	pending     map[threadPreferenceField]string
	LastHarness string                     `json:"lastHarness,omitempty"`
	Harnesses   map[string]harnessDefaults `json:"harnesses"`
}

type threadPreferenceField struct {
	harness string
	field   string
}

type harnessDefaults struct {
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

const maxThreadPreferencesBytes = 1 << 20

func loadThreadPreferences(ctx context.Context, c config.Config) (threadPreferences, error) {
	prefs := threadPreferences{Harnesses: make(map[string]harnessDefaults)}
	if c.Context == "" {
		c.Context = "local"
	}
	cl, err := remote.Connection(ctx, c)
	if err != nil {
		return prefs, errors.New("could not verify the thread preferences profile")
	}
	identity, err := api.NewClient(cl).Daemon.Identity(ctx, api.DaemonIdentityParams{})
	if err != nil {
		return prefs, errors.New("could not verify the thread preferences profile")
	}
	if strings.TrimSpace(identity.InstallationId) == "" || strings.TrimSpace(identity.PrincipalId) == "" {
		return prefs, nil
	}

	dir, err := os.UserConfigDir()
	if err != nil {
		return prefs, errors.New("could not locate the thread preferences directory")
	}
	target := cl.RPCURL()
	if target == "http://local/rpc" {
		target = c.BaseDir
	}
	scope, _ := json.Marshal([4]string{c.Context, target, identity.InstallationId, identity.PrincipalId})
	prefs.path = filepath.Join(dir, "tariboy-next", "tui", fmt.Sprintf("%x.json", sha256.Sum256(scope)))
	err = prefs.read()
	return prefs, err
}

func (prefs *threadPreferences) read() error {
	errRead := errors.New("could not read thread preferences")
	dir, err := os.Lstat(filepath.Dir(prefs.path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 || dir.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errRead
	}

	f, err := os.OpenFile(prefs.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errRead
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errRead
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return errRead
	}

	data, err := io.ReadAll(io.LimitReader(f, maxThreadPreferencesBytes+1))
	if err != nil {
		return errRead
	}
	var saved threadPreferences
	if len(data) <= maxThreadPreferencesBytes && json.Unmarshal(data, &saved) == nil {
		prefs.LastHarness = saved.LastHarness
		if saved.Harnesses != nil {
			prefs.Harnesses = saved.Harnesses
		}
	}
	return nil
}

func (prefs *threadPreferences) accept(harness, field, value string) error {
	return prefs.storeChoice(harness, field, value, harness)
}

func (prefs *threadPreferences) storeChoice(harness, field, value, lastHarness string) error {
	if field != "harness" && !prefs.setField(harness, field, value) {
		return nil
	}
	prefs.LastHarness = lastHarness
	if prefs.path == "" {
		return nil
	}
	key := threadPreferenceField{harness, field}
	if field != "harness" {
		if prefs.pending == nil {
			prefs.pending = make(map[threadPreferenceField]string)
		}
		prefs.pending[key] = value
	}
	if err := prefs.savePending(key); err != nil {
		// A later edit must not replay a failed grant over another client's clear.
		if field == "permission_mode" && value == "full-access" {
			delete(prefs.pending, key)
		}
		return errors.New("could not save thread preferences")
	}
	prefs.pending = nil
	return nil
}

func (prefs *threadPreferences) setField(harness, field, value string) bool {
	choice := prefs.Harnesses[harness]
	switch field {
	case "model":
		choice.Model = value
	case "effort":
		choice.Effort = value
	case "permission_mode":
		choice.PermissionMode = value
	default:
		return false
	}
	if choice == (harnessDefaults{}) {
		delete(prefs.Harnesses, harness)
	} else {
		if prefs.Harnesses == nil {
			prefs.Harnesses = make(map[string]harnessDefaults)
		}
		prefs.Harnesses[harness] = choice
	}
	return true
}

func (prefs *threadPreferences) savePending(current threadPreferenceField) error {
	dir := filepath.Dir(prefs.path)
	if err := config.PrivateDir(dir); err != nil {
		return err
	}
	lock, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Lock the directory because replacing the JSON file changes its inode.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	saved := threadPreferences{path: prefs.path, Harnesses: make(map[string]harnessDefaults)}
	if err := saved.read(); err != nil {
		return err
	}
	for key, value := range prefs.pending {
		if key != current && key.field == "permission_mode" && saved.Harnesses[key.harness].PermissionMode != "full-access" {
			continue
		}
		saved.setField(key.harness, key.field, value)
	}
	saved.LastHarness = prefs.LastHarness
	return saved.write()
}

func (prefs *threadPreferences) write() error {
	data, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	if len(data) > maxThreadPreferencesBytes {
		return errors.New("thread preferences exceed the file size limit")
	}
	f, err := os.CreateTemp(filepath.Dir(prefs.path), ".preferences-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), prefs.path)
}

// A form owns its pending edits and checks. Only the verified preferences
// survive the page, or the connection's memory when persistence fails.
type threadChoices struct {
	defaults                    map[string]string
	previousProfile             string
	prefs                       *threadPreferences
	early                       []threadEdit
	writes                      *threadWrites
	check                       *threadCheck
	switched, required, loading bool
}

type threadEdit struct {
	harness, key, value string
	order               int
}

// Keep acceptance order across forms, independent of the order of RPC replies.
type threadWrites struct {
	next    int
	latest  map[[3]string]threadEdit
	warning string
}

type threadQuery struct{ name, mode, cwd, model string }
type threadCheck struct {
	query              threadQuery
	pending, installed bool
	policies           []string
	requiredModel      bool
	effort             harnesskit.Field
}

func (m *workspace) restoreThreadChoices(p *page, defaults map[string]string) tea.Cmd {
	c := p.form.thread
	if c == nil {
		c = &threadChoices{defaults: defaults}
		p.form.thread = c
	}
	c.writes = &m.threadWrites
	if m.disconnected {
		return nil
	}
	c.loading = true
	ctx, cfg, epoch := m.ctx, m.config, m.threadEpoch
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		prefs, err := loadThreadPreferences(ctx, cfg)
		return apply(func() tea.Cmd {
			if epoch != m.threadEpoch || p.form.thread != c {
				return nil
			}
			c.prefs = &prefs
			if c.previousProfile != "" {
				if c.previousProfile != prefs.path {
					c.defaults = nil
				} else {
					c.restorePrefill(p.form)
				}
			}
			if err != nil && m.top() == p {
				m.notice = err.Error()
			}
			if last := m.threadMemory; last != nil && last.path == prefs.path && (prefs.path == "" || err != nil || last.failed) {
				c.prefs = last
			}
			c.flush("")
			c.loading = false
			if slices.Contains(m.pages, p) || len(m.pages) == 0 {
				m.threadMemory = c.prefs
			}
			if len(c.early) > 0 {
				return m.checkThreadChoices(p)
			}
			return nil
		})
	}
}

var threadChoiceKeys = []string{"harness", "model", "effort", "permission_mode"}

func (c *threadChoices) restorePrefill(f *commandForm) {
	for _, key := range threadChoiceKeys {
		v, set := c.defaults[key]
		if _, edited := f.values[key]; set && !edited {
			f.values[key], f.opened[key] = v, v
		}
	}
}

func (m *workspace) disconnectThreadChoices() {
	if m.disconnected {
		return
	}
	m.disconnected = true
	m.threadEpoch++
	m.threadMemory = nil
	m.threadWrites = threadWrites{}
	for _, p := range m.pages {
		f := p.form
		if f == nil || f.thread == nil {
			continue
		}
		next := &threadChoices{writes: &m.threadWrites}
		if f.thread.prefs != nil && f.thread.prefs.path != "" {
			next.previousProfile = f.thread.prefs.path
			next.defaults = f.thread.defaults
		}
		for _, key := range threadChoiceKeys {
			delete(f.values, key)
			delete(f.opened, key)
		}
		f.thread = next
		f.installed = nil
		if !f.editing || fieldGroup(f.def.Fields[p.cursor].Key) == "Model" {
			f.load(p)
		}
	}
}

func (c *threadChoices) flush(discovered string) {
	edits := c.early
	c.early = nil
	for _, edit := range edits {
		if edit.harness == "" {
			edit.harness = discovered
		}
		c.accept(edit)
	}
}

func (c *threadChoices) accept(edit threadEdit) {
	if c.prefs == nil || edit.harness == "" {
		c.early = append(c.early, edit)
		return
	}
	if c.writes.latest == nil {
		c.writes.latest = make(map[[3]string]threadEdit)
	}
	latest := c.writes.latest
	field := [3]string{c.prefs.path, edit.harness, edit.key}
	if edit.order < latest[field].order {
		return
	}
	latest[field] = threadEdit{order: edit.order}
	// An older edit to a different field may still be saved without
	// replacing the newer harness selection.
	selection := [3]string{c.prefs.path}
	if edit.order > latest[selection].order {
		latest[selection] = threadEdit{order: edit.order, harness: edit.harness}
	}
	if err := c.prefs.storeChoice(edit.harness, edit.key, edit.value, latest[selection].harness); err != nil {
		c.prefs.failed = true
		c.writes.warning = err.Error()
	}
}

func (f *commandForm) rememberThreadChoice(key, value string) {
	c := f.thread
	if c == nil {
		return
	}
	name := f.values["harness"]
	switch key {
	case "permission_mode":
		c.required = false
	case "model", "effort", "harness":
	default:
		return
	}
	c.writes.next++
	c.accept(threadEdit{name, key, value, c.writes.next})
}

func (f *commandForm) threadQuery() threadQuery {
	q := threadQuery{f.values["harness"], f.mode(), f.values["cwd"], f.values["model"]}
	prefs := f.thread.prefs
	if _, set := f.values["harness"]; !set {
		q.name = prefs.LastHarness
	}
	if _, set := f.values["model"]; !set {
		q.model = prefs.Harnesses[q.name].Model
	}
	return q
}

func (m *workspace) checkThreadChoices(p *page) tea.Cmd {
	if m.threadWrites.warning != "" {
		m.notice, m.threadWrites.warning = m.threadWrites.warning, ""
	}
	if p == nil || p.form == nil || p.form.thread == nil || m.disconnected {
		return nil
	}
	f := p.form
	c := f.thread
	if c.loading {
		return nil
	}
	if c.prefs == nil {
		return m.restoreThreadChoices(p, c.defaults)
	}
	q := f.threadQuery()
	if c.check != nil && c.check.query == q {
		return nil
	}
	if _, err := f.harnessCatalog(q.name, q.mode); q.name == "" || err != nil {
		c.check = &threadCheck{query: q}
		return nil
	}
	check := &threadCheck{query: q, pending: true}
	c.check = check
	ctx, cfg, epoch := m.ctx, m.config, m.threadEpoch
	return func() tea.Msg {
		caps := q.inspect(ctx, cfg)
		return apply(func() tea.Cmd {
			if m.threadEpoch != epoch || f.thread != c || c.check != check || f.threadQuery() != q {
				return nil
			}
			if _, selected := f.values["harness"]; !selected && caps.Installed {
				c.flush(q.name)
			}
			if !slices.Contains(m.pages, p) {
				return nil
			}
			check.pending = false
			check.setFields(caps)
			f.applyThreadChoices(p)
			return nil
		})
	}
}

func (q threadQuery) inspect(ctx context.Context, cfg config.Config) api.CoreHarnessInspectResult {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	conn, err := remote.Connection(ctx, cfg)
	if err != nil {
		return api.CoreHarnessInspectResult{}
	}
	cl := api.NewClient(conn).Core.Harness
	if q.mode == "session" {
		list, err := cl.List(ctx, api.CoreHarnessListParams{})
		if err != nil || !slices.ContainsFunc(list, func(c api.SchemaCoreHarnessCapabilities) bool { return c.Harness == q.name && c.Installed }) {
			return api.CoreHarnessInspectResult{}
		}
	}
	cwd, err := filepath.Abs(q.cwd)
	if err != nil {
		return api.CoreHarnessInspectResult{}
	}
	caps, err := cl.Inspect(ctx, api.CoreHarnessInspectParams{Name: q.name, Mode: &q.mode, Cwd: &cwd, Model: &q.model})
	if err != nil || caps.Harness != q.name || caps.Mode != q.mode {
		return api.CoreHarnessInspectResult{}
	}
	return caps
}

func (f *commandForm) applyThreadChoices(p *page) {
	c := f.thread
	check := c.check
	q := check.query
	if !check.installed {
		return
	}
	saved := c.prefs.Harnesses[q.name]
	caps, _ := f.harnessCatalog(q.name, q.mode)
	for key, value := range map[string]string{"harness": q.name, "model": saved.Model, "effort": saved.Effort, "permission_mode": saved.PermissionMode} {
		if _, set := f.values[key]; set || caps.Fields[key].Support == harnesskit.Unsupported {
			continue
		}
		f.values[key] = value
		if !c.switched {
			f.opened[key] = value
		}
	}
	check.policies = slices.DeleteFunc(check.policies, func(v string) bool { return !slices.Contains(caps.Fields["permission_mode"].Values, v) })
	policy := f.values["permission_mode"]
	if policy != "" && !slices.Contains(check.policies, policy) {
		f.values["permission_mode"] = ""
		c.required = true
		if f.opened["permission_mode"] == policy {
			f.opened["permission_mode"] = ""
		}
	}
	if !f.editing {
		f.load(p)
	}
}

func (c *threadCheck) setFields(caps api.CoreHarnessInspectResult) {
	c.installed = caps.Installed
	c.policies = caps.Fields["permission_mode"].Values
	c.requiredModel = caps.RequiresProxyModel && caps.Fields["model"].Default == ""
	field := caps.Fields["effort"]
	c.effort = harnesskit.Field{Support: harnesskit.Support(field.Support), Default: field.Default, Values: field.Values}
}

func (c threadCheck) problem(effort string) (string, string) {
	if c.requiredModel {
		return "model", "Choose a model with F7 or set a native default"
	}
	f := c.effort
	if effort != "" && (f.Support == harnesskit.Unsupported || f.Support == harnesskit.Supported && len(f.Values) > 0 && effort != f.Default && !slices.Contains(f.Values, effort)) {
		return "effort", "Choose a supported effort with F7 or clear it for the native default"
	}
	return "", ""
}

func (f *commandForm) validThreadChoices(p *page) bool {
	c := f.thread
	check := c.check
	if check == nil || check.pending || check.query != f.threadQuery() {
		f.problem = "Checking thread settings…"
		return false
	}
	if !check.installed {
		f.focusField(p, "harness")
		f.problem = "Choose an installed harness for " + check.query.mode
		return false
	}
	if field, problem := check.problem(f.values["effort"]); problem != "" {
		f.focusField(p, field)
		f.problem = problem
		return false
	}
	if c.required {
		f.focusField(p, "permission_mode")
		f.problem = "Choose a supported permission mode"
		return false
	}
	return true
}
