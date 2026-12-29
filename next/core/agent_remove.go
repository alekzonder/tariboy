package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/alekzonder/tariboy/next/core/internal/thread"
)

func (s *Agents) Remove(ctx context.Context, name string) (err error) {
	ctx, end := s.r.begin(ctx, "core.agent.remove")
	defer func() { end(err) }()
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	if !agent.Valid(name) {
		return errors.New("invalid agent name")
	}
	a, err := s.getForChange(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return s.finishPendingRemoval(ctx, name, sql.ErrNoRows)
	}
	if err != nil {
		return err
	}
	if err := s.idle(ctx, name); err != nil {
		return err
	}
	if err := s.change(ctx, "removed", a, s.removeState); err != nil {
		return err
	}
	return s.finishRemoval(ctx, name)
}

func (s *Agents) removeState(ctx context.Context, tx *sql.Tx, a Agent) error {
	if err := agent.Remove(ctx, tx, a.Name); err != nil {
		return err
	}
	if err := s.r.Mail.store.Retire(ctx, tx, "agent:"+a.Name); err != nil {
		return err
	}
	if err := thread.RemoveAgent(ctx, tx, a.Name); err != nil {
		return err
	}
	return iteration.RemoveAgent(ctx, tx, a.Name)
}

// Older releases left the same NULL config after an explicit removal.
// Clean their mail and history too, without publishing another removal event.
func (s *Agents) finishPendingRemoval(ctx context.Context, name string, absent error) error {
	pending, err := s.store.Removing(ctx, name)
	if err != nil {
		return err
	}
	if !pending {
		return absent
	}
	if err := s.r.store.Update(ctx, func(tx *sql.Tx) error {
		return s.removeState(ctx, tx, Agent{Config: AgentConfig{Name: name}})
	}); err != nil {
		return err
	}
	return s.finishRemoval(ctx, name)
}

func (s *Agents) finishRemoval(ctx context.Context, name string) error {
	removeFiles := func() error {
		root, err := os.OpenRoot(s.r.opts.BaseDir)
		if err != nil {
			return err
		}
		defer root.Close()
		info, err := root.Lstat("agents")
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("invalid agents directory")
		}
		return root.RemoveAll(filepath.Join("agents", name))
	}
	var err error
	if hook := s.r.opts.RemoveAgent; hook != nil {
		err = hook(ctx, name, removeFiles)
	} else {
		err = removeFiles()
	}
	if err != nil {
		return fmt.Errorf("agent cleanup incomplete, retry agent remove %s: %w", name, err)
	}
	if err := s.store.Forget(ctx, name); err != nil {
		return err
	}
	s.r.Threads.removeAttachments(ctx)
	return nil
}
