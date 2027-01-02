package store

import (
	"slices"

	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
	"github.com/doug-martin/goqu/v9"
)

func (q *transaction) setReplyMode(in Input) error {
	switch in.ReplyMode {
	case "manual", "semi", "automatic":
	default:
		return taskerr.Invalid("invalid reply mode", "Choose manual, semi or automatic.")
	}
	_, err := q.Update("queues").Prepared(true).Set(goqu.Record{"reply_mode": in.ReplyMode}).Where(goqu.Ex{"prefix": in.Queue}).Executor().ExecContext(q.ctx)
	return err
}

func (q *transaction) loadReplies(task *Task) error {
	task.ReplyRequests = []ReplyRequest{}
	err := q.From("reply_requests").Prepared(true).Select("recipient", "comment_id", "created").
		Where(goqu.Ex{"key": task.Key}).Order(goqu.C("recipient").Asc()).ScanStructsContext(q.ctx, &task.ReplyRequests)
	if err != nil {
		return err
	}
	task.WaitingFor = make([]string, len(task.ReplyRequests))
	for i, r := range task.ReplyRequests {
		task.WaitingFor[i] = r.Recipient
	}
	return nil
}

func (q *transaction) requestReply(c Comment, recipient Actor) error {
	kind := "agent"
	if recipient.Instance == "" {
		kind = "customer"
		recipient.Operator = true
	}
	_, err := q.Insert("reply_requests").Prepared(true).Rows(goqu.Record{
		"key": c.Key, "kind": kind, "name": recipient.Name, "instance": recipient.Instance,
		"recipient": recipient.author(), "comment_id": c.ID, "created": c.Created,
	}).OnConflict(goqu.DoNothing()).Executor().ExecContext(q.ctx)
	return err
}

func (q *transaction) clearReplies(match goqu.Ex) error {
	_, err := q.Delete("reply_requests").Prepared(true).Where(match).Executor().ExecContext(q.ctx)
	return err
}

func (q *transaction) replyMode(queue string) (string, error) {
	var mode string
	_, err := q.From("queues").Prepared(true).Select("reply_mode").Where(goqu.Ex{"prefix": queue}).ScanValContext(q.ctx, &mode)
	return mode, err
}

func canPause(status string) bool { return status == "open" || status == "in_progress" }

func (q *transaction) explicitStatus(task Task, status string, values goqu.Record) error {
	values["status"], values["return_status"] = status, nil
	if terminal(status) {
		return q.clearReplies(goqu.Ex{"key": task.Key})
	}
	if status == "waiting" && canPause(task.Status) && len(task.WaitingFor) > 0 {
		mode, err := q.replyMode(task.Queue)
		if err != nil {
			return err
		}
		if mode != "manual" {
			values["return_status"] = task.Status
		}
	}
	return nil
}

// Host identities can change before the old agent's removal event arrives.
func (q *transaction) clearCommentReplies(task Task, mentions []Actor) (int, error) {
	revoked := 0
	for _, agent := range append(mentions, q.actor) {
		if agent.Operator || agent.Instance == "" {
			continue
		}
		if _, found := slices.BinarySearch(task.WaitingFor, agent.author()); !found {
			continue
		}
		result, err := q.Delete("reply_requests").Prepared(true).
			Where(goqu.Ex{"key": task.Key, "recipient": agent.author()}, goqu.C("instance").Neq(agent.Instance)).
			Executor().ExecContext(q.ctx)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		revoked += int(n)
	}
	if !slices.Contains(task.WaitingFor, q.actor.author()) {
		return revoked, nil
	}
	instance := q.actor.Instance
	if q.actor.Operator {
		instance = ""
	}
	return revoked, q.clearReplies(goqu.Ex{"key": task.Key, "instance": instance})
}

// Only the final set matters: a reply can ask another person in the same comment.
func (q *transaction) finishReplies(task Task, revoked int) (Task, error) {
	before := task.ReplyRequests
	task, err := q.get(task.Key)
	if err != nil || slices.Equal(before, task.ReplyRequests) {
		return task, err
	}
	mode, err := q.replyMode(task.Queue)
	if err != nil {
		return Task{}, err
	}
	task.Version++
	task.Updated = timestamp()
	values := goqu.Record{"version": task.Version, "updated": task.Updated}
	// Losing the last recipient ends the old wait without counting as a reply.
	hadRequests := len(before) > revoked
	hasRequests := len(task.WaitingFor) > 0
	if !hadRequests || !hasRequests {
		values["return_status"] = nil
	}
	if !hadRequests && hasRequests && mode == "automatic" && canPause(task.Status) {
		values["status"], values["return_status"] = "waiting", task.Status
		if err = q.releaseGoal(task.Instance, task.Key); err != nil {
			return Task{}, err
		}
	}
	if hadRequests && !hasRequests && task.Status == "waiting" && mode != "manual" {
		values["status"] = goqu.COALESCE(goqu.C("return_status"), goqu.C("status"))
	}
	_, err = q.Update("tasks").Prepared(true).Set(values).Where(goqu.Ex{"key": task.Key}).Executor().ExecContext(q.ctx)
	if err != nil {
		return Task{}, err
	}
	return q.get(task.Key)
}

func (q *transaction) dismiss(task Task, in Input) (Task, error) {
	if task.Version != in.Version {
		return Task{}, ErrConflict
	}
	if !slices.Contains(task.WaitingFor, in.WaitingFor) {
		return Task{}, ErrNotFound
	}
	if err := q.clearReplies(goqu.Ex{"key": task.Key, "recipient": in.WaitingFor}); err != nil {
		return Task{}, err
	}
	updated, err := q.finishReplies(task, 0)
	if err != nil {
		return Task{}, err
	}
	return updated, q.event(updated, "updated", 0)
}

// A removed invitation can still be covered by an assignment, owner or ancestor.
func (q transaction) reconcileReplies(accessChanged ...string) error {
	var candidates []struct{ Key, Instance string }
	err := q.From(goqu.T("reply_requests").As("r")).Prepared(true).Select("r.key", "r.instance").
		LeftJoin(goqu.T("access").As("a"), goqu.On(goqu.I("a.key").Eq(goqu.I("r.key")), goqu.I("a.instance").Eq(goqu.I("r.instance")))).
		Where(goqu.Ex{"r.kind": "agent", "a.instance": nil}).ScanStructsContext(q.ctx, &candidates)
	if err != nil {
		return err
	}
	changed := map[string]bool{}
	for _, key := range accessChanged {
		changed[key] = false
	}
	for _, r := range candidates {
		q.actor = Actor{Instance: r.Instance}
		valid, err := q.canComment(r.Key)
		if err != nil {
			return err
		}
		if !valid {
			if err = q.clearReplies(goqu.Ex{"key": r.Key, "instance": r.Instance}); err != nil {
				return err
			}
			changed[r.Key] = true
		}
	}
	q.actor = Actor{Operator: true}
	for key, revoked := range changed {
		task, err := q.get(key)
		if err != nil {
			return err
		}
		if revoked {
			values := goqu.Record{}
			if len(task.WaitingFor) == 0 {
				values["return_status"] = nil
			}
			if !q.edited[key] {
				task.Version++
				values["version"], values["updated"] = task.Version, timestamp()
			}
			if len(values) > 0 {
				_, err = q.Update("tasks").Prepared(true).Set(values).Where(goqu.Ex{"key": key}).Executor().ExecContext(q.ctx)
				if err != nil {
					return err
				}
			}
		}
		if !q.edited[key] {
			if err = q.event(task, "updated", 0); err != nil {
				return err
			}
		}
	}
	return nil
}
