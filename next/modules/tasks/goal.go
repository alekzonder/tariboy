package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
	"github.com/google/uuid"
)

type goalView struct {
	Agent  string `json:"agent"`
	Key    string `json:"key"`
	Pinned string `json:"pinned,omitempty"`
	Paused string `json:"paused,omitempty"`
}

// Letter and Retry describe the same delivery before and after the host reply.
// Frozen may be empty: that too is a decision for an iteration.
type goalState struct {
	goalView
	Iteration, Frozen, Retry, Boundary string
	Letter                             int64
}

func candidate(tasks []store.Task, key string) *store.Task {
	for i := range tasks {
		if tasks[i].Key == key {
			return &tasks[i]
		}
	}
	return nil
}

func (g *goalState) selectTask(tasks []store.Task, snap moduleproto.AgentSnapshot, iteration string, wake bool) {
	current := candidate(tasks, g.Key)
	if candidate(tasks, g.Pinned) == nil {
		g.Pinned = ""
	}
	switch {
	case snap.Active && g.Iteration != "" && g.Iteration == snap.LatestID:
		g.Key = g.Frozen
		if candidate(tasks, g.Key) == nil {
			g.Key = ""
			g.Frozen = ""
		}
	case len(tasks) == 0:
		g.Key = ""
	case g.Pinned != "":
		g.Key = g.Pinned
	case wake && current != nil: // Read the choice made for this wake.
	case current != nil && current.Priority == tasks[0].Priority && current.Importance == tasks[0].Importance:
	default:
		g.Key = tasks[0].Key
	}
	if iteration != "" {
		g.Iteration = iteration
		g.Frozen = g.Key
	}
}

// A read receipt from a missed completion must not bind a later iteration.
// Keep the receipt until idle so an ack followed by failure still pauses wakes.
func (g *goalState) acknowledge(ctx context.Context, mail mailkit.Client, snap moduleproto.AgentSnapshot) (bool, error) {
	if snap.LatestStatus == "completed" {
		g.Paused = ""
	}
	if g.Letter == 0 || snap.Active && g.Iteration == snap.LatestID {
		return false, nil
	}
	sent, err := mail.List(ctx, mailkit.ListParams{Sent: true, After: g.Letter - 1})
	if err != nil {
		return false, err
	}
	if len(sent) == 0 || sent[0].ID != g.Letter {
		return false, errors.New("goal notice missing from sent mail")
	}
	if snap.Active || !sent[0].Read {
		return snap.Active && !sent[0].Read, nil
	}
	if snap.LatestID != g.Boundary && snap.LatestStatus != "completed" {
		g.Paused = snap.LatestStatus
	}
	g.Retry, g.Letter = "", 0
	return false, nil
}

func (g *goalState) ready(snap moduleproto.AgentSnapshot, action string) bool {
	if !snap.Running || snap.Active || g.Key == "" || g.Paused != "" || g.Letter != 0 {
		return false
	}
	if action != "sync" && !(action == "changed" && g.Retry == "") {
		return false
	}
	for _, grant := range []string{"mail", "tasks.goal", "tasks.show"} {
		if !slices.Contains(snap.Capabilities, grant) {
			return false
		}
	}
	return true
}

func (s *server) goal(ctx context.Context, client moduleproto.Client, snap moduleproto.AgentSnapshot, action, key, iteration string) (goalView, error) {
	a := store.Actor{Name: snap.Name, Instance: snap.Instance}
	var g goalState
	data, err := s.Goal(ctx, a)
	if err != nil {
		return goalView{}, err
	}
	if err = json.Unmarshal([]byte(data), &g); err != nil {
		return goalView{}, err
	}
	g.Agent = a.Name
	before := g
	save := func() error {
		if before == g {
			return nil
		}
		raw, err := json.Marshal(g)
		if err != nil {
			return err
		}
		if err := s.SaveGoal(ctx, a, string(raw)); err != nil {
			return err
		}
		if before.goalView != g.goalView {
			s.invalidate()
			if action == "goal" {
				s.wake()
			}
		}
		before = g
		return nil
	}
	tasks, err := s.Candidates(ctx, a)
	if err != nil {
		return goalView{}, err
	}
	mail := mailkit.Client{RPC: client}
	wake, err := g.acknowledge(ctx, mail, snap)
	if err != nil {
		return goalView{}, err
	}
	if action == "pin" || action == "reset" {
		if action == "pin" && candidate(tasks, key) == nil {
			return goalView{}, taskerr.Invalid("goal must be an eligible assigned task", "Choose an open or in_progress task assigned to this agent.")
		}
		g.Pinned, g.Paused = key, ""
	}
	g.selectTask(tasks, snap, iteration, wake)
	if !g.ready(snap, action) {
		return g.goalView, save()
	}
	if g.Retry == "" {
		g.Retry, g.Boundary = "goal_"+uuid.NewString(), snap.LatestID
	}
	if err := save(); err != nil {
		return goalView{}, err
	}
	letters, err := mail.Send(ctx, mailkit.SendParams{To: []string{"agent:" + a.Name}, IfInstance: a.Instance, Notice: true, Key: g.Retry,
		Subject: "Goal " + g.Key, Text: "Check ttasks goal (tasks.goal), then ttasks show KEY. Work only on the current assigned open or active task. Update status explicitly. Acknowledge this notice with tmail ack ID after processing."})
	if err != nil {
		return goalView{}, err
	}
	if len(letters) != 1 || letters[0].ID < 1 {
		return goalView{}, errors.New("invalid mail receipt")
	}
	g.Letter = letters[0].ID
	return g.goalView, save()
}
