package modulehost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

func TestAgentReferencePermission(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const manifest = `{"name":"pools","version":"1","protocol_version":2,"exec":"pools","permissions":["agents.references"]}`
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	h := NewHost(HostConfig{ModulesDir: t.TempDir(), Store: NewStore(storetest.Open(t), time.Now), ModulesOff: true})
	t.Cleanup(h.StopAll)
	for _, bundled := range []bool{false, true} {
		_, err := h.install(dir, installOptions{bundled: bundled})
		var ue api.UserError
		if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != 403 || !strings.Contains(ue.Msg, "agents.references") {
			t.Errorf("bundled=%v: got %v, want 403 permission_denied naming agents.references", bundled, err)
		}
	}
}
