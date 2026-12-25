package aiproxy

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"time"

	"github.com/doug-martin/goqu/v9"
	"golang.org/x/sys/unix"
)

const transcript = "proxy-transcript.jsonl"
const archive = transcript + ".gz"

var errAudit = errors.New("proxy transcript unavailable or unsafe")

const gap = "incomplete or damaged proxy transcript"

type Page struct {
	Calls   []Call `json:"calls"`
	Next    int64  `json:"next"`
	More    bool   `json:"more"`
	Warning string `json:"warning,omitempty"`
}

type Call struct {
	ID                  int64     `json:"id"`
	Owner               Owner     `json:"owner"`
	Started             time.Time `json:"started"`
	DurationMS          int64     `json:"duration_ms"`
	Route               string    `json:"route"`
	Provider            string    `json:"provider"`
	Model               string    `json:"model,omitempty"`
	Status              string    `json:"status"`
	HTTPStatus          int       `json:"http_status,omitempty"`
	Usage               Usage     `json:"usage"`
	Partial             bool      `json:"partial,omitempty"`
	Bodies              bool      `json:"bodies"`
	Stream              bool      `json:"stream,omitempty"`
	Request             []byte    `json:"request,omitempty"`
	Response            []byte    `json:"response,omitempty"`
	Instructions        string    `json:"instructions,omitempty"`
	InstructionsChanged bool      `json:"instructions_changed,omitempty"`
	Messages            []Message `json:"messages,omitempty"`
	Replaced            bool      `json:"replaced,omitempty"`
	Answer              string    `json:"answer,omitempty"`
	Tools               []Message `json:"tools,omitempty"`
	Diagnostic          string    `json:"diagnostic,omitempty"`
}

// Open each component relative to its verified parent. O_NOFOLLOW on the
// final filename alone would still allow redirected iteration directories.
func private(parent *os.File, name string, flags int) (*os.File, error) {
	fd := unix.AT_FDCWD
	if parent != nil {
		fd = int(parent.Fd())
	}
	dir := flags&unix.O_DIRECTORY != 0
	if dir && flags&unix.O_CREAT != 0 {
		if err := unix.Mkdirat(fd, name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		flags &^= unix.O_CREAT
	}
	n, err := unix.Openat(fd, name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(n), name)
	var st unix.Stat_t
	if unix.Fstat(n, &st) != nil || int(st.Uid) != os.Geteuid() || dir && st.Mode&0777 != 0700 || !dir && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0777 != 0600 || st.Nlink != 1) {
		f.Close()
		return nil, errAudit
	}
	return f, nil
}

func (p *Proxy) directory(o Owner, create bool) (*os.File, error) {
	if !o.Valid() {
		return nil, ErrInvalidOwner
	}
	dir, err := private(nil, p.cfg.TranscriptDir, unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	parts := []string{"agents", o.Agent, "iterations", o.Iteration}
	if o.Thread != "" {
		parts = []string{"threads", o.Thread}
	}
	flags := unix.O_DIRECTORY
	if create {
		flags |= unix.O_CREAT
	}
	for _, part := range parts {
		next, err := private(dir, part, flags)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

func (p *Proxy) compress(o Owner) error {
	dir, err := p.directory(o, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	tail, err := private(dir, transcript, unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer tail.Close()
	name := archive + "." + rand.Text()
	tmp, err := private(dir, name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY)
	if err != nil {
		return err
	}
	defer tmp.Close()
	fd := int(dir.Fd())
	defer unix.Unlinkat(fd, name, 0)
	old, err := private(dir, archive, unix.O_RDONLY)
	if err == nil {
		_, err = io.Copy(tmp, old)
		old.Close()
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	gz := gzip.NewWriter(tmp)
	_, err = io.Copy(gz, tail)
	if errors.Join(err, gz.Close(), tmp.Sync()) != nil {
		return errAudit
	}
	if err := unix.Renameat(fd, name, fd, archive); err != nil {
		return err
	}
	return unix.Unlinkat(fd, transcript, 0)
}

func (p *Proxy) save(c *Call) error {
	o := c.Owner
	var active bool
	lease := p.db.From("leases").Where(o.filter())
	q := p.db.From("audit_heads").Where(o.filter()).Select(
		goqu.L("? + 1", goqu.COALESCE(goqu.MAX("last"), 0)), goqu.L("EXISTS ?", lease),
	)
	err := p.db.scan(context.Background(), q, &c.ID, &active)
	if err != nil {
		return err
	}
	if err := p.index(context.Background(), *c); err != nil {
		return err
	}
	dir, err := p.directory(o, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := private(dir, transcript, unix.O_RDWR|unix.O_APPEND|unix.O_CREAT)
	if err != nil {
		return err
	}
	defer f.Close()
	// Keep an interrupted last line separate from the next complete request.
	if n, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	} else if n > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], n-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			if _, err := f.WriteString("\n"); err != nil {
				return err
			}
		}
	}
	if err := json.NewEncoder(f).Encode(c); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if !active {
		return p.compress(o)
	}
	return nil
}

func (p *Proxy) index(ctx context.Context, c Call) error {
	c.Request, c.Response = nil, nil
	metadata, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = p.db.Insert("ai_requests").Prepared(true).Rows(goqu.Record{
		"agent": c.Owner.Agent, "iteration": c.Owner.key(), "id": c.ID, "metadata": metadata,
	}).OnConflict(goqu.DoUpdate("agent,iteration,id", goqu.Record{"metadata": goqu.I("excluded.metadata")})).
		Executor().ExecContext(ctx)
	return err
}

func (p *Proxy) read(ctx context.Context, o Owner, visit func(Call) error) (string, error) {
	dir, err := p.directory(o, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errAudit
	}
	var last int64
	var warning string
	if dir != nil {
		defer dir.Close()
		for _, name := range []string{archive, transcript} {
			f, err := private(dir, name, unix.O_RDONLY)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", errAudit
			}
			defer f.Close()
			var r io.Reader = f
			if name == archive {
				gz, err := gzip.NewReader(f)
				if err != nil {
					warning = gap
					continue
				}
				defer gz.Close()
				r = gz
			}
			lines := bufio.NewScanner(r)
			lines.Buffer(nil, maxResponse*3)
			for lines.Scan() {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				var c Call
				if json.Unmarshal(lines.Bytes(), &c) != nil || c.Owner != o || c.ID <= last || c.Status == "" {
					warning = gap
					continue
				}
				if c.ID != last+1 {
					warning = gap
				}
				last = c.ID
				if err := visit(c); err != nil {
					return warning, err
				}
			}
			if lines.Err() != nil {
				warning = gap
			}
		}
	}
	var count, head int64
	lastID := p.db.From("audit_heads").Select("last").Where(o.filter())
	q := p.db.From("ai_requests").Where(o.filter()).Select(goqu.COUNT("*"), goqu.COALESCE(lastID, 0))
	if err := p.db.scan(ctx, q, &count, &head); err != nil {
		return "", errAudit
	}
	if count != last || last != head {
		warning = gap
	}
	return warning, nil
}

func (p *Proxy) Transcript(ctx context.Context, o Owner, after int64, raw bool) (Page, error) {
	return p.transcripts(ctx, []Owner{o}, after, raw)
}

// TranscriptIterations reads the original owners in execution order. Each
// iteration has an independent request counter, so cursors include its index.
func (p *Proxy) TranscriptIterations(ctx context.Context, agent string, ids []string, after int64, raw bool) (Page, error) {
	if agent == "" || len(ids) > math.MaxInt32 {
		return Page{}, ErrInvalidOwner
	}
	owners := make([]Owner, len(ids))
	for i, id := range ids {
		owners[i] = Owner{Agent: agent, Iteration: id}
	}
	return p.transcripts(ctx, owners, after, raw)
}

func (p *Proxy) transcripts(ctx context.Context, owners []Owner, after int64, raw bool) (Page, error) {
	if after < 0 {
		return Page{}, errors.New("invalid transcript cursor")
	}
	p.audit.Lock()
	defer p.audit.Unlock()
	page := Page{Calls: []Call{}, Next: after}
	var size int
	stop := errors.New("page full")
	for i, o := range owners {
		if !o.Valid() {
			return Page{}, ErrInvalidOwner
		}
		if len(owners) > 1 && int64(i) < after>>32 {
			continue
		}
		var history timeline
		warning, err := p.read(ctx, o, func(c Call) error {
			if len(owners) > 1 {
				if c.ID > math.MaxUint32 {
					return errors.New("transcript cursor overflow")
				}
				c.ID += int64(i) << 32
			}
			if c.ID > after && (len(page.Calls) >= 100 || size > 1<<20) {
				page.More = true
				return stop
			}
			if c.ID > after {
				size += len(c.Request) + len(c.Response)
			}
			if !raw {
				history.normalize(&c)
			}
			if c.ID > after {
				page.Calls = append(page.Calls, c)
				page.Next = c.ID
			}
			return nil
		})
		if p.auditFailed[o] || warning != "" {
			page.Warning = gap
		}
		if err == stop {
			break
		}
		if err != nil {
			return Page{}, err
		}
	}
	return page, nil
}

func (p *Proxy) Reindex(ctx context.Context) error {
	p.audit.Lock()
	defer p.audit.Unlock()
	root, err := private(nil, p.cfg.TranscriptDir, unix.O_DIRECTORY)
	if err != nil {
		return errAudit
	}
	defer root.Close()
	rebuild := func(o Owner) error {
		warning, err := p.read(ctx, o, func(c Call) error { return p.index(ctx, c) })
		if err != nil {
			return err
		}
		if warning != "" {
			return errors.New(gap)
		}
		delete(p.auditFailed, o)
		return nil
	}
	threadErr := each(ctx, root, "threads", func(_ *os.File, id string) error { return rebuild(Owner{Thread: id}) })
	agentErr := each(ctx, root, "agents", func(agents *os.File, agent string) error {
		dir, err := private(agents, agent, unix.O_DIRECTORY)
		if err != nil {
			return errAudit
		}
		defer dir.Close()
		return each(ctx, dir, "iterations", func(_ *os.File, id string) error { return rebuild(Owner{Agent: agent, Iteration: id}) })
	})
	return cmp.Or(threadErr, agentErr)
}

func each(ctx context.Context, parent *os.File, name string, visit func(*os.File, string) error) error {
	dir, err := private(parent, name, unix.O_DIRECTORY)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errAudit
	}
	defer dir.Close()
	var failure error
	for {
		entries, err := dir.ReadDir(64)
		if err == io.EOF {
			return failure
		}
		if err != nil {
			return errAudit
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if entry.Type()&os.ModeSymlink != 0 {
				failure = errAudit
			}
			if entry.IsDir() {
				if err := visit(dir, entry.Name()); err != nil {
					failure = err
				}
			}
		}
	}
}
