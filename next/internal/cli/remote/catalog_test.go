package remote

import (
	"encoding/json"
	"testing"
)

func TestNestedCommands(t *testing.T) {
	var d discovery
	if err := json.Unmarshal([]byte(`{"methods":[{"name":"sample.source.add"}],"commands":[{"path":["sample","source","add"],"method":"sample.source.add","definition":{"path":"sample.source.add","model":"request","summary":"Add a source"}}]}`), &d); err != nil {
		t.Fatal(err)
	}
	c, err := d.commands("sample")
	if err != nil || c["sample source add"].Method != "sample.source.add" {
		t.Fatal(c, err)
	}
	d.Commands[0].Path = []string{"sample", "source.add"}
	if _, err := d.commands("sample"); err == nil {
		t.Fatal("ambiguous path")
	}
}
