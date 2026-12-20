package output

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

func TestOutput(t *testing.T) {
	for data, want := range map[string]string{
		"{}": "OK\n", "[]": "No results\n", "null": "-\n",
		`{"outer":{"foo_bar":9007199254740993}}`: "Outer\n  Foo bar  9007199254740993\n",
		`[{"a":0},{"b":false}]`:                  "A  B\n0  -\n-  false\n",
		`["one","two"]`:                          "one\ntwo\n",
		`"line\n\u001b[0m"`:                      "line\n?[0m\n",
		`[1,{"a":"b"}]`:                          "1\n\nA  b\n",
	} {
		var b bytes.Buffer
		if err := New(&b, false, false, nil).Encode(json.RawMessage(data)); err != nil || b.String() != want {
			t.Errorf("%s: %q, %v", data, b.String(), err)
		}
	}
}
func TestTable(t *testing.T) {
	layout := &ck.Output{Columns: []ck.Column{{Field: "id", Truncate: true}, {Field: "text", Truncate: true}, {Field: "running", Title: "Status", Format: "running", Verbose: true}}}
	for _, tc := range []struct {
		width   int
		verbose bool
		want    string
	}{
		{0, false, "ID      TEXT\n123456  你好世界\n"},
		{13, false, "ID      TEXT\n123456  你...\n"},
		{8, false, "Id    123456\nText  你好世界\n"},
		{0, true, "ID      TEXT      STATUS\n123456  你好世界  running\n"},
	} {
		var b bytes.Buffer
		e := New(&b, false, tc.verbose, layout)
		e.width = tc.width
		if err := e.Encode(json.RawMessage(`[{"id":"123456","text":"你好世界","running":true}]`)); err != nil || b.String() != tc.want {
			t.Errorf("%+v got %q %v", tc, b.String(), err)
		}
	}
	var b bytes.Buffer
	if err := New(&b, false, false, layout).Encode(json.RawMessage(`[{"z":"other"}]`)); err != nil || b.String() != "Z\nother\n" {
		t.Fatal(b.String(), err)
	}
}
func TestStream(t *testing.T) {
	for machine, want := range map[bool]string{true: "{}\n{}\n", false: "OK\n\nOK\n"} {
		var b bytes.Buffer
		e := New(&b, machine, true, nil)
		for range 2 {
			if err := e.Encode(struct{}{}); err != nil {
				t.Fatal(err)
			}
		}
		if b.String() != want {
			t.Fatal(b.String())
		}
		if New(closedWriter{}, false, false, nil).Encode("a") == nil {
			t.Fatal("missing error")
		}
	}
}

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCollidingHeadings(t *testing.T) {
	var b bytes.Buffer
	e := New(&b, false, false, nil)
	e.width = 1
	if err := e.Encode(json.RawMessage(`[{"foo_bar":111,"foo bar":222}]`)); err != nil || !bytes.Contains(b.Bytes(), []byte("111")) || !bytes.Contains(b.Bytes(), []byte("222")) {
		t.Fatal(b.String(), err)
	}
}

func TestWrappedTable(t *testing.T) {
	layout := &ck.Output{ListField: "rows", Columns: []ck.Column{{Parent: "meta", Field: "name"}}}
	for data, want := range map[string]string{
		`{"rows":[{"meta":{"name":"Саша"}}],"total":1}`: "Rows\n  NAME\n  Саша\nTotal  1\n",
		`{"rows":[{"meta":"other"}]}`:                   "Rows\n  META\n  other\n",
	} {
		var b bytes.Buffer
		if err := New(&b, false, false, layout).Encode(json.RawMessage(data)); err != nil || b.String() != want {
			t.Fatal(b.String(), err)
		}
	}
}

func TestSparseRowsDoNotRepeatOversizedLabels(t *testing.T) {
	key := strings.Repeat("x", 10000)
	rows := make([]map[string]int, 1000)
	for i := range rows {
		rows[i] = map[string]int{"x": i}
	}
	rows[0][key] = 1
	for _, layout := range []*ck.Output{nil, {Columns: []ck.Column{{Field: "x", Title: key}}}} {
		var b bytes.Buffer
		if err := New(&b, false, false, layout).Encode(rows); err != nil || b.Len() > 100000 || !strings.Contains(b.String(), "999") {
			t.Fatalf("%d bytes, %v", b.Len(), err)
		}
	}
}
