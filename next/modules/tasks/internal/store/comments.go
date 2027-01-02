package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
	"github.com/doug-martin/goqu/v9"
	"github.com/google/uuid"
)

var (
	login   = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}$")
	fence   = regexp.MustCompile("^ {0,3}(?:(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)?(`{3,}|~{3,})(.*)$")
	ticks   = regexp.MustCompile("`+")
	mention = regexp.MustCompile(`(?:^|[\s\pZ\p{Ps}\p{Pi}"',;:!])@(agent:)?([\pL\pN_@.\-]*)`)
)

// Mentions grant access. Keep code hidden until the matching delimiter,
// even when a longer example contains a shorter span or fence.
func prose(text string) string {
	var out strings.Builder
	var block string
	span := 0
	for line := range strings.SplitSeq(text, "\n") {
		if m := fence.FindStringSubmatch(line); m != nil && span == 0 {
			if block != "" {
				if strings.HasPrefix(m[1], block) && strings.TrimSpace(m[2]) == "" {
					block = ""
				}
				continue
			}
			if m[1][0] == '~' || !strings.Contains(m[2], "`") {
				block = m[1]
				continue
			}
		}
		if block != "" || strings.HasPrefix(line, "    ") || strings.HasPrefix(strings.TrimLeft(line, " "), "\t") || strings.HasPrefix(strings.TrimLeft(line, " "), ">") {
			continue
		}
		start := 0
		for _, run := range ticks.FindAllStringIndex(line, -1) {
			width := run[1] - run[0]
			if span == 0 {
				out.WriteString(line[start:run[0]])
				out.WriteByte(' ')
				span = width
			} else if span == width {
				span = 0
			}
			start = run[1]
		}
		if span == 0 {
			out.WriteString(line[start:])
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func (s *Store) mentions(ctx context.Context, author Actor, text string) ([]Actor, error) {
	var targets []Actor
	seen := map[string]bool{}
	for _, match := range mention.FindAllStringSubmatch(prose(text), -1) {
		name := strings.TrimRight(match[2], ".")
		if !login.MatchString(name) {
			continue
		}
		customer := name == "customer" && match[1] == ""
		if customer {
			name = ""
		}
		if seen[name] || customer && author.Operator || !author.Operator && name == author.Name {
			continue
		}
		seen[name] = true
		a, err := s.resolve(ctx, name)
		if errors.Is(err, ErrUnknownAgent) {
			a = Actor{Name: name}
		} else if err != nil {
			return nil, err
		}
		targets = append(targets, a)
	}
	return targets, nil
}

func (q *transaction) comments(in Input) ([]Comment, error) {
	list := []Comment{}
	ds := q.From("comments").Prepared(true).Where(goqu.Ex{"key": in.Key}).Order(goqu.C("created").Asc(), goqu.C("id").Asc())
	err := page(ds, in).ScanStructsContext(q.ctx, &list)
	return fitPage(list, err)
}

func (q *transaction) comment(task Task, in Input, mentions []Actor) (Comment, error) {
	if strings.TrimSpace(in.Text) == "" {
		return Comment{}, taskerr.Invalid("empty comment", "Supply a nonempty comment.")
	}
	c := Comment{Key: task.Key, Author: q.actor.author(), Text: in.Text, Created: timestamp()}
	r, err := q.Insert("comments").Prepared(true).Rows(goqu.Record{"key": task.Key, "author": c.Author, "text": c.Text, "created": c.Created}).Executor().ExecContext(q.ctx)
	if err != nil {
		return c, err
	}
	if c.ID, err = r.LastInsertId(); err != nil {
		return c, err
	}
	if len(mentions) == 0 && !slices.Contains(task.WaitingFor, c.Author) {
		return c, q.event(task, "commented", c.ID)
	}
	revoked, err := q.clearCommentReplies(task, mentions)
	if err != nil {
		return c, err
	}
	for _, recipient := range mentions {
		if recipient.Name != "" && recipient.Instance == "" {
			c.Unresolved = append(c.Unresolved, recipient.Name)
			continue
		}
		if err = q.invite(task, c, recipient); err != nil {
			return c, err
		}
		if !terminal(task.Category) {
			if err = q.requestReply(c, recipient); err != nil {
				return c, err
			}
		}
	}
	updated, err := q.finishReplies(task, revoked)
	if err != nil {
		return c, err
	}
	if updated.Version != task.Version || !slices.Equal(updated.Access, task.Access) {
		if _, err = encodeResult(updated, writeReserve); err != nil {
			return c, err
		}
	}
	return c, q.event(updated, "commented", c.ID)
}

func clipped(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for !utf8.RuneStart(s[limit-3]) {
		limit--
	}
	return s[:limit-3] + "..."
}

func (q *transaction) invite(task Task, c Comment, recipient Actor) error {
	if recipient.Instance != "" {
		if err := q.changeMember("access", "key", task.Key, "add", recipient); err != nil {
			return err
		}
	}
	subject := clipped(task.Key+" "+task.Title, 256)
	body := fmt.Sprintf("%s comment #%d by %s:\n%s", task.Key, c.ID, c.Author, c.Text)
	return q.enqueue(Delivery{
		ID: "mention_" + uuid.NewString(), Kind: "mention", Key: task.Key,
		Name: recipient.Name, Instance: recipient.Instance, Subject: subject, Text: clipped(body, (32<<10)-len(subject)),
	})
}

func (q *transaction) event(task Task, kind string, comment int64) error {
	d := Delivery{ID: "event_" + uuid.NewString(), Kind: "event", Key: task.Key, Subject: "tasks." + kind}
	payload := map[string]any{"id": d.ID, "key": task.Key, "version": task.Version}
	if comment != 0 {
		payload["comment_id"] = comment
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	d.Text = string(data)
	return q.enqueue(d)
}

func (q *transaction) enqueue(d Delivery) error {
	_, err := q.Insert("deliveries").Prepared(true).Rows(d).OnConflict(goqu.DoNothing()).Executor().ExecContext(q.ctx)
	return err
}

func (s *Store) Pending(ctx context.Context) ([]Delivery, error) {
	pending := []Delivery{}
	err := goqu.New("sqlite3", s.DB).From("deliveries").Prepared(true).Where(goqu.Ex{"sent": 0}).Order(goqu.C("id").Asc()).ScanStructsContext(ctx, &pending)
	return pending, err
}

func (s *Store) Ack(ctx context.Context, id string) error {
	_, err := goqu.New("sqlite3", s.DB).Update("deliveries").Prepared(true).
		Set(goqu.Record{"sent": 1}).Where(goqu.Ex{"id": id}).Executor().ExecContext(ctx)
	return err
}

func (s *Store) Valid(ctx context.Context, d Delivery) (bool, error) {
	tx, err := s.begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	q := transaction{tx, ctx, Actor{Name: d.Name, Instance: d.Instance}, nil}
	var present bool
	_, err = tx.From("deliveries").Prepared(true).Select(goqu.V(1)).Where(goqu.Ex{"id": d.ID, "sent": 0}).ScanValContext(ctx, &present)
	if err != nil || !present || d.Instance == "" {
		return present, err
	}
	if d.Kind == "subtasks" {
		var valid bool
		_, err = tx.From("waiting").Prepared(true).Select(goqu.V(1)).Join(goqu.T("tasks"), goqu.On(goqu.I("tasks.key").Eq(goqu.I("waiting.key")))).Where(goqu.Ex{"waiting.key": d.Key, "ready": 1, "instance": d.Instance, "status": "waiting_subtasks"}).ScanValContext(ctx, &valid)
		return valid, err
	}
	return q.canComment(d.Key)
}

func (q *transaction) canComment(key string) (bool, error) {
	var ok bool
	_, err := q.visible().Select(goqu.V(1)).Where(goqu.Ex{"t.key": key}, goqu.C("power").Gte(2)).ScanValContext(q.ctx, &ok)
	return ok, err
}

// Revocation cancels the queued letter even if a later comment invites the same agent again.
func (q transaction) cancelRevoked() error {
	var pending []Delivery
	if err := q.From("deliveries").Prepared(true).Where(goqu.Ex{"sent": 0, "kind": "mention"}, goqu.C("instance").Neq("")).ScanStructsContext(q.ctx, &pending); err != nil {
		return err
	}
	for _, d := range pending {
		q.actor = Actor{Name: d.Name, Instance: d.Instance}
		valid, err := q.canComment(d.Key)
		if err != nil {
			return err
		}
		if !valid {
			if _, err = q.Delete("deliveries").Prepared(true).Where(goqu.Ex{"id": d.ID}).Executor().ExecContext(q.ctx); err != nil {
				return err
			}
		}
	}
	return nil
}
