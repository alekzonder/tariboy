package modulehost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestIdentityForModuleReadsManifest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(specManifest), 0o644); err != nil {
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

func TestAgentFieldIdentityComesFromManifest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	manifest := Manifest{
		Name: "tasks", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "run.sh",
		Permissions: []string{modproto.PermAgentsFields},
		AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := identityFor(Record{Name: "tasks", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(id.AgentFields, []string{modproto.AgentFieldCurrentGoalTaskKey}) {
		t.Fatalf("identity agent fields = %v", id.AgentFields)
	}
}

func TestIdentityForModuleWithoutManifestFails(t *testing.T) {
	t.Parallel()
	if _, err := identityFor(Record{Name: "x", ProtocolVersion: 2}, t.TempDir()); err == nil {
		t.Fatal("want an error for a missing module.json")
	}
}

func TestIdentityForModuleStaysProtocol1(t *testing.T) {
	t.Parallel()
	id, err := identityFor(Record{Name: "echo", ProtocolVersion: 1, Types: []string{"mail-source"}, Mail: MailCaps{Send: true}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if want := (Identity{Name: "echo", Send: true, Protocol: 1}); !reflect.DeepEqual(id, want) {
		t.Fatalf("identity = %+v", id)
	}
}

func TestAgentFieldMintClearsEmbeddedProvenance(t *testing.T) {
	t.Parallel()
	reg := NewTokenRegistry(nil)
	token, err := reg.Mint(Identity{Name: "tasks", Protocol: modproto.ProtocolV2, Bundled: true,
		Permissions: []string{modproto.PermAgentsFields},
		AgentFields: []string{modproto.AgentFieldCurrentGoalTaskKey}, trusted: true})
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := reg.Resolve(token); !ok || id.RequiresAgentIncarnation() {
		t.Fatal("ordinary mint must issue a process identity even when copied from embedded Tasks")
	}
}
