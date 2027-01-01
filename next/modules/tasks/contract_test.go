package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestModuleContracts(t *testing.T) {
	var reg rpckit.Registry
	c, err := new(server).registerServices(&reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Methods) != len(manifest.Commands)+1 || c.Version != "1.3.0" {
		t.Fatal(c.Version, len(c.Methods))
	}
	for _, m := range c.Methods {
		var p struct {
			Properties map[string]any
			Required   []string
		}
		if err := json.Unmarshal(m.Params, &p); err != nil || p.Properties["caller"] != nil || p.Properties["params"] != nil {
			t.Fatal(m.Name, string(m.Params), err)
		}
		switch m.Name {
		case "tasks.items.revision":
			if len(p.Properties) != 0 || m.Watch == nil || strings.Join(m.Watch.Events, ",") != "tasks.changed" {
				t.Fatal(m)
			}
		case "tasks.items.queues":
			if len(p.Properties) != 2 || p.Properties["limit"] == nil || len(p.Required) != 0 || !strings.Contains(string(m.Result), `"type":"array"`) || !strings.Contains(string(m.Result), `"prefix"`) {
				t.Fatal(string(m.Params), string(m.Result))
			}
		case "tasks.items.queue-create":
			if len(p.Required) != 1 || p.Required[0] != "queue" || !strings.Contains(string(m.Result), `"$ref":"#/$defs/Queue"`) {
				t.Fatal(string(m.Params), string(m.Result))
			}
		case "tasks.items.list":
			if p.Properties["waiting_for"] == nil || len(p.Required) != 0 || !strings.Contains(string(m.Result), `"waiting_for"`) {
				t.Fatal(string(m.Params), string(m.Result))
			}
		case "tasks.items.show":
			if !strings.Contains(string(m.Result), `"reply_requests"`) {
				t.Fatal(string(m.Result))
			}
		case "tasks.items.dismiss":
			if strings.Join(p.Required, ",") != "key,waiting_for,version" || !strings.Contains(string(m.Result), `"$ref":"#/$defs/Task"`) {
				t.Fatal(string(m.Params), string(m.Result))
			}
		case "tasks.items.queue-mode":
			if strings.Join(p.Required, ",") != "queue,reply_mode" || !strings.Contains(string(m.Result), `"reply_mode"`) {
				t.Fatal(string(m.Params), string(m.Result))
			}
		case "tasks.items.update":
			if p.Properties["version"] == nil || !strings.Contains(string(m.Params), `"format":"int64"`) {
				t.Fatal(string(m.Params))
			}
		}
	}
}
