package modevents_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

const insertConfig = `INSERT INTO module_events(seq,type,agent,ts,data)
 VALUES (?, 'agent.config_changed','alice','2026-12-13T00:00:00.000000000Z',?)`
const change = `{"field":"goal_enabled","enabled":false,"goal_config_revision":9007199254740993}`

func TestGoalConfigRevisionExact(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	const seq = 1<<53 + 1
	if _, err := st.DB.Exec(insertConfig, seq, change); err != nil {
		t.Fatal(err)
	}
	log := modevents.New(st)
	rows, err := log.Read(t.Context(), seq-1, nil, 1, 0)
	if err != nil || len(rows) != 1 || rows[0].Data["goal_config_revision"] != json.Number("9007199254740993") {
		t.Errorf("log = %#v, %v", rows, err)
	}

	tokens := modulehost.NewTokenRegistry(nil)
	token, err := tokens.Mint(moduleapitest.TasksIdentity())
	if err != nil {
		t.Fatal(err)
	}
	api := moduleapi.New(moduleapi.Config{Events: log, Tokens: tokens})
	t.Cleanup(api.StopOperations)
	wire := make(chan []byte, 1)
	client := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		wire <- rec.Body.Bytes()
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}), token)
	events, err := client.Events(t.Context(), seq-1, nil, 0)
	if err != nil || len(events) != 1 || events[0].Seq != seq {
		t.Fatalf("events = %#v, %v", events, err)
	}
	if raw := <-wire; !bytes.Contains(raw, []byte(`"goal_config_revision":9007199254740993`)) {
		t.Errorf("wire = %s", raw)
	}
	if got := events[0].Data["goal_config_revision"]; got != json.Number("9007199254740993") {
		t.Errorf("revision = %#v (%T)", got, got)
	}
	if _, err := st.DB.Exec(insertConfig, seq+1, `{"field":"goal_enabled","enabled":false,"goal_config_revision":1,"goal_config_\u0072evision":2}`); err != nil {
		t.Fatal(err)
	}
	if rows, err := log.Read(t.Context(), seq, nil, 1, 0); err == nil || rows != nil {
		t.Fatalf("ambiguous stored revision = %#v, %v", rows, err)
	}
}

func TestGoalRetentionSequenceCeiling(t *testing.T) {
	t.Parallel()
	for _, last := range []int64{math.MaxInt64 - 1, math.MaxInt64} {
		st := storetest.Open(t)
		if _, err := st.DB.Exec(insertConfig, last, change); err != nil {
			t.Fatal(err)
		}
		core := moduleapitest.NewCore(t, st, nil, moduleapitest.TasksIdentity())
		empty := func() {
			t.Helper()
			if page, err := core.Events(t.Context(), last, nil, 0); err != nil || page == nil || len(page) != 0 {
				t.Errorf("current cursor %d = %#v, %v", last, page, err)
			}
		}
		empty()
		if page, err := core.Events(t.Context(), last-1, nil, 0); err != nil || len(page) != 1 || page[0].Seq != last {
			t.Fatalf("tail = %#v, %v", page, err)
		}
		if _, err := st.DB.Exec(`DELETE FROM module_events`); err != nil {
			t.Fatal(err)
		}
		empty()
		page, err := core.Events(t.Context(), last-1, nil, 0)
		var ce *modkit.CoreError
		if page != nil || !errors.As(err, &ce) {
			t.Fatalf("pruned tail %d = %#v, %v", last, page, err)
		}
		if last == math.MaxInt64 {
			if ce.Status != 500 || modkit.IsCursorExpired(err) || ce.FirstSeq != 0 {
				t.Errorf("unrepresentable first = %+v", ce)
			}
		} else if !modkit.IsCursorExpired(err) || ce.FirstSeq != math.MaxInt64 {
			t.Errorf("last representable first = %+v", ce)
		}
	}
}
