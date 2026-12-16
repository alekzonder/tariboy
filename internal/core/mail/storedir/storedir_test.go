package storedir

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

func TestDirectoryReadsTheDaemonTables(t *testing.T) {
	st := storetest.Open(t)
	as := agent.NewStore(st)
	for _, a := range []agent.Agent{{Name: "lead", ImageRef: "i:latest"}, {Name: "solo", ImageRef: "i:latest"}} {
		if err := as.Create(a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`INSERT INTO modules(name) VALUES ('telegram')`); err != nil {
		t.Fatal(err)
	}
	d := New(st, "customer")
	if ok, err := d.AgentExists("lead"); err != nil || !ok {
		t.Fatalf("lead exists = %v, %v", ok, err)
	}
	if ok, err := d.AgentExists("ghost"); err != nil || ok {
		t.Fatalf("ghost exists = %v, %v", ok, err)
	}
	if n, err := d.InboxCap("solo"); err != nil || n != 100 {
		t.Fatalf("solo inbox cap = %d, %v; want the default 100", n, err)
	}
	if ok, _ := d.ModuleInstalled("telegram"); !ok {
		t.Fatal("telegram is installed")
	}
}

func TestModuleReceivesMailNeedsEnabledSink(t *testing.T) {
	st := storetest.Open(t)
	for _, q := range []string{
		`INSERT INTO modules(name, mail, enabled) VALUES ('telegram', '{"send":true,"receive":true}', 1)`,
		`INSERT INTO modules(name, mail, enabled) VALUES ('paused', '{"send":true,"receive":true}', 0)`,
		`INSERT INTO modules(name, mail, enabled) VALUES ('metrics', '{"send":true,"receive":false}', 1)`,
	} {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d := New(st, "customer")
	for name, want := range map[string]bool{"telegram": true, "paused": false, "metrics": false, "ghost": false} {
		if got, err := d.ModuleReceivesMail(name); err != nil || got != want {
			t.Fatalf("ModuleReceivesMail(%s) = %v, %v; want %v", name, got, err, want)
		}
	}
	if ok, _ := d.ModuleInstalled("paused"); !ok {
		t.Fatal("a disabled module is still installed")
	}
}

func TestDirectoryInstantSenders(t *testing.T) {
	st := storetest.Open(t)
	as := agent.NewStore(st)
	for _, a := range []agent.Agent{{Name: "dev1", ImageRef: "i:latest"}, {Name: "solo", ImageRef: "i:latest"}} {
		if err := as.Create(a); err != nil {
			t.Fatal(err)
		}
	}
	d := New(st, "customer")
	if s, set, err := d.InstantSenders("dev1"); err != nil || set || s != nil {
		t.Fatalf("unset senders = %v, %v, %v", s, set, err)
	}
	if err := as.SetMailInstantSenders("dev1", []string{}); err != nil {
		t.Fatal(err)
	}
	if s, set, err := d.InstantSenders("dev1"); err != nil || !set || len(s) != 0 {
		t.Fatalf("empty senders = %v, %v, %v", s, set, err)
	}
	if err := as.SetMailInstantSenders("dev1", []string{"agent:solo"}); err != nil {
		t.Fatal(err)
	}
	if s, set, _ := d.InstantSenders("dev1"); !set || len(s) != 1 || s[0] != "agent:solo" {
		t.Fatalf("senders = %v, %v", s, set)
	}
	if err := as.SetMailInstantSenders("dev1", nil); err != nil {
		t.Fatal(err)
	}
	if _, set, _ := d.InstantSenders("dev1"); set {
		t.Fatal("reset senders are still set")
	}
	var _ mail.InstantDirectory = d
}
