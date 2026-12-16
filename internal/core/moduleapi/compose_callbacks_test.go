package moduleapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestComposeCallbacksRequirePrivateProvider(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	const grant = modproto.PermComposeCallbacks
	trusted := callbackToken(t, reg, "compose", grant)
	missing := callbackToken(t, reg, "compose")
	disk, err := reg.Mint(modulehost.Identity{Name: "compose", Bundled: true, Protocol: 2, Permissions: []string{grant}})
	if err != nil {
		t.Fatal(err)
	}
	// Isolate dispatch from manifest admission, which already rejects this grant.
	other := readToken(t, reg, "images.latest")
	id, _ := reg.Resolve(other)
	id.Permissions[0] = grant
	a := New(Config{Tokens: reg})
	defer a.StopOperations()
	private := a.PrivateHandler()
	for _, path := range []string{"compose/team/snapshot", "compose/setup/claim"} {
		check := func(h http.Handler, tok string, want int) {
			t.Helper()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, callbackRequest(t, path, tok, "{}"))
			if w.Code != want {
				t.Fatalf("%s returned %d, want %d", path, w.Code, want)
			}
		}
		check(a, trusted, 404)
		check(private, disk, 403)
		check(private, other, 403)
		check(private, missing, 403)
		check(private, trusted, 503) // trusted, but no service configured
		revoked := callbackToken(t, reg, "compose", grant)
		reg.Revoke(revoked)
		check(private, revoked, 401)
	}
	t.Run("lifetime", func(t *testing.T) {
		for _, tc := range []struct {
			path string
			want int
		}{
			{"compose/team/snapshot", http.StatusUnauthorized},
			{"compose/setup/claim", http.StatusOK}, // a committed change stays acknowledged
		} {
			tok := callbackToken(t, reg, "compose", modproto.PermComposeCallbacks)
			p := composeProbe{revoke: func(ctx context.Context) {
				reg.Revoke(tok)
				if ctx.Err() != context.Canceled {
					t.Errorf("%s still active after revocation", tc.path)
				}
			}}
			a := New(Config{Tokens: reg, Private: bundled.PrivateHandlers{Team: p, Setup: p}})
			t.Cleanup(a.StopOperations)
			check := func(body string, want int) {
				t.Helper()
				w := httptest.NewRecorder()
				a.PrivateHandler().ServeHTTP(w, callbackRequest(t, tc.path, tok, body))
				if strings.Contains(w.Body.String(), "stale") || strings.Contains(w.Body.String(), `"claimed":true`) != (want == http.StatusOK) {
					t.Errorf("%s unexpected reply: %s", tc.path, w.Body)
				}
				if w.Code != want {
					t.Errorf("%s returned %d, want %d: %s", tc.path, w.Code, want, w.Body)
				}
			}
			check(`{"unknown":true}`, http.StatusBadRequest)
			check("{}", tc.want)
			check("{}", http.StatusUnauthorized)
		}
	})
}

type composeProbe struct {
	bundled.TeamCallbacks
	bundled.SetupCallbacks
	revoke func(context.Context)
}

func (p composeProbe) TeamSnapshot(ctx context.Context, _ modproto.TeamSnapshotRequest) (modproto.TeamSnapshotResult, error) {
	p.revoke(ctx)
	return modproto.TeamSnapshotResult{Lead: "stale"}, nil
}

func (p composeProbe) SetupClaim(ctx context.Context) (modproto.SetupClaimResult, error) {
	p.revoke(ctx)
	return modproto.SetupClaimResult{Claimed: true}, nil
}
