package cli

import (
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"strings"
	"testing"
)

func TestModuleTextInput(t *testing.T) {
	cmd := ck.Command{Path: "sample.save", Summary: "Save", Model: "request", Fields: []ck.Field{{Type: "string", Key: "text", Name: "text", Required: true, Stdin: true}}}
	if err := cmd.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		arg, input, want string
		invalid          bool
	}{
		{"-", "body\n", "body\n", false}, {"value", "unused", "value", false}, {"-", "\xff", "", true}, {"-", strings.Repeat("x", 1<<20), "", true},
	} {
		params := map[string]any{"text": tt.arg}
		err := readTextInput(cmd, params, strings.NewReader(tt.input))
		if (err != nil) != tt.invalid || err == nil && params["text"] != tt.want {
			t.Fatal(tt.arg, err)
		}
	}
	cmd.Fields[0].Required = false
	if cmd.Validate() == nil {
		t.Fatal("optional stdin could read without an explicit argument")
	}
}
