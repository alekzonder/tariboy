package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/internal/thread"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/doug-martin/goqu/v9"
	"github.com/google/uuid"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var (
	ErrAttachmentInvalid  = errors.New("invalid attachment")
	ErrAttachmentLimit    = errors.New("attachment limit exceeded")
	ErrAttachmentBusy     = errors.New("attachment upload busy")
	ErrAttachmentQuota    = errors.New("attachment storage full")
	ErrAttachmentConflict = errors.New("attachment target changed")
	ErrAttachmentNotFound = errors.New("attachment or thread not found")
	ErrAttachmentDenied   = errors.New("attachment access denied")
)

type AttachmentFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Path string `json:"path,omitempty"`
}

type AttachmentUpload struct {
	ThreadID       string           `json:"thread_id"`
	InstallationID string           `json:"installation_id"`
	PrincipalID    string           `json:"principal_id"`
	CWD            string           `json:"cwd"`
	Files          []AttachmentFile `json:"files"`
}

type AttachmentBatch struct {
	BatchID   string           `json:"batch_id"`
	ExpiresAt string           `json:"expires_at"`
	Files     []AttachmentFile `json:"files"`
	Suffix    string           `json:"suffix"`
}

var attachmentID = regexp.MustCompile(`^attachment_[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var attachmentExt = regexp.MustCompile(`^\.[a-zA-Z0-9]{1,10}$`)

func invalidAttachmentRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
}

func (m AttachmentUpload) validate(principal string) (int64, error) {
	if principal == "" || principal != m.PrincipalID {
		return 0, ErrAttachmentDenied
	}
	if m.ThreadID == "" || m.CWD == "" && !strings.HasPrefix(m.ThreadID, "agent/") || m.InstallationID == "" || len(m.Files) == 0 {
		return 0, ErrAttachmentInvalid
	}
	if len(m.Files) > 8 {
		return 0, ErrAttachmentLimit
	}
	var total int64
	for _, f := range m.Files {
		n := f.Name
		if n == "" || n == "." || n == ".." || !utf8.ValidString(n) || len(n) > 255 || strings.ContainsAny(n, "/\\") || strings.ContainsFunc(n, invalidAttachmentRune) || f.Path != "" || f.Size < 0 {
			return 0, ErrAttachmentInvalid
		}
		if f.Size > 25<<20 || total+f.Size > 50<<20 {
			return 0, ErrAttachmentLimit
		}
		total += f.Size
	}
	return total, nil
}

func (s *Threads) batch(id string, expires int64, files []AttachmentFile) AttachmentBatch {
	var suffix strings.Builder
	fmt.Fprintf(&suffix, "Attachments (%s)", id)
	for i, f := range files {
		ext := filepath.Ext(f.Name)
		if !attachmentExt.MatchString(ext) {
			ext = ".bin"
		}
		files[i].Path = filepath.Join(s.r.opts.BaseDir, "attachments", id, fmt.Sprintf("%02d%s", i+1, ext))
		name, _ := json.Marshal(f.Name)
		path, _ := json.Marshal(files[i].Path)
		fmt.Fprintf(&suffix, "\n- %s → %s", name, path)
	}
	return AttachmentBatch{BatchID: id, ExpiresAt: time.Unix(expires, 0).UTC().Format(time.RFC3339), Files: files, Suffix: suffix.String()}
}

func (s *Threads) attachmentTarget(ctx context.Context, tx *sql.Tx, m AttachmentUpload) (goqu.Ex, error) {
	if name, ok := strings.CutPrefix(m.ThreadID, "agent/"); ok {
		a, err := agent.Get(ctx, tx, name)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAttachmentNotFound
		}
		if err != nil {
			return nil, err
		}
		cwd := s.r.agentCWD(a)
		if m.CWD != a.CWD && m.CWD != cwd || !harnesskit.DescribeMode(a.ExecutionMode).Session || sessionError(a) != nil {
			return nil, ErrAttachmentConflict
		}
		var instance string
		if err := storage.Scan(ctx, tx, agent.WithGrants(name).Select("agents.instance"), &instance); err != nil {
			return nil, err
		}
		return goqu.Ex{"agent_instance": instance, "cwd": cwd}, nil
	}
	t, err := thread.GetTx(ctx, tx, m.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAttachmentNotFound
	}
	if err != nil {
		return nil, err
	}
	if t.ArchivedAt != "" || t.CWD != m.CWD || !harnesskit.DescribeMode(t.ExecutionMode).Session || t.Agent != "" && (t.RunID == "" || t.Reason == "canceled") {
		return nil, ErrAttachmentConflict
	}
	return goqu.Ex{"thread_id": t.ID, "cwd": t.CWD}, nil
}

func (s *Threads) reserveAttachments(ctx context.Context, m AttachmentUpload, id string, size int64) error {
	data, err := json.Marshal(m.Files)
	if err != nil {
		return err
	}
	return s.r.store.Update(ctx, func(tx *sql.Tx) error {
		target, err := s.attachmentTarget(ctx, tx, m)
		if err != nil {
			return err
		}
		db := goqu.NewTx("sqlite3", tx)
		q := db.From("attachments").Prepared(true)
		var count, total int64
		query, args, err := q.Select(goqu.COUNT("*"), goqu.COALESCE(goqu.SUM("size"), 0)).ToSQL()
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, query, args...).Scan(&count, &total); err != nil {
			return err
		}
		if count >= 10000 || total+size > 5<<30 {
			return ErrAttachmentQuota
		}
		if _, err := q.Select(goqu.COUNT("*")).Where(goqu.Ex{"principal_id": m.PrincipalID, "state": "uploading"}).ScanValContext(ctx, &count); err != nil {
			return err
		}
		if count >= 2 {
			return ErrAttachmentBusy
		}
		_, err = db.Insert("attachments").Prepared(true).Rows(goqu.Record{
			"id": id, "thread_id": target["thread_id"], "agent_instance": target["agent_instance"], "principal_id": m.PrincipalID, "cwd": target["cwd"],
			"size": size, "expires_at": 0, "state": "uploading", "files": data,
		}).Executor().ExecContext(ctx)
		return err
	})
}

func attachmentStorageError(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return ErrAttachmentQuota
	}
	if e, ok := errors.AsType[*sqlite.Error](err); ok && e.Code() == sqlite3.SQLITE_FULL {
		return ErrAttachmentQuota
	}
	return err
}

// UploadAttachments reserves storage for a verified operator before consuming any file bytes.
// The caller verifies the installation identity and supplies the authenticated principal.
func (s *Threads) UploadAttachments(ctx context.Context, principal string, m AttachmentUpload, receive func([]io.Writer) error) (AttachmentBatch, error) {
	size, err := m.validate(principal)
	if err != nil {
		return AttachmentBatch{}, err
	}
	if !rpckit.Authorized(ctx) {
		return AttachmentBatch{}, ErrAttachmentDenied
	}
	s.life.RLock()
	defer s.life.RUnlock()
	if s.stopped || s.r.lifetime.Err() != nil {
		return AttachmentBatch{}, context.Canceled
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	defer context.AfterFunc(s.r.lifetime, cancel)()
	id := "attachment_" + uuid.NewString()
	if err := s.reserveAttachments(ctx, m, id, size); err != nil {
		return AttachmentBatch{}, attachmentStorageError(err)
	}
	b := s.batch(id, 0, slices.Clone(m.Files))
	if err := s.receiveAttachments(ctx, m, &b, receive); err != nil {
		s.discardAttachments(context.WithoutCancel(ctx), id)
		return AttachmentBatch{}, attachmentStorageError(err)
	}
	return b, nil
}

func (s *Threads) receiveAttachments(ctx context.Context, m AttachmentUpload, b *AttachmentBatch, receive func([]io.Writer) error) error {
	root, err := s.attachmentRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := "." + b.BatchID
	if err := root.Mkdir(tmp, 0700); err != nil {
		return err
	}
	if err := writeAttachments(ctx, root, tmp, b.Files, receive); err != nil {
		return err
	}
	if err := root.Rename(tmp, b.BatchID); err != nil {
		return err
	}
	if err := s.checkAttachmentFiles(*b); err != nil {
		return err
	}
	if err := syncAttachmentDir(root, "."); err != nil {
		return err
	}
	if !rpckit.Authorized(ctx) {
		return ErrAttachmentDenied
	}
	expires := time.Now().Add(24 * time.Hour).Unix()
	b.ExpiresAt = time.Unix(expires, 0).UTC().Format(time.RFC3339)
	return s.r.store.Update(ctx, func(tx *sql.Tx) error {
		target, err := s.attachmentTarget(ctx, tx, m)
		if err != nil {
			return err
		}
		result, err := goqu.NewTx("sqlite3", tx).Update("attachments").Prepared(true).Set(goqu.Record{"state": "ready", "expires_at": expires}).Where(target, goqu.Ex{"id": b.BatchID, "state": "uploading"}).Executor().ExecContext(ctx)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrAttachmentConflict
		}
		return nil
	})
}

type attachmentRow struct {
	ID      string `db:"id"`
	Expires int64  `db:"expires_at"`
	State   string `db:"state"`
	Files   []byte `db:"files"`
}

func (s *Threads) readAttachments(ctx context.Context, q *goqu.SelectDataset) ([]AttachmentBatch, bool, error) {
	var rows []attachmentRow
	err := q.Prepared(true).Select("id", "expires_at", "state", "files").ScanStructsContext(ctx, &rows)
	if err != nil {
		return nil, false, err
	}
	batches := make([]AttachmentBatch, 0, len(rows))
	for _, row := range rows {
		var files []AttachmentFile
		if !attachmentID.MatchString(row.ID) || json.Unmarshal(row.Files, &files) != nil {
			return nil, false, ErrAttachmentInvalid
		}
		batches = append(batches, s.batch(row.ID, row.Expires, files))
	}
	return batches, len(rows) == 1 && rows[0].State == "ready", nil
}

// AttachmentInfo returns only pinned metadata for this thread's history.
func (s *Threads) AttachmentInfo(ctx context.Context, threadID string, ids []string) ([]AttachmentBatch, error) {
	if !rpckit.Authorized(ctx) {
		return nil, ErrAttachmentDenied
	}
	if threadID == "" || len(ids) == 0 || len(ids) > 20 {
		return nil, ErrAttachmentInvalid
	}
	if _, err := s.store.Get(ctx, threadID); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAttachmentNotFound
	} else if err != nil {
		return nil, err
	}
	query := goqu.New("sqlite3", s.r.store.DB).From("attachments").Where(goqu.Ex{"thread_id": threadID, "id": ids, "state": "pinned"})
	batches, _, err := s.readAttachments(ctx, query)
	return batches, err
}

// SendAttachments verifies a server-issued suffix and binds delivery to the observed turn.
func (s *Threads) SendAttachments(ctx context.Context, p ThreadSend, principal, batchID string) (ThreadSendAck, error) {
	if err := checkAttachmentSend(ctx, p.Text, principal, batchID); err != nil {
		return ThreadSendAck{}, err
	}
	return s.sendRequest(ctx, p, principal, batchID)
}

func checkAttachmentSend(ctx context.Context, text, principal, batchID string) error {
	if principal == "" || !rpckit.Authorized(ctx) {
		return ErrAttachmentDenied
	}
	if !attachmentID.MatchString(batchID) || !utf8.ValidString(text) {
		return ErrAttachmentInvalid
	}
	if len(text) > rpckit.MaxMessageSize {
		return ErrAttachmentLimit
	}
	return nil
}

func (s *Threads) verifyAttachments(ctx context.Context, query *goqu.SelectDataset, text string) (AttachmentBatch, bool, error) {
	batches, ready, err := s.readAttachments(ctx, query)
	if err != nil {
		return AttachmentBatch{}, false, err
	}
	if len(batches) != 1 {
		return AttachmentBatch{}, false, ErrAttachmentConflict
	}
	b := batches[0]
	if text != b.Suffix && (len(text) <= len(b.Suffix)+2 || !strings.HasSuffix(text, "\n\n"+b.Suffix)) {
		return AttachmentBatch{}, false, ErrAttachmentInvalid
	}
	if ready && b.ExpiresAt <= time.Now().UTC().Format(time.RFC3339) {
		return AttachmentBatch{}, false, ErrAttachmentConflict
	}
	return b, ready, s.checkAttachmentFiles(b)
}

// A successful reservation and its attachment pin commit together. Until then
// a rejected launch can be retried without uploading the files again.
func (s *Threads) pinAgentAttachments(ctx context.Context, tx *sql.Tx, it Iteration, text string, file AgentAttachment) (AttachmentBatch, error) {
	if err := checkAttachmentSend(ctx, text, file.PrincipalID, file.BatchID); err != nil {
		return AttachmentBatch{}, err
	}
	if !harnesskit.DescribeMode(it.ExecutionMode).Session {
		return AttachmentBatch{}, ErrAttachmentConflict
	}
	db := goqu.NewTx("sqlite3", tx)
	where := goqu.Ex{"id": file.BatchID, "principal_id": file.PrincipalID, "cwd": it.CWD, "thread_id": nil, "agent_instance": agent.WithGrants(it.Agent).Select("agents.instance"), "state": "ready"}
	b, _, err := s.verifyAttachments(ctx, db.From("attachments").Where(where), text)
	if err != nil {
		return AttachmentBatch{}, err
	}
	result, err := db.Update("attachments").Prepared(true).Set(goqu.Record{"thread_id": it.ThreadID, "agent_instance": nil, "state": "pinned"}).Where(where, goqu.C("expires_at").Gt(time.Now().Unix())).Executor().ExecContext(ctx)
	if err != nil {
		return AttachmentBatch{}, attachmentStorageError(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return AttachmentBatch{}, ErrAttachmentConflict
	}
	return b, nil
}

func (s *Threads) deliverAttachments(ctx context.Context, t *Thread, q shim.SessionRequest, principal, id string, change *EnvironmentChange) (shim.SessionReply, error) {
	var reply shim.SessionReply
	query := goqu.New("sqlite3", s.r.store.DB).From("attachments").Where(goqu.Ex{"thread_id": t.ID, "cwd": t.CWD, "principal_id": principal, "id": id, "state": []string{"ready", "pinned"}})
	b, ready, err := s.verifyAttachments(ctx, query, q.Text)
	if err != nil {
		return reply, err
	}
	if q.TitleBytes > 0 {
		q.TitleBytes = max(0, len(q.Text)-len(b.Suffix)-2)
	}
	var target shim.SessionTarget
	if t.Agent != "" {
		target = s.r.spec(t.Agent, t.IterationID).Target()
	} else {
		launching := t.RunID == "" || change != nil
		if err := s.ensure(ctx, t, change); err != nil {
			return reply, err
		}
		if launching {
			if err := s.checkAttachmentFiles(b); err != nil {
				return reply, err
			}
		}
		target = s.target(*t)
	}
	if !rpckit.Authorized(ctx) {
		return reply, ErrAttachmentDenied
	}
	update := goqu.New("sqlite3", s.r.store.DB).Update("attachments").Prepared(true).Where(goqu.Ex{"id": id, "thread_id": t.ID})
	if ready {
		result, err := update.Set(goqu.Record{"state": "pinned"}).Where(goqu.Ex{"state": "ready"}, goqu.C("expires_at").Gt(time.Now().Unix())).Executor().ExecContext(ctx)
		if err != nil {
			return reply, attachmentStorageError(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return reply, ErrAttachmentConflict
		}
	}
	reply, err = s.deliver(ctx, t, target, q)
	// Preserve a new pin across any ambiguous write. Already used batches always stay pinned.
	if ready && attachmentNotWritten(err) {
		_, undoErr := update.Set(goqu.Record{"state": "ready"}).Executor().ExecContext(context.WithoutCancel(ctx))
		if undoErr != nil {
			return reply, undoErr
		}
	}
	return reply, err
}

func attachmentNotWritten(err error) bool {
	if op, ok := errors.AsType[*net.OpError](err); ok {
		return op.Op == "dial"
	}
	return errors.Is(err, harnesskit.ErrBusy) || errors.Is(err, harnesskit.ErrUnsupported) || errors.Is(err, harnesskit.ErrInvalid)
}

func (s *Threads) discardAttachments(ctx context.Context, id string) {
	db := goqu.New("sqlite3", s.r.store.DB)
	_, err := db.Update("attachments").Prepared(true).Set(goqu.Record{"thread_id": nil, "agent_instance": nil, "state": "ready"}).Where(goqu.Ex{"id": id}).Executor().ExecContext(ctx)
	if err == nil {
		s.removeAttachments(ctx)
	}
}

// Mark expiry before deleting bytes so that a concurrent pin and cleanup cannot both win.
func (s *Threads) cleanupAttachments(ctx context.Context, startup bool) {
	db := goqu.New("sqlite3", s.r.store.DB)
	stale := goqu.And(goqu.C("state").Eq("ready"), goqu.C("expires_at").Lte(time.Now().Unix()))
	if startup {
		stale = goqu.Or(stale, goqu.C("state").Eq("uploading"))
	}
	if _, err := db.Update("attachments").Prepared(true).Set(goqu.Record{"thread_id": nil, "agent_instance": nil, "state": "ready"}).Where(stale).Executor().ExecContext(ctx); err != nil {
		return
	}
	s.removeAttachments(ctx)
	root, err := s.attachmentRoot()
	if err != nil {
		return
	}
	defer root.Close()
	cleanupOrphans(ctx, root, db)
}

func (s *Threads) removeAttachments(ctx context.Context) {
	db := goqu.New("sqlite3", s.r.store.DB)
	var ids []string
	if err := db.From("attachments").Prepared(true).Select("id").Where(goqu.Ex{"thread_id": nil, "agent_instance": nil}, goqu.C("state").Neq("uploading")).ScanValsContext(ctx, &ids); err != nil {
		return
	}
	if len(ids) == 0 {
		return
	}
	root, err := s.attachmentRoot()
	if err != nil {
		return
	}
	defer root.Close()
	for _, id := range ids {
		if !attachmentID.MatchString(id) || root.RemoveAll("."+id) != nil || root.RemoveAll(id) != nil {
			continue
		}
		_, _ = db.Delete("attachments").Prepared(true).Where(goqu.Ex{"id": id, "thread_id": nil, "agent_instance": nil}).Executor().ExecContext(ctx)
	}
}

func cleanupOrphans(ctx context.Context, root *os.Root, db *goqu.Database) {
	// List disk first. Every active writer has reserved its ID before creating a directory.
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	var ids []string
	if err := db.From("attachments").Prepared(true).Select("id").ScanValsContext(ctx, &ids); err != nil {
		return
	}
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	for _, entry := range entries {
		id := strings.TrimPrefix(entry.Name(), ".")
		if entry.IsDir() && attachmentID.MatchString(id) && !keep[id] {
			_ = root.RemoveAll(entry.Name())
		}
	}
}
