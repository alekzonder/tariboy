package operationkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/doug-martin/goqu/v9"
)

var (
	ErrStorage  = errors.New("operation result could not be saved")
	ErrCapacity = errors.New("operation queue full")
	ErrClosed   = errors.New("operation manager stopped")
)

type Spec struct {
	Kind, Title, Initiator, Executor, RequestID string
	ProjectLog                                  func(Event) Event
	ProjectError                                func(error) json.RawMessage
	ProjectResult                               func(json.RawMessage) (json.RawMessage, error)
}

type Run func(context.Context, *Reporter) (json.RawMessage, error)

type Manager struct {
	store    *Store
	workers  chan struct{}
	mu       sync.Mutex
	active   map[int64]context.CancelFunc
	watchers map[chan struct{}]bool
	closed   bool
	drained  chan struct{}
	failure  error
}

func NewManager(s *Store) *Manager {
	return &Manager{
		store: s, workers: make(chan struct{}, s.policy.Workers),
		active: make(map[int64]context.CancelFunc), watchers: make(map[chan struct{}]bool),
		drained: make(chan struct{}),
	}
}

// Subscribe coalesces changes. Subscribe before the first read, then reread on each signal.
func (m *Manager) Subscribe() (<-chan struct{}, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan struct{}, 1)
	m.watchers[ch] = true
	return ch, func() { m.mu.Lock(); delete(m.watchers, ch); m.mu.Unlock() }
}

func (m *Manager) changed() {
	for ch := range m.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) Start(ctx context.Context, s Spec, run Run) (int64, error) {
	if run == nil || s.Kind == "" || len(s.Kind)+len(s.Title)+len(s.Initiator)+len(s.Executor)+len(s.RequestID) > 4096 {
		return 0, errors.New("invalid operation spec")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0, ErrClosed
	}
	if len(m.active) >= m.store.policy.Capacity {
		return 0, ErrCapacity
	}
	row, err := m.store.q.Insert("operations").Rows(goqu.Record{
		"kind": s.Kind, "title": s.Title, "initiator": s.Initiator, "executor": s.Executor,
		"request_id": s.RequestID, "status": "queued", "created": time.Now().UnixNano(),
	}).Prepared(true).Executor().ExecContext(ctx)
	if err != nil {
		return 0, err
	}
	id, err := row.LastInsertId()
	if err != nil {
		return 0, err
	}
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	m.active[id] = cancel
	m.changed()
	go m.execute(work, id, s, run)
	return id, nil
}

func (m *Manager) Cancel(id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cancel, ok := m.active[id]
	if !ok {
		return sql.ErrNoRows
	}
	cancel()
	return nil
}

func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		for _, cancel := range m.active {
			cancel()
		}
		if len(m.active) == 0 {
			close(m.drained)
		}
	}
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.drained:
		return m.failure
	}
}

func (m *Manager) execute(ctx context.Context, id int64, s Spec, run Run) {
	status := "canceled"
	var result, diagnostic json.RawMessage
	select {
	case m.workers <- struct{}{}:
		defer func() { <-m.workers }()
		if ctx.Err() == nil {
			_, err := m.store.q.Update("operations").Set(goqu.Record{
				"status": "running", "started": time.Now().UnixNano(),
			}).Where(goqu.Ex{"id": id, "status": "queued"}).Prepared(true).Executor().Exec()
			m.mu.Lock()
			m.changed()
			m.mu.Unlock()
			if err != nil {
				status, diagnostic = "failed", internal
			} else if ctx.Err() == nil {
				status, result, diagnostic = m.invoke(ctx, id, s, run)
			}
		}
	case <-ctx.Done():
	}
	err := m.store.finish(id, status, result, diagnostic)
	m.store.completed()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.failure = err
	}
	m.active[id]()
	delete(m.active, id)
	m.changed()
	if m.closed && len(m.active) == 0 {
		close(m.drained)
	}
}

var internal = json.RawMessage(`{"code":"internal_error","hint":"Inspect for published changes before retrying."}`)

func (m *Manager) invoke(ctx context.Context, id int64, s Spec, run Run) (status string, result, diagnostic json.RawMessage) {
	r := &Reporter{id: id, manager: m, project: s.ProjectLog, requestID: s.RequestID}
	defer func() {
		r.mu.Lock()
		r.done = true
		r.mu.Unlock()
		if recover() != nil {
			status, result, diagnostic = "failed", nil, internal
		}
	}()
	raw, err := run(ctx, r)
	if err == nil {
		if s.ProjectResult == nil {
			return "failed", nil, internal
		}
		safe, e := s.ProjectResult(raw)
		if e == nil {
			if encoded, err := json.Marshal(safe); err == nil && len(safe) > 0 && len(encoded) <= 256<<10 {
				return "succeeded", encoded, nil
			}
			return "failed", nil, internal
		}
		err = e
	} else if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return "canceled", nil, nil
	}
	if s.ProjectError != nil {
		if safe := s.ProjectError(err); len(safe) > 0 {
			if encoded, e := json.Marshal(safe); e == nil && len(encoded) <= 64<<10 {
				return "failed", nil, encoded
			}
		}
	}
	return "failed", nil, internal
}

// Retrying the guarded row update never calls the executor a second time.
func (s *Store) finish(id int64, status string, result, diagnostic json.RawMessage) error {
	finished := time.Now().UTC()
	update := s.q.Update("operations").Set(goqu.Record{
		"status": status, "result": []byte(result), "diagnostic": []byte(diagnostic), "finished": finished.UnixNano(),
	}).Where(goqu.C("id").Eq(id), goqu.C("status").In("queued", "running")).Prepared(true).Executor()
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		row, err := update.ExecContext(ctx)
		cancel()
		if err == nil {
			if n, e := row.RowsAffected(); e == nil && n == 1 {
				return nil
			}
		}
	}
	s.failures.Store(id, finished)
	return ErrStorage
}
