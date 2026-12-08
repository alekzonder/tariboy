package plugins

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestIdentityForModuleReadsManifest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(specManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := identityFor(Record{Name: "scripts", Version: "0.117.0", ProtocolVersion: modproto.ProtocolV2}, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := Identity{Name: "scripts", Send: true, Protocol: 2,
		Permissions:  []string{"mail.send", "agents.read", "agents.runtime", "events.read"},
		Senders:      []string{"system:scripts"},
		Events:       []string{"agent.removed"},
		LegacyTables: []string{"scripts", "script_runs", "script_result_outbox"}}
	if !reflect.DeepEqual(id, want) {
		t.Fatalf("identity = %+v, want %+v", id, want)
	}
}

func TestIdentityForModuleWithoutManifestFails(t *testing.T) {
	t.Parallel()
	if _, err := identityFor(Record{Name: "x", ProtocolVersion: 2}, t.TempDir()); err == nil {
		t.Fatal("want an error for a missing plugin.json")
	}
}

func TestIdentityForPluginStaysProtocol1(t *testing.T) {
	t.Parallel()
	id, err := identityFor(Record{Name: "echo", ProtocolVersion: 1, Types: []string{"mail-source"}, Mail: MailCaps{Send: true}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if want := (Identity{Name: "echo", Send: true, Protocol: 1}); !reflect.DeepEqual(id, want) {
		t.Fatalf("identity = %+v", id)
	}
}
