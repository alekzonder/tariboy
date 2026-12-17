package tasksmodule

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

var sourceDeclared = Declared{Artifacts: []string{"pull_request"}}

func TestClassifySourceItems(t *testing.T) {
	t.Parallel()
	raw := `{"items":[
		{"key":"org/repo#42@3f2a9c1","title":"Review org/repo#42","description":"https://x/42","priority":"P1",
		 "artifacts":{"pull_request":"https://github.com/org/repo/pull/42"}},
		{"key":"b","title":"Second"}]}`
	v := Classify(tasks.RunKindSource, ip(0), false, []byte(raw), nil, sourceDeclared)
	if v.Kind != tasks.VerdictItems || len(v.Items) != 2 {
		t.Fatalf("got %+v", v)
	}
	first := v.Items[0]
	if first.Key != "org/repo#42@3f2a9c1" || first.Title != "Review org/repo#42" || first.Description != "https://x/42" ||
		first.Priority != "P1" || first.Artifacts["pull_request"] != "https://github.com/org/repo/pull/42" {
		t.Fatalf("first item = %+v", first)
	}
}

func TestClassifySourceExitCodes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		exit   int
		result string
		want   tasks.Verdict
	}{
		{"quiet ignores the file", scriptproto.QuietExit, "garbage", tasks.VerdictQuiet},
		{"0 without a file is no items", 0, "", tasks.VerdictItems},
		{"0 with an empty list", 0, `{"items":[]}`, tasks.VerdictItems},
		{"reject code", scriptproto.RejectExit, "", tasks.VerdictFailure},
		{"other code", 2, `{"items":[]}`, tasks.VerdictFailure},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var raw []byte
			if c.result != "" {
				raw = []byte(c.result)
			}
			if v := Classify(tasks.RunKindSource, ip(c.exit), false, raw, nil, sourceDeclared); v.Kind != c.want || len(v.Items) != 0 {
				t.Fatalf("got %+v, want %s", v, c.want)
			}
		})
	}
	if v := Classify(tasks.RunKindSource, nil, true, nil, nil, sourceDeclared); v.Kind != tasks.VerdictFailure {
		t.Fatalf("timeout = %+v", v)
	}
}

func TestClassifySourceRejectsInvalidResults(t *testing.T) {
	t.Parallel()
	many := make([]string, MaxSourceItems+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"key":"k%d","title":"t"}`, i)
	}
	cases := map[string]string{
		"not an object":       `[]`,
		"unknown top field":   `{"items":[],"outcome":"x"}`,
		"unknown item field":  `{"items":[{"key":"a","title":"t","assignee":"x"}]}`,
		"missing key":         `{"items":[{"title":"t"}]}`,
		"bad key":             `{"items":[{"key":"a b","title":"t"}]}`,
		"long key":            `{"items":[{"key":"` + strings.Repeat("k", MaxSourceKeyBytes+1) + `","title":"t"}]}`,
		"repeated key":        `{"items":[{"key":"a","title":"t"},{"key":"a","title":"u"}]}`,
		"missing title":       `{"items":[{"key":"a","title":"  "}]}`,
		"multi-line title":    `{"items":[{"key":"a","title":"one\ntwo"}]}`,
		"long title":          `{"items":[{"key":"a","title":"` + strings.Repeat("t", MaxSourceTitleBytes+1) + `"}]}`,
		"long description":    `{"items":[{"key":"a","title":"t","description":"` + strings.Repeat("d", MaxSourceDescriptionBytes+1) + `"}]}`,
		"bad priority":        `{"items":[{"key":"a","title":"t","priority":"urgent"}]}`,
		"undeclared artifact": `{"items":[{"key":"a","title":"t","artifacts":{"plan":"x"}}]}`,
		"empty artifact":      `{"items":[{"key":"a","title":"t","artifacts":{"pull_request":""}}]}`,
		"too many items":      `{"items":[` + strings.Join(many, ",") + `]}`,
		"trailing data":       `{"items":[]} {}`,
		"too large":           `{"items":[],"x":"` + strings.Repeat("x", MaxSourceResultBytes) + `"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			v := Classify(tasks.RunKindSource, ip(0), false, []byte(raw), nil, sourceDeclared)
			if v.Kind != tasks.VerdictFailure || v.Message == "" || len(v.Items) != 0 {
				t.Fatalf("got %+v", v)
			}
			if len(v.Message) > MaxMessageBytes {
				t.Fatalf("message is %d bytes", len(v.Message))
			}
		})
	}
}

func TestClassifySourceJSONErrors(t *testing.T) {
	t.Parallel()
	const items = `{"items":[{"key":"a","title":"t"}]`
	const trailing = "the result file has data after the JSON object"
	for raw, want := range map[string]string{
		items + `,"extra":1}`: `the result file is not valid: json: unknown field "extra"`,
		items + "} {}":        trailing,
		items + "}!":          trailing,
	} {
		v := Classify(tasks.RunKindSource, ip(0), false, []byte(raw), nil, sourceDeclared)
		if v.Kind != tasks.VerdictFailure || v.Message != want || len(v.Items) != 0 {
			t.Errorf("%s: got %+v, want failure %q and no items", raw, v, want)
		}
	}
	v := Classify(tasks.RunKindSource, ip(0), false, []byte(items+"} \n\t"), nil, sourceDeclared)
	if v.Kind != tasks.VerdictItems || len(v.Items) != 1 || v.Items[0].Key != "a" {
		t.Errorf("trailing whitespace: got %+v", v)
	}
}
