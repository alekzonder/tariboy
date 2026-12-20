package commandkit

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestOutput(t *testing.T) {
	valid := Column{Field: "running", Title: "Status", Format: "running"}
	c, err := Define[struct{}]("list", Summary("List"), WithOutput(Output{Columns: []Column{valid}}))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(c)
	var d Command
	if err != nil || json.Unmarshal(b, &d) != nil || !reflect.DeepEqual(d.Output, c.Output) {
		t.Fatalf("round trip: %s", b)
	}
	for _, cols := range [][]Column{nil, {valid, valid}, {{Field: "bad.field"}}, {{Field: "a", Verbose: true}}, {{Field: "a", Title: "\033[31m"}}, {{Field: "a", Format: "template"}}} {
		d.Output.Columns = cols
		if d.Validate() == nil {
			t.Errorf("accepted %+v", cols)
		}
	}
}
