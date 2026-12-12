package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// deliver posts one letter to the module's POST /deliver as the plugin host
// does and returns the status.
func deliver(t *testing.T, h http.Handler, l modproto.Letter) int {
	t.Helper()
	body, err := json.Marshal(modproto.DeliverRequest{Letter: l})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/deliver", bytes.NewReader(body)))
	return rec.Code
}

// positionRoom is a Mailroom that knows only the core's position; the
// module's other mail calls are not made here.
type positionRoom struct{ tasks.Mailroom }

func (positionRoom) MailPosition(context.Context) (int64, error)  { return 0, nil }
func (positionRoom) AddMailAddress(context.Context, string) error { return nil }

// TestDeliverRouteAppliesATrigger: a letter to a queue posted to the
// module's /deliver creates the task its trigger makes; the same letter
// posted again creates nothing; a letter whose trigger cannot be applied
// answers an error, so the core delivers it again.
func TestDeliverRouteAppliesATrigger(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	svc := tasks.NewService(st.DB, "customer", nil)
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	svc.SetMailroom(positionRoom{})
	h := New(Config{Version: "0.200.0", Control: svc, Letters: svc}).Handler()
	mustCall(t, h, "tasks.queue.create", map[string]any{"prefix": "OPS", "name": "Ops"})
	mustCall(t, h, "tasks.queue.trigger.create", map[string]any{"queue": "OPS", "pattern": "plugin:*", "action": "create_task"})
	letter := modproto.Letter{ID: "m-1", Seq: 1, From: "plugin:metrics", To: "queue:OPS", Kind: "alert",
		Subject: "disk full", Body: "on db-1", Data: map[string]any{}, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for range 2 {
		if code := deliver(t, h, letter); code != http.StatusOK {
			t.Fatalf("deliver = %d; want 200", code)
		}
	}
	page, err := svc.ListTasks(context.Background(), tasks.CustomerActor("customer"), tasks.ListFilter{Queue: "OPS"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tasks) != 1 || page.Tasks[0].Title != "disk full" {
		t.Fatalf("tasks = %+v; want one titled by the letter", page.Tasks)
	}
	// A letter to a queue without a trigger does nothing and is accepted.
	if code := deliver(t, h, modproto.Letter{ID: "m-2", Seq: 2, From: "plugin:metrics", To: "queue:NONE", Kind: "alert",
		CreatedAt: letter.CreatedAt}); code != http.StatusOK {
		t.Fatalf("deliver to a queue without triggers = %d; want 200", code)
	}
	// A letter the module cannot apply is refused, so the core keeps it.
	if code := deliver(t, h, modproto.Letter{ID: "m-3", Seq: 3, To: "queue:OPS", CreatedAt: letter.CreatedAt}); code/100 == 2 {
		t.Fatalf("deliver of a letter without a sender = %d; want an error", code)
	}
}
