package cli

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestModuleHostValidatesBeforeFiltering(t *testing.T) {
	t.Parallel()
	host := ModuleHost{}
	roots := map[string]bool{"items": true, "activity": true}
	help := map[string]string{"items": "Items", "items.tags": "Item tags", "ignored": "Ignored"}
	commands := []modproto.Command{
		{Path: "demo.items.tags.list", Summary: "List tags", Help: "Long help", CLIHidden: true,
			Args: []modproto.Arg{{Name: "all", Type: modproto.ArgBool, Flag: "show-all", Short: "a"}},
			HTTP: &modproto.HTTPRoute{Method: "GET", Path: "/api/tags"}},
		{Path: "demo.activity", Summary: "Activity", CLIHidden: true},
		{Path: "demo.ignored.list", Summary: "Ignored", Args: []modproto.Arg{{Name: "bad", Type: "unknown"}}},
	}
	if _, err := host.Commands("demo", commands, roots, help); err == nil || !strings.Contains(err.Error(), "demo.ignored.list") {
		t.Fatalf("invalid argument on omitted command: %v", err)
	}

	commands[2].Args = nil
	original := slices.Clone(commands)
	original[0].Args = slices.Clone(commands[0].Args)
	set, err := host.Commands("demo", commands, roots, help)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(commands, original) {
		t.Fatalf("input changed: %#v", commands)
	}
	want := []modproto.Command{original[1], original[0]}
	want[0].Path, want[0].CLIHidden = "activity", false
	want[1].Path, want[1].CLIHidden = "items.tags.list", false
	if got := set.Commands(); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %#v, want %#v", got, want)
	}
	tree := set.Tree()
	items, _ := tree["items"].(map[string]any)
	tags, _ := items["tags"].(map[string]any)
	if len(tree) != 2 || tree["activity"] == nil || items["summary"] != "Items" || tags["summary"] != "Item tags" || tags["list"] == nil {
		t.Fatalf("tree = %#v", tree)
	}
}
