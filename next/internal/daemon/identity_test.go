package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
)

func TestIdentityScope(t *testing.T) {
	load := func(base string) string {
		t.Helper()
		lock, err := config.LockBase(base)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		id, err := installationID(base)
		if err != nil {
			t.Fatal(err)
		}
		d := instance{runtime: &core.Runtime{}, installation: id}
		s, err := d.endpoint(transport.Access{Kind: transport.Local}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		req := httptest.NewRequest("POST", "http://localhost/rpc", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"daemon.identity","params":{}}`))
		req.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		var reply struct{ Result api.OperatorIdentity }
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Result.InstallationID != id || reply.Result.PrincipalID != "local" {
			t.Fatal("wrong local profile", w.Body.String(), err)
		}
		return id
	}
	base := t.TempDir()
	first := load(base)
	if first == "" || first != load(base) || first == load(t.TempDir()) {
		t.Fatal("installation must persist across lock acquisitions and differ across bases")
	}
	path := filepath.Join(base, "installation.id")
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0600 {
		t.Fatal("expected a private regular file", info, err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := installationID(base); err == nil {
		t.Fatal("accepted world-readable installation ID")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := installationID(base); err == nil {
		t.Fatal("accepted or replaced damaged installation ID")
	}
}
