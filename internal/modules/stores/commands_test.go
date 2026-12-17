package stores

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func checkCommandManifest(t *testing.T, commands []modproto.Command) {
	t.Helper()
	want := []struct{ path, method, route, schema string }{
		{"store.add", "POST", "/api/stores", "StoreView"},
		{"store.list", "GET", "/api/stores", "StoreView"},
		{"store.show", "GET", "/api/stores/{name}", "StoreDetail"},
		{"store.refresh", "POST", "/api/stores/{name}/refresh", "StoreDetail"},
		{"store.auto", "POST", "/api/stores/{name}/auto", "StoreDetail"},
		{"store.ref", "POST", "/api/stores/{name}/ref", "StoreDetail"},
		{"store.remove", "DELETE", "/api/stores/{name}", "StoreRemoveResult"},
	}
	if len(commands) != len(want) {
		t.Fatalf("got %d commands, want %d", len(commands), len(want))
	}
	for i, w := range want {
		c := commands[i]
		schema := map[string]any{"$ref": "#/components/schemas/" + w.schema}
		if w.path == "store.list" {
			schema = map[string]any{"type": "array", "items": schema}
		}
		if c.Path != w.path || c.CLIHidden || c.HTTP == nil || c.HTTP.Method != w.method || c.HTTP.Path != w.route ||
			!reflect.DeepEqual(c.ResultSchema, schema) || c.Schemas[w.schema] == nil {
			t.Fatalf("command %d: %+v, want %+v", i, c, w)
		}
	}
}

func commandModule(t *testing.T, core *autoCore) http.Handler {
	t.Helper()
	m := New("1.2.3", t.TempDir())
	env := modkit.Env{Workdir: t.TempDir(), Core: core}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, env) }()
	select {
	case <-m.Ready():
	case err := <-done:
		cancel()
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return m.Handler()
}

func commandResult[T any](t *testing.T, h http.Handler, name, params string) T {
	t.Helper()
	body := moduleCall(t, h, "POST", "/commands/store."+name, `{"params":`+params+`}`, 200)
	var result T
	if err := modproto.DecodeServiceResult([]byte(body), &result); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	return result
}

func commandFailure(t *testing.T, h http.Handler, name, params string, status int, code string) *modproto.ServiceError {
	t.Helper()
	body := moduleCall(t, h, "POST", "/commands/store."+name, `{"params":`+params+`}`, status)
	e, ok := modproto.DecodeServiceError([]byte(body), status).(*modproto.ServiceError)
	if !ok || e.Code != code || e.Msg == "" {
		t.Fatalf("%s: want %s, got %s", name, code, body)
	}
	return e
}

func TestCatalogCommands(t *testing.T) {
	t.Parallel()
	h := commandModule(t, &autoCore{})
	const team = `{"name":"team"}`
	for _, name := range []string{"show", "refresh", "auto"} {
		commandFailure(t, h, name, team, 404, "store_not_found")
	}
	if got := commandResult[[]storeproto.Registration](t, h, "list", "{}"); got == nil || len(got) != 0 {
		t.Fatalf("empty list = %#v", got)
	}
	root := t.TempDir()
	add := fmt.Sprintf(`{"name":"team","source":%q}`, root)
	want := storeproto.Registration{Name: "team", Source: root, Path: root}
	if got := commandResult[storeproto.Registration](t, h, "add", add); got != want {
		t.Fatalf("add = %+v, want %+v", got, want)
	}
	commandFailure(t, h, "add", add, 409, "store_exists")
	if got := commandResult[[]storeproto.Registration](t, h, "list", "{}"); !slices.Equal(got, []storeproto.Registration{want}) {
		t.Fatalf("list = %+v", got)
	}
	empty := commandResult[stores.Detail](t, h, "show", team)
	if empty.Images == nil || empty.Workflows == nil || empty.Auto.Images == nil || empty.Auto.Results == nil ||
		len(empty.Images)+len(empty.Workflows)+len(empty.Auto.Images)+len(empty.Auto.Results) != 0 {
		t.Fatalf("empty detail = %#v", empty)
	}
	for _, name := range []string{"one", "two"} {
		sourceFile(t, filepath.Join(root, "images", name, "Tariboyfile.yaml"), "schema_version: 2\nimage_version: 2.0.0\ncapabilities: []\nprompts: []\n")
	}
	got := commandResult[stores.Detail](t, h, "refresh", team)
	if len(got.Images) != 2 || got.Images[1].Name != "two" || !got.Images[1].UpdateNeeded {
		t.Fatalf("refresh = %+v", got)
	}
	for _, images := range []string{`["two"," one ",""]`, `"two, one,"`} {
		got = commandResult[stores.Detail](t, h, "auto", `{"name":"team","interval":7,"image":`+images+`}`)
		if got.Auto.IntervalMinutes != 7 || !slices.Equal(got.Auto.Images, []string{"two", "one"}) {
			t.Fatalf("auto = %+v", got)
		}
	}
	got = commandResult[stores.Detail](t, h, "auto", team)
	if got.Auto.IntervalMinutes != 0 || got.Auto.Images == nil || len(got.Auto.Images) != 0 {
		t.Fatalf("reset = %+v", got)
	}
	commandFailure(t, h, "ref", `{"name":"team","ref":" main "}`, 400, "bad_store_ref")
	commandFailure(t, h, "ref", `{"name":"team","ref":""}`, 400, "bad_store")
}

func TestCommandRemoveFailure(t *testing.T) {
	t.Parallel()
	for _, fail := range []error{
		&modproto.ServiceError{Status: 409, Code: "marker_failed", Msg: "write failed", Data: map[string]any{"key": "marker"}},
		modkit.ErrStoreCallbackUnknown,
	} {
		var calls []modproto.StoreRemovedRequest
		h := commandModule(t, &autoCore{removed: func(_ context.Context, req modproto.StoreRemovedRequest) error {
			calls = append(calls, req)
			return fail
		}})
		root := t.TempDir()
		moduleCall(t, h, "POST", addPath, fmt.Sprintf(`{"name":"alias","source":%q,"ref":""}`, root+"/."), 200)
		const alias = `{"name":"alias"}`
		if want, ok := fail.(*modproto.ServiceError); ok {
			got := commandFailure(t, h, "remove", alias, want.Status, want.Code)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("callback failure = %+v, want %+v", got, want)
			}
		} else {
			commandFailure(t, h, "remove", alias, 500, "internal")
		}
		commandFailure(t, h, "remove", alias, 404, "store_not_found")
		if !slices.Equal(calls, []modproto.StoreRemovedRequest{{Name: "alias", Source: root}}) {
			t.Fatalf("callbacks = %+v", calls)
		}
		if _, err := os.Stat(root); err != nil {
			t.Fatalf("local directory lost: %v", err)
		}
	}
}

// Sequential because the catalog lock is process-wide.
func TestCommandRemoveSerializesSetupOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		calls := 0
		h := commandModule(t, &autoCore{removed: func(ctx context.Context, _ modproto.StoreRemovedRequest) error {
			calls++
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}})
		moduleCall(t, h, "POST", addPath, fmt.Sprintf(`{"name":"alias","source":%q,"ref":""}`, t.TempDir()), 200)
		remove := httptest.NewRecorder()
		go h.ServeHTTP(remove, moduleRequest("POST", "/commands/store.remove", `{"params":{"name":"alias"}}`))
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("callbacks = %d, response %s", calls, remove.Body)
		}
		setup := httptest.NewRecorder()
		go h.ServeHTTP(setup, moduleRequest("POST", readPath, `{"setup":true}`))
		synctest.Wait()
		if setup.Body.Len() != 0 {
			t.Errorf("setup ran during callback: %s", setup.Body)
		}
		status := moduleCall(t, h, "POST", readPath, `{"setup":false}`, 200)
		var result storeproto.CatalogReadResult
		if err := modproto.DecodeServiceResult([]byte(status), &result); err != nil || len(result.Registrations) != 0 {
			t.Fatalf("status during callback: %s", status)
		}
		if list := commandResult[[]storeproto.Registration](t, h, "list", "{}"); len(list) != 0 {
			t.Fatalf("still registered: %+v", list)
		}
		close(release)
		synctest.Wait()
		var removed struct{ Removed bool }
		if err := modproto.DecodeServiceResult(remove.Body.Bytes(), &removed); err != nil || !removed.Removed || calls != 1 {
			t.Fatalf("remove: %s, callbacks %d", remove.Body, calls)
		}
		if setup.Body.String() != status {
			t.Fatalf("setup after release: %s", setup.Body)
		}
	})
}
