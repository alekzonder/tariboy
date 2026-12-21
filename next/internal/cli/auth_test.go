package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestContextSelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	run := func(command string, success bool) string {
		t.Helper()
		var b bytes.Buffer
		err := Run(t.Context(), strings.Fields("--json "+command), strings.NewReader(""), &b, &b)
		if (err == nil) != success || strings.Contains(b.String(), "PRIVATE") || err != nil && strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal(command, b.String(), err)
		}
		return b.String()
	}
	run("context use root", true)
	if !strings.Contains(run("context show", true), "root") {
		t.Fatal("missing saved choice")
	}
	t.Setenv("TARIBOY_CONTEXT", "missing")
	run("context show", false)
	if !strings.Contains(run("--context local context show", true), "local") {
		t.Fatal("flag did not override env")
	}
	run("context delete ../root", false)
	run("--context missing daemon start", false)
	t.Setenv("TARIBOY_URL", "https://PRIVATE@localhost")
	run("--context root agent list", false)
	run("context use ../x", false)
	run("cert csr --out "+home+"/csr", true)
	st, err := os.Stat(home + "/csr/client.key")
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	run("cert csr --out "+home+"/csr", false)
}
