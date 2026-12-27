package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/alekzonder/tariboy/next/core/internal/library"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/doug-martin/goqu/v9"
	"github.com/google/uuid"
)

type EnvironmentChange struct {
	Expected    []ResourceRef `json:"expected,omitempty"`
	Revision    string        `json:"revision,omitempty"`
	Add         []ResourceRef `json:"add,omitempty"`
	Remove      []ResourceRef `json:"remove,omitempty"`
	ApprovedMCP []ResourceRef `json:"approved_mcp,omitempty"`
}

type ThreadEnvironment struct {
	Revision  string         `json:"revision"`
	Included  []LibraryEntry `json:"included"`
	Native    []LibraryEntry `json:"native"`
	Added     []LibraryEntry `json:"added"`
	Lifetime  string         `json:"lifetime"`
	State     string         `json:"state"`
	CanReload bool           `json:"can_reload"`
}

func readResources(ctx context.Context, db storage.Reader, id, run string) (ThreadEnvironment, error) {
	var e ThreadEnvironment
	var raw []byte
	err := storage.Scan(ctx, db, goqu.From("thread_resources").Select("resources").Where(goqu.Ex{"thread_id": id, "run_id": run}), &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return e, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &e)
	}
	return e, err
}

func writeResources(ctx context.Context, tx *sql.Tx, id, run string, e ThreadEnvironment) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	q := goqu.NewTx("sqlite3", tx).Insert("thread_resources").Prepared(true).
		Rows(goqu.Record{"thread_id": id, "run_id": run, "revision": e.Revision, "resources": raw})
	if run == "" {
		q = q.OnConflict(goqu.DoUpdate("thread_id,run_id", goqu.Record{"revision": e.Revision, "resources": raw}))
	}
	_, err = q.Executor().ExecContext(ctx)
	return err
}

// A reservation survives a daemon restart. Publish it only after the
// process starts, the session is ready or agent delivery is confirmed.
func activateResources(ctx context.Context, tx *sql.Tx, id, run string) error {
	e, err := readResources(ctx, tx, id, run)
	if err != nil || e.Revision == "" {
		return err
	}
	return writeResources(ctx, tx, id, "", e)
}

func (s *Threads) processStarted(t Thread) bool {
	if t.RunID == "" || !t.process() {
		return false
	}
	dir := s.processSpec(t).IterationDir
	data, err := os.ReadFile(filepath.Join(dir, "process.started"))
	return err == nil && string(data) == t.RunID
}

func (c *EnvironmentChange) guardOnly() bool {
	return c != nil && len(c.Expected) > 0 && len(c.Add) == 0 && len(c.Remove) == 0
}

func (e ThreadEnvironment) checkExpected(change *EnvironmentChange) error {
	if change == nil {
		return nil
	}
	for _, ref := range change.Expected {
		match := func(item LibraryEntry) bool { return item.Ref == ref }
		if slices.Contains(change.Remove, ref) || (!slices.ContainsFunc(e.Added, match) && !slices.ContainsFunc(e.Included, match) && !slices.ContainsFunc(e.Native, match)) {
			return errors.New("selected resource is no longer connected")
		}
	}
	return nil
}

// Live sessions keep their launch composition, but native files can disappear in place.
func (s *Threads) checkLiveResources(ctx context.Context, t Thread, change *EnvironmentChange) error {
	e, err := readResources(ctx, s.r.store.DB, t.ID, t.RunID)
	if err != nil {
		return err
	}
	if err := e.checkExpected(change); err != nil {
		return err
	}
	if !slices.ContainsFunc(e.Native, func(n LibraryEntry) bool { return slices.Contains(change.Expected, n.Ref) }) {
		return nil
	}
	e.Native, err = s.r.Library.catalog.Native(ctx, LibraryQuery{CWD: t.CWD, Harness: t.Harness, Kind: "skill"})
	if err != nil {
		return err
	}
	return e.checkExpected(change)
}

func (s *Threads) checkChange(ctx context.Context, t Thread, p *ThreadSend) error {
	if t.ArchivedAt != "" {
		return errArchived
	}
	if p.Environment == nil {
		return nil
	}
	if t.RunID != "" && p.Environment.guardOnly() {
		err := s.checkLiveResources(ctx, t, p.Environment)
		p.Environment = nil
		return err
	}
	if t.Agent != "" {
		return errNextManual
	}
	if p.RunID != "" || p.RequestID != "" {
		return harnesskit.ErrBusy
	}
	return nil
}

func (s *Threads) environment(ctx context.Context, t Thread, e *ThreadEnvironment) (harnesskit.SkillBridgeRequest, error) {
	var req harnesskit.SkillBridgeRequest
	e.Included = nil
	if t.Digest != "" {
		img, err := s.r.Images.store.Prepare(t.Digest)
		if err != nil {
			return req, err
		}
		req = imageResources(img.Name, img)
		for _, d := range img.Descriptors {
			d.Description = library.PublicDescription(d.Description)
			e.Included = append(e.Included, LibraryEntry{Ref: ResourceRef{SourceID: "images", Path: d.ArchiveRoot, Kind: "skill", Revision: img.Digest}, Name: d.Name, Description: d.Description, Status: "included"})
		}
		for _, m := range img.Servers {
			if harnesskit.SensitiveText(m.Command) {
				m.Command = "[redacted]"
			}
			e.Included = append(e.Included, LibraryEntry{Ref: ResourceRef{SourceID: "images", Path: m.ArchiveRoot, Kind: "mcp", Revision: img.Digest}, Name: m.Name, Command: m.Command, Status: "included"})
		}
	}
	var err error
	e.Native, err = s.r.Library.catalog.Native(ctx, LibraryQuery{CWD: t.CWD, Harness: t.Harness, Kind: "skill"})
	return req, err
}

func (s *Threads) Environment(ctx context.Context, id string) (ThreadEnvironment, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return ThreadEnvironment{}, err
	}
	run, lifetime := "", "thread"
	state := resourceState(t)
	if s.processStarted(t) || t.Agent == "" && !t.process() && (t.Status == "ready" || t.Status == "generating") {
		run = t.RunID
	}
	if t.Agent != "" {
		it, err := s.r.Iterations.Get(ctx, t.IterationID)
		if err != nil {
			return ThreadEnvironment{}, err
		}
		if it.Delivery == "accepted" {
			run = t.RunID
		}
		lifetime = it.SessionPolicy
		a, err := s.r.Agents.Get(ctx, t.Agent)
		if err != nil {
			return ThreadEnvironment{}, err
		}
		if lifetime == "fresh" || a.CurrentThreadID != t.ID || a.SessionPolicy != "persistent" {
			state = "next_manual"
		}
	}
	e, err := readResources(ctx, s.r.store.DB, id, run)
	if err != nil {
		return ThreadEnvironment{}, err
	}
	if run == "" {
		if _, err := s.environment(ctx, t, &e); err != nil {
			return ThreadEnvironment{}, err
		}
	}
	e.State, e.Lifetime, e.CanReload = state, lifetime, reloadable(t)
	return e, nil
}

func reloadable(t Thread) bool {
	return t.Agent == "" && !t.process() && t.RunID != "" && t.SessionID != "" && t.Status == "ready" && t.RequestID == "" && len(t.Permissions) == 0 && t.Resume == harnesskit.Supported
}

func resourceState(t Thread) string {
	switch {
	case t.Agent != "" && t.RunID != "":
		return "next_manual"
	case t.RunID != "" && (t.process() || t.Status != "ready" || t.RequestID != "" || len(t.Permissions) > 0):
		return "wait"
	case t.Status == "lost" || t.Agent == "" && (t.RunID != "" && !reloadable(t) || t.SessionID != "" && t.Resume != harnesskit.Supported):
		return "resume_required"
	default:
		return "ready"
	}
}

func (s *Threads) Configure(ctx context.Context, id string, change EnvironmentChange) (ThreadEnvironment, error) {
	var out ThreadEnvironment
	if change.guardOnly() {
		return out, harnesskit.ErrInvalid
	}
	err := s.change(ctx, id, func(ctx context.Context, t *Thread) error {
		out.Lifetime = "thread"
		if t.Agent != "" {
			s.r.mu.Lock()
			defer s.r.mu.Unlock()
			current, err := s.store.Get(ctx, id)
			if err != nil {
				return err
			}
			t.Metadata = current
			a, err := s.r.Agents.Get(ctx, t.Agent)
			if err != nil {
				return err
			}
			if a.SessionPolicy != "persistent" || a.CurrentThreadID != t.ID || a.Digest != t.Digest || s.r.agentCWD(a) != t.CWD || t.RunID != "" {
				return errNextManual
			}
			if err := sessionError(a); err != nil {
				return err
			}
			out.Lifetime = a.SessionPolicy
		}
		if t.ArchivedAt != "" {
			return errArchived
		}
		plan, err := s.prepareChange(ctx, t, &change)
		if err != nil {
			return err
		}
		plan.env.Lifetime, plan.env.State = out.Lifetime, "ready"
		out = plan.env
		return s.saveWithResources(ctx, t, plan)
	})
	return out, err
}

var errNextManual = errors.New("apply the environment on the next manual launch")

func (s *Threads) prepareChange(ctx context.Context, t *Thread, change *EnvironmentChange) (*resourcePlan, error) {
	if t.RunID != "" {
		if err := s.snapshot(ctx, t); err != nil {
			return nil, err
		}
	}
	switch resourceState(*t) {
	case "wait":
		return nil, fmt.Errorf("wait for the current request or permissions before changing resources: %w", harnesskit.ErrBusy)
	case "resume_required":
		return nil, fmt.Errorf("changing resources requires confirmed resume support: %w", harnesskit.ErrUnsupported)
	case "next_manual":
		return nil, errNextManual
	}
	plan, err := s.planResources(ctx, s.r.store.DB, *t, change)
	if err != nil {
		return nil, err
	}
	if t.RunID != "" {
		if _, err := s.target(*t).Call(ctx, shim.SessionRequest{Method: "unload"}); err != nil {
			return nil, plan.rollback(err)
		}
		if err := s.waitStopped(ctx, t); err != nil {
			return nil, plan.rollback(err)
		}
		if t.Status != "unloaded" || t.Resume != harnesskit.Supported {
			return nil, plan.rollback(harnesskit.ErrSessionLost)
		}
	}
	return plan, nil
}

type resourcePlan struct {
	env     ThreadEnvironment
	image   harnesskit.SkillBridgeRequest
	discard func() error
}

func (p *resourcePlan) rollback(err error) error {
	if err == nil || p == nil || p.discard == nil {
		return err
	}
	return errors.Join(err, p.discard())
}

func (s *Threads) resourceRoot(t Thread) string {
	base := s.r.opts.BaseDir
	if t.Agent != "" {
		base = s.r.agentDir(t.Agent)
	}
	return filepath.Join(base, "thread-resources", t.ID)
}

func (s *Threads) makeResourceDir(t Thread, revision string) error {
	base, err := os.OpenRoot(s.r.opts.BaseDir)
	if err != nil {
		return err
	}
	defer base.Close()
	dir := s.resourceRoot(t)
	rel, err := filepath.Rel(base.Name(), dir)
	if err != nil {
		return err
	}
	if err := base.MkdirAll(rel, 0700); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return errors.New("invalid thread resource directory")
	}
	return base.Mkdir(filepath.Join(rel, revision), 0700)
}

func (s *Threads) removeResources(t Thread, revision string) error {
	base, err := os.OpenRoot(s.r.opts.BaseDir)
	if err != nil {
		return err
	}
	defer base.Close()
	rel, err := filepath.Rel(base.Name(), s.resourceRoot(t))
	if err != nil {
		return err
	}
	return base.RemoveAll(filepath.Join(rel, revision))
}

func resourceDir(root string, e LibraryEntry) string {
	if e.Ref.Kind == "skill" {
		return filepath.Join(root, "skills", e.Name)
	}
	return filepath.Join(root, "mcp", e.Name)
}

func (s *Threads) pinnedTree(ctx context.Context, id string, entry LibraryEntry) (library.Tree, error) {
	m, err := s.store.Get(ctx, id)
	if err != nil {
		return library.Tree{}, err
	}
	run := ""
	if s.processStarted(Thread{Metadata: m}) {
		run = m.RunID
	}
	e, err := readResources(ctx, s.r.store.DB, id, run)
	if err != nil {
		return library.Tree{}, err
	}
	if !slices.Contains(e.Added, entry) {
		return library.Tree{}, errors.New("resource is not pinned to this thread")
	}
	return library.Pinned(ctx, resourceDir(filepath.Join(s.resourceRoot(Thread{Metadata: m}), e.Revision), entry), entry)
}

func (s *Threads) planResources(ctx context.Context, db storage.Reader, t Thread, change *EnvironmentChange) (*resourcePlan, error) {
	e, err := readResources(ctx, db, t.ID, "")
	if err != nil {
		return nil, err
	}
	if change != nil && !change.guardOnly() && change.Revision != e.Revision {
		return nil, errors.New("thread environment revision changed")
	}
	req, err := s.environment(ctx, t, &e)
	if err != nil {
		return nil, err
	}
	if err := e.checkExpected(change); err != nil {
		return nil, err
	}
	if change.guardOnly() {
		change = nil
	}
	for _, item := range e.Included {
		if item.Ref.Kind == "skill" && slices.ContainsFunc(e.Native, func(n LibraryEntry) bool { return n.Name == item.Name }) {
			return nil, errors.New("image skill conflicts with a native skill")
		}
	}
	previous := filepath.Join(s.resourceRoot(t), e.Revision)
	if change != nil {
		e.Revision = uuid.NewString()
		for _, ref := range change.Remove {
			i := slices.IndexFunc(e.Added, func(item LibraryEntry) bool { return item.Ref == ref })
			if i < 0 {
				return nil, errors.New("only pinned additions may be removed")
			}
			e.Added = slices.Delete(e.Added, i, i+1)
		}
	}
	root := filepath.Join(s.resourceRoot(t), e.Revision)
	if change != nil {
		if err := s.makeResourceDir(t, e.Revision); err != nil {
			return nil, err
		}
	}
	p := &resourcePlan{env: e, image: req}
	if change != nil {
		p.discard = func() error {
			// A failed commit can have an uncertain outcome. Remove only unowned copies.
			var revision string
			err := storage.Scan(context.WithoutCancel(ctx), s.r.store.DB, goqu.From("thread_resources").Select("revision").Where(goqu.Ex{"thread_id": t.ID, "revision": e.Revision}), &revision)
			if errors.Is(err, sql.ErrNoRows) {
				return s.removeResources(t, e.Revision)
			}
			return err
		}
	}
	err = s.collectResources(ctx, p, t, root, previous, change)
	if err == nil {
		if b, _ := json.Marshal(p.env); len(b) > 900<<10 {
			err = rpckit.ErrTooLarge
		}
	}
	if err == nil && !rpckit.Authorized(ctx) {
		err = harnesskit.ErrRejected
	}
	if err != nil {
		if change != nil {
			err = errors.Join(err, s.removeResources(t, e.Revision))
		}
		return nil, err
	}

	return p, nil
}

func (s *Threads) collectResources(ctx context.Context, p *resourcePlan, t Thread, root, previous string, change *EnvironmentChange) error {
	size := map[string]int64{}
	checkSize := func(tree library.Tree) error {
		k := tree.Entry.Ref.Kind
		for _, f := range tree.Files {
			size[k] += f.Size
		}
		if size[k] > skill.MaxImageSkillBytes {
			return errors.New("thread resources exceed size limit")
		}
		return nil
	}
	for _, e := range p.env.Added {
		tree, err := library.Pinned(ctx, resourceDir(previous, e), e)
		if err != nil {
			return err
		}
		if err := checkSize(tree); err != nil {
			return err
		}
		if err := p.include(root, tree, change != nil); err != nil {
			return err
		}
	}
	if change != nil {
		for _, ref := range change.Add {
			if slices.ContainsFunc(p.env.Added, func(e LibraryEntry) bool { return e.Ref == ref }) {
				continue
			}
			if ref.Kind != "skill" && ref.Kind != "mcp" {
				return harnesskit.ErrInvalid
			}
			if ref.Kind == "mcp" && !slices.Contains(change.ApprovedMCP, ref) {
				return errors.New("approve this MCP revision before connecting")
			}
			tree, err := s.r.Library.catalog.Resolve(ctx, ref, LibraryQuery{CWD: t.CWD})
			if err != nil {
				return err
			}
			if err := checkSize(tree); err != nil {
				return err
			}
			if err := p.include(root, tree, true); err != nil {
				return err
			}
			p.env.Added = append(p.env.Added, tree.Entry)
		}
	}
	if size["mcp"] != 0 {
		for _, e := range p.env.Included {
			if e.Ref.Kind != "mcp" {
				continue
			}
			_, n, err := skill.ReadTree(filepath.Join(filepath.Dir(p.image.ImageSkillsDir), e.Ref.Path), nil)
			size["mcp"] += n
			if err != nil || size["mcp"] > skill.MaxImageSkillBytes {
				return errors.New("cannot verify combined MCP servers")
			}
		}
	}
	if err := p.mergeSkills(root, change != nil, size["skill"]); err != nil {
		return err
	}
	cfg := native(t.Config, t.SessionID)
	cfg.Env = s.r.opts.Environment
	return cfg.ValidateResources(p.image)
}

func (p *resourcePlan) include(root string, tree library.Tree, write bool) error {
	e := tree.Entry
	if slices.ContainsFunc(p.env.Native, func(n LibraryEntry) bool { return n.Name == e.Name && n.Ref.Kind == e.Ref.Kind }) {
		return errors.New("resource conflicts with a native skill")
	}
	dir := resourceDir(root, e)
	switch e.Ref.Kind {
	case "skill":
		if len(p.image.Skills) >= skill.MaxSkills || slices.ContainsFunc(p.image.Skills, func(d harnesskit.SkillDescriptor) bool { return d.Name == e.Name }) {
			return errors.New("duplicate or excessive skills")
		}
		p.image.Skills = append(p.image.Skills, harnesskit.SkillDescriptor{Name: e.Name, Description: e.Description, TreeSHA256: e.Ref.Revision})
		p.image.RequiredSkills = append(p.image.RequiredSkills, e.Name)
	case "mcp":
		if len(p.image.MCP) >= tfile.MaxMCPServers || slices.ContainsFunc(p.image.MCP, func(m harnesskit.MCPServer) bool { return m.Name == e.Name }) {
			return errors.New("duplicate or excessive MCP servers")
		}
		p.image.MCP = append(p.image.MCP, harnesskit.MCPServer{Name: e.Name, Command: filepath.Join(dir, e.Command), Args: tree.MCP.Args})
		if raw, _ := json.Marshal(p.image.MCP); len(raw) > 16<<10 {
			return errors.New("MCP configuration exceeds 16 KiB")
		}
	default:
		return harnesskit.ErrInvalid
	}
	if write {
		return library.Pin(root, dir, tree.Files)
	}
	return nil
}

func (p *resourcePlan) mergeSkills(root string, write bool, total int64) error {
	req := &p.image
	if len(req.RequiredSkills) == 0 {
		return nil
	}
	merged := filepath.Join(root, "skills")
	for _, d := range req.Skills[:len(req.Skills)-len(req.RequiredSkills)] {
		dir := filepath.Join(merged, d.Name)
		src := dir
		if write {
			src = filepath.Join(req.ImageSkillsDir, d.Name)
		}
		files, size, err := skill.ReadTree(src, nil)
		if err != nil {
			return err
		}
		total += size
		hash, err := skill.TreeHash(files)
		if err != nil || hash != d.TreeSHA256 || total > skill.MaxImageSkillBytes {
			return errors.New("cannot verify combined skills")
		}
		if write {
			if err := library.Pin(root, dir, files); err != nil {
				return err
			}
		}
	}
	entries, err := os.ReadDir(merged)
	if err != nil || len(entries) != len(req.Skills) {
		return errors.New("unexpected files in pinned skill directory")
	}
	req.ImageSkillsDir = merged
	if req.ImageDigest == "" {
		req.ImageDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(p.env.Revision)))
		req.ImageName = "thread"
	}
	return nil
}
