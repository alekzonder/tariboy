package core

import (
	"context"
	"database/sql"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/internal/thread"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// Fork creates a separate native context. Only an agent fork also starts an iteration.
func (s *Threads) Fork(ctx context.Context, id, prompt string) (Thread, error) {
	return s.ForkWithAttachments(ctx, id, prompt, AgentAttachment{})
}

// ForkWithAttachments consumes staged files only in the new agent thread.
func (s *Threads) ForkWithAttachments(ctx context.Context, id, prompt string, file AgentAttachment) (result Thread, err error) {
	ctx, end := s.r.begin(ctx, "core.thread.fork", attribute.String("thread_id", id))
	defer func() { end(err) }()
	err = s.change(ctx, id, func(ctx context.Context, source *Thread) error {
		if source.process() || source.SessionID == "" || source.Status == "lost" {
			return harnesskit.ErrUnsupported
		}
		if (source.Agent == "") != (prompt == "") || source.Agent == "" && file.BatchID != "" {
			return harnesskit.ErrInvalid
		}
		cfg := native(source.Config, "")
		cfg.Env = s.r.opts.Environment
		cfg.ForkSessionID = source.SessionID
		caps, err := cfg.PermissionCatalog(ctx)
		if err != nil {
			return err
		}
		if caps.Fork != harnesskit.Supported {
			return harnesskit.ErrUnsupported
		}
		if source.Agent != "" {
			result, err = s.forkAgent(ctx, *source, prompt, file)
			return err
		}
		if source.RunID != "" {
			reply, err := s.target(*source).Call(ctx, shim.SessionRequest{Method: "fork-source"})
			if err != nil {
				return err
			}
			if reply.SessionID != source.SessionID {
				return harnesskit.ErrSessionLost
			}
		}
		result = Thread{Metadata: thread.Metadata{ID: "thread_" + uuid.NewString(), Config: source.Config, ParentThreadID: source.ID, CreatedAt: time.Now().UTC()}}
		if _, busy := s.busy.LoadOrStore(result.ID, true); busy {
			return harnesskit.ErrBusy
		}
		defer s.busy.Delete(result.ID)
		return s.openThread(ctx, &result, "", source.SessionID, nil)
	})
	return result.withActions(), err
}

func (s *Threads) forkAgent(ctx context.Context, source Thread, prompt string, file AgentAttachment) (Thread, error) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	if s.r.loopDone == nil || s.r.lifetime.Err() != nil {
		return Thread{}, harnesskit.ErrBusy
	}
	a, err := s.r.Agents.Get(ctx, source.Agent)
	if err != nil {
		return Thread{}, err
	}
	if err := s.r.Agents.idle(ctx, a.Name); err != nil {
		return Thread{}, err
	}
	var instance string
	if err := storage.Scan(ctx, s.r.store.DB, agent.WithGrants(a.Name).Select("agents.instance"), &instance); err != nil {
		return Thread{}, err
	}
	if instance != source.AgentInstance {
		return Thread{}, sql.ErrNoRows
	}
	if a.Harness != source.Harness || a.Digest != source.Digest || a.ExecutionMode != source.ExecutionMode || s.r.agentCWD(a) != source.CWD && !harnesskit.ResumeAcrossCWD(a.Harness) {
		return Thread{}, harnesskit.ErrUnsupported
	}
	it, err := s.launchAgent(ctx, a, "manual", prompt, source, nil, file)
	if err != nil {
		return Thread{}, err
	}
	return s.Get(ctx, it.ThreadID)
}
