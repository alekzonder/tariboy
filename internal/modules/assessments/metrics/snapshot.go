package metrics

import (
	"context"
	"errors"
	"slices"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

func (r *Reader) readSnapshot(ctx context.Context, req taskproto.MetricsSnapshotRequest) (taskproto.MetricsSnapshotResponse, error) {
	snapshot, err := r.snapshots.MetricsSnapshot(ctx, req)
	if err != nil {
		return taskproto.MetricsSnapshotResponse{}, err
	}
	if snapshot.Tasks == nil || snapshot.Workflows == nil {
		return taskproto.MetricsSnapshotResponse{}, errors.New("metrics snapshot requires tasks and workflows arrays")
	}
	if req.Key != "" && len(snapshot.Tasks) > 1 {
		return taskproto.MetricsSnapshotResponse{}, errors.New("metrics snapshot returned multiple tasks for one key")
	}
	for _, task := range snapshot.Tasks {
		if task.ID <= 0 || task.Key == "" || task.Aliases == nil || task.Visits == nil || task.Changes == nil {
			return taskproto.MetricsSnapshotResponse{}, errors.New("metrics snapshot task requires a positive ID, key, and aliases, visits and changes arrays")
		}
		if req.Key != "" && task.Key != req.Key && !slices.Contains(task.Aliases, req.Key) {
			return taskproto.MetricsSnapshotResponse{}, errors.New("metrics snapshot task does not match the requested key")
		}
	}
	return snapshot, nil
}

func snapshotData(snapshot taskproto.MetricsSnapshotResponse) *data {
	d := &data{
		tasks:     make(map[int64]*taskRec, len(snapshot.Tasks)),
		keys:      make(map[string]int64, len(snapshot.Tasks)),
		workflows: make(map[string]wfVer, len(snapshot.Workflows)),
	}
	for _, v := range snapshot.Workflows {
		d.workflows[v.Digest] = wfVer{name: v.Name, version: v.Version, digest: v.Digest}
	}
	for _, row := range snapshot.Tasks {
		t := &taskRec{
			id: row.ID, key: row.Key, title: row.Title, status: row.Status, customer: row.Customer,
			wfDigest: row.WorkflowDigest, startedAt: row.StartedAt, completedAt: row.CompletedAt,
			questions: row.CustomerQuestions, scores: map[string][]int64{},
		}
		for _, v := range row.Visits {
			t.visits = append(t.visits, visit{
				status: v.Status, outcome: v.Outcome, digest: v.WorkflowDigest,
				entered: parseTime(v.EnteredAt), left: parseTime(v.LeftAt), rejected: v.RejectedRequests,
			})
		}
		for _, c := range row.Changes {
			t.changes = append(t.changes, statusChange{status: c.Status, at: parseTime(c.CreatedAt)})
		}
		d.tasks[t.id], d.keys[t.key] = t, t.id
	}
	for _, row := range snapshot.Tasks {
		for _, key := range row.Aliases {
			if _, ok := d.keys[key]; !ok {
				d.keys[key] = row.ID
			}
		}
	}
	return d
}
