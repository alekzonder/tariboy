package cli_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/client"
)

func mustCall(t *testing.T, c *client.Client, method, route string, body any) map[string]any {
	t.Helper()
	raw, err := c.Call(method, route, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, route, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode %s %s: %v", method, route, err)
	}
	return m
}

func TestGroupCommandsAndGroupMail(t *testing.T) {
	t.Parallel()
	_, c := startIsolatedDaemon(t)
	source := t.TempDir()
	if err := os.WriteFile(source+"/Tariboyfile.yaml", []byte("schema_version: 2\nplugins: []\nskills: []\nprompts: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create a group with a lead.
	mustCall(t, c, "POST", "/api/groups", map[string]any{"name": "research", "lead": "scout"})

	// Build the image the group agents run, then run two members.
	mustCall(t, c, "POST", "/api/images/build", map[string]any{
		"name": "stub", "tag": "latest", "path": source, "wait": true,
	})
	mustCall(t, c, "POST", "/api/agents", map[string]any{
		"image": "stub:latest", "name": "scout", "group": "research", "loop": false})
	mustCall(t, c, "POST", "/api/agents", map[string]any{
		"image": "stub:latest", "name": "writer", "group": "research", "loop": false})

	// The group reports both members and the lead.
	insp := mustCall(t, c, "GET", "/api/groups/research", map[string]string{})
	if insp["lead"] != "scout" {
		t.Fatalf("group lead = %v", insp["lead"])
	}
	if members, _ := insp["members"].([]any); len(members) != 2 {
		t.Fatalf("group members = %v", insp["members"])
	}

	// The member view carries the group assignment.
	scout := mustCall(t, c, "GET", "/api/agents/scout", map[string]string{})
	if scout["group"] != "research" {
		t.Fatalf("scout group = %v", scout["group"])
	}

	// A letter to group:research reaches every member, one row each.
	sent := mustCall(t, c, "POST", "/api/mail", map[string]any{"to": "group:research", "text": "hi team"})
	if letters, _ := sent["letters"].([]any); len(letters) != 2 {
		t.Fatalf("group letter = %v; want one letter per member", sent)
	}

	// Assign an ungrouped agent in, then leave — the command surface round-trips.
	mustCall(t, c, "POST", "/api/agents", map[string]any{
		"image": "stub:latest", "name": "loner", "loop": false})
	mustCall(t, c, "POST", "/api/groups/research/assign", map[string]any{"agent": "loner"})
	if a := mustCall(t, c, "GET", "/api/agents/loner", map[string]string{}); a["group"] != "research" {
		t.Fatalf("assign did not persist: %v", a["group"])
	}
}
