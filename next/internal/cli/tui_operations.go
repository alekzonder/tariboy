package cli

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
)

func (m *workspace) startImageForm(key string) tea.Cmd {
	m.pages = m.pages[:len(m.pages)-1]
	return m.form(key, nil)
}

func (m *workspace) operationReceipt(key string, data []byte) tea.Cmd {
	var start struct {
		ID int64 `json:"operation_id"`
	}
	if json.Unmarshal(data, &start) != nil || start.ID <= 0 {
		return m.showText(key, "Operation ID unavailable. Check Operations before retrying.")
	}
	id := strconv.FormatInt(start.ID, 10)
	params := map[string]string{"id": id}
	status := m.inspectAction("operation inspect", params)
	logs := m.inspectAction("operation logs", params)
	status.label, logs.label = actionLabels[status.label], actionLabels[logs.label]
	parent := m.top()
	m.menu("Operation #"+id+" · "+key, []choice{status, logs})
	if key != "image build" && key != "image pull" || parent == nil || parent.form == nil || parent.form.options.command != "image list" {
		return nil
	}
	receipt := m.top()
	receipt.items[0].detail = "Auto-select when ready · Esc to leave the job running"
	return m.checkImage(parent, receipt, start.ID, 0)
}

func (m *workspace) checkImage(parent, receipt *page, id int64, delay time.Duration) tea.Cmd {
	run := m.runner("operation inspect", []string{"--id=" + strconv.FormatInt(id, 10)}, true)
	return tea.Tick(delay, func(time.Time) tea.Msg {
		data, err := run()
		var job struct {
			ID     int64
			Status string
			Result core.Image
		}
		if err == nil {
			err = json.Unmarshal(data, &job)
		}
		return apply(func() tea.Cmd {
			if !slices.Contains(m.pages, receipt) {
				return nil
			}
			if err != nil || job.ID != id {
				receipt.items[0].detail = "Status unavailable · check before retrying"
				return nil
			}
			if job.Status == "running" || job.Status == "queued" {
				return m.checkImage(parent, receipt, id, time.Second)
			}
			receipt.items[0].detail = job.Status + " · Esc returns to the form"
			if job.Status == "succeeded" && job.Result.Digest != "" {
				parent.form.chooseValue(parent, job.Result.Name+"@sha256:"+job.Result.Digest)
				if m.top() == receipt && !receipt.side {
					m.pages = m.pages[:len(m.pages)-1]
					m.notice = "Image ready · " + job.Result.Name
					return parent.form.input.Focus()
				}
			}
			return nil
		})
	})
}
