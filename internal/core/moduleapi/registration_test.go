package moduleapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestRegistrationAdmission(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, empty, body string
		size              int
	}{
		{"ai/limits", `{"limits":[]}`, `{"limits":[{"id":"task","label":"task_id","values":["T"],"limit_usd":1,"message":"spent","scope":"task"}]}`, 16 << 20},
		{"mail/addresses", `{"addresses":[]}`, `{"addresses":["queue:T"]}`, 4 << 20},
	} {
		t.Run(tc.path, func(t *testing.T) {
			st := storetest.Open(t)
			reg := modulehost.NewTokenRegistry(nil)
			token, err := reg.Mint(moduleapitest.TasksIdentity())
			if err != nil {
				t.Fatal(err)
			}
			api := moduleapi.New(moduleapi.Config{Tokens: reg, Addresses: mail.New(st, time.Now, nil), AI: moduleapi.NewAI(ailimits.New(st), nil)})
			put := func(body string) int {
				r := httptest.NewRequest("PUT", modproto.APIPrefix+tc.path, strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer "+token)
				r.ContentLength = -1
				w := httptest.NewRecorder()
				api.ServeHTTP(w, r)
				return w.Code
			}
			exact := tc.empty + strings.Repeat(" ", tc.size-len(tc.empty))
			if code := put(exact); code != 200 {
				t.Fatalf("at body bound = %d", code)
			}
			if code := put(exact + " "); code != 413 {
				t.Errorf("over body bound = %d", code)
			}
			conn, err := st.DB.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			waits := st.DB.Stats().WaitCount
			done := make(chan int, 1)
			go func() { done <- put(tc.body) }()
			if !testutil.WaitFor(5*time.Second, func() bool { return st.DB.Stats().WaitCount > waits }) {
				t.Fatal("PUT did not wait for writer")
			}
			reg.Revoke(token)
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case code := <-done:
				if code != 401 {
					t.Errorf("revoked while waiting = %d", code)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("PUT blocked")
			}
			var n int
			if err := st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM ai_limits)+(SELECT COUNT(*) FROM mail_addresses)`).Scan(&n); err != nil || n != 0 {
				t.Errorf("stale registration committed: %d %v", n, err)
			}
		})
	}
}

func TestRegistrationBounds(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	reg := modulehost.NewTokenRegistry(nil)
	token, err := reg.Mint(moduleapitest.TasksIdentity())
	if err != nil {
		t.Fatal(err)
	}
	api := moduleapi.New(moduleapi.Config{Tokens: reg, Addresses: mail.New(st, time.Now, nil), AI: moduleapi.NewAI(ailimits.New(st), nil)})
	// Keep the full database writes outside the SDK deadline under -race.
	put := func(route string, body any, want int) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("PUT", modproto.APIPrefix+route, bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s = %d %s", route, w.Code, w.Body)
		}
	}
	addresses := make([]string, 10001)
	limits := make([]modproto.AILimit, 10001)
	for i := range addresses {
		addresses[i] = fmt.Sprintf("queue:Q%d", i)
		limits[i] = limit(fmt.Sprintf("task:%d", i), 1, "a")
	}
	put("mail/addresses", modproto.MailAddressesRequest{Addresses: addresses[:10000]}, 200)
	put("mail/addresses", modproto.MailAddressesRequest{Addresses: addresses}, 400)
	put("ai/limits", modproto.AILimitsRequest{Limits: limits[:10000]}, 200)
	put("ai/limits", modproto.AILimitsRequest{Limits: limits}, 400)
	tooMany := make([]string, 100001)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("T-%d", i)
	}
	for _, values := range [][]string{{""}, {strings.Repeat("a", 129)}, tooMany} {
		put("ai/limits", modproto.AILimitsRequest{Limits: []modproto.AILimit{limit("task", 1, values...)}}, 400)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM ai_limits)+(SELECT COUNT(*) FROM mail_addresses)`).Scan(&n); err != nil || n != 20000 {
		t.Errorf("replacement lost rows: %d %v", n, err)
	}
}

func TestTasksRemovalRetiredAddressWrites(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"POST", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			st := storetest.Open(t)
			reg := modulehost.NewTokenRegistry(nil)
			token, err := reg.Mint(moduleapitest.TasksIdentity())
			if err != nil {
				t.Fatal(err)
			}
			api := moduleapi.New(moduleapi.Config{Tokens: reg, Addresses: mail.New(st, time.Now, nil)})
			path := modproto.APIPrefix + "mail/addresses"
			if method == "DELETE" {
				path += "/queue:NEW"
			}
			r := httptest.NewRequest(method, path, strings.NewReader(`{"address":"queue:OLD"}`))
			r.Header.Set("Authorization", "Bearer "+token)
			conn, err := st.DB.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			waits := st.DB.Stats().WaitCount
			done := make(chan int, 1)
			go func() { w := httptest.NewRecorder(); api.ServeHTTP(w, r); done <- w.Code }()
			if !testutil.WaitFor(5*time.Second, func() bool { return st.DB.Stats().WaitCount > waits }) {
				t.Fatal("request did not wait for writer")
			}
			reg.Revoke(token)
			if _, err := reg.Mint(moduleapitest.TasksIdentity()); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(t.Context(), `DELETE FROM mail_addresses WHERE module='tasks';
   DELETE FROM mail_address_cursors WHERE module='tasks';
   INSERT INTO mail_addresses VALUES ('queue:NEW','tasks','now');
   INSERT INTO mail_address_cursors VALUES ('tasks',42)`); err != nil {
				t.Fatal(err)
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case code := <-done:
				if code != 401 {
					t.Errorf("retired request = %d, want 401", code)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("blocked")
			}
			var addr string
			var cursor int
			if err := st.DB.QueryRow(`SELECT group_concat(address),delivered_seq FROM mail_addresses JOIN mail_address_cursors USING(module) WHERE module='tasks'`).Scan(&addr, &cursor); err != nil || addr != "queue:NEW" || cursor != 42 {
				t.Fatalf("new registration changed: %q, %d, %v", addr, cursor, err)
			}
		})
	}
}
