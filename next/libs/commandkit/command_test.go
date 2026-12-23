package commandkit

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type base struct {
	Source string `json:"source"`
}
type build struct {
	base
	Name string   `json:"name"`
	Tags []string `json:"tags,omitempty"`
}

func image(t *testing.T) Command {
	t.Helper()
	c, err := Define[build]("image.build", Summary("Build an image"), Description("Reads a directory."), Background(),
		Arg("source").Required().Help("Image directory"), Flag("name").Required().Short("n"), Flag("tags").Name("tag").Short("t"),
		Examples("tariboy image build . -n basic"), Related("image.inspect"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBuildDeclaration(t *testing.T) {
	c := image(t)
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var copy Command
	if err = json.Unmarshal(b, &copy); err != nil || !reflect.DeepEqual(copy, c) {
		t.Fatalf("%v %s", err, b)
	}
	want := map[string]any{"source": ".", "name": "basic", "tags": []string{"a", "b"}}
	for _, args := range [][]string{{".", "--name", "basic", "-t", "a", "-t", "b"}, {"--source", ".", "-n=basic", "--tag", `["a","b"]`}} {
		got, err := copy.Parse(args)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%v %v", got, err)
		}
	}
}

func TestInvalidDeclaration(t *testing.T) {
	for _, opts := range [][]Option{
		{Flag("missing")}, {Flag("name").Default(3)}, {Arg("source"), Flag("source")},
		{Flag("name").Short("t"), Flag("tags").Short("t")}, {Flag("name").Short("v")}, {Flag("name").Name("detach")},
		{Background(), Watchable()}, {Stream(), Local()}, {Flag("name").Required().Default("x")},
		{Flag("name").Enum("x", "x")}, {Flag("tags").Default([]int{1})},
	} {
		if _, err := Define[build]("image.build", append([]Option{Summary("Build")}, opts...)...); err == nil {
			t.Errorf("accepted %+v", opts)
		}
	}
	for _, change := range []func(*Command){
		func(c *Command) { c.Path = "bad;cmd" }, func(c *Command) { c.Summary = "bad\x1b" },
		func(c *Command) { c.Fields[0].Type = "uint7" }, func(c *Command) { c.Fields[0].Name = "--bad" },
		func(c *Command) { c.Model = "root" }, func(c *Command) { c.Fields[1].Default = json.RawMessage("bad") },
	} {
		c := image(t)
		change(&c)
		if c.Validate() == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestUsage(t *testing.T) {
	c := image(t)
	for args, why := range map[string]string{
		".": "--name", "-n basic": "source", ". --nme basic": "--name", ". --naem basic": "--name", ". --name": "value", ". --name --tag a": "value",
		". --source . -n basic": "duplicate", ". -n a --name b": "duplicate", ". basic": "unexpected",
	} {
		if _, err := c.Parse(strings.Fields(args)); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", args, err)
		}
	}
	if got, err := c.Parse([]string{"-n", "basic", "--", "--"}); err != nil || got["source"] != "--" {
		t.Fatal(got, err)
	}
	for _, part := range []string{"Build an image", "Reads a directory.", "Usage: image build <source> --name <name>", "Arguments:", "--source", "Required options:", "-n, --name", "Options:", "repeatable", "--detach", "Examples:", "See also: image inspect"} {
		if !strings.Contains(c.Help(), part) {
			t.Errorf("missing %s in %s", part, c.Help())
		}
	}
	if !slices.Contains(c.Completions(), "--tag") {
		t.Fatal(c.Completions())
	}
}

func TestTypedParams(t *testing.T) {
	type params struct {
		Limit uint8           `json:"limit"`
		Role  string          `json:"role"`
		Dry   bool            `json:"dry_run"`
		Data  json.RawMessage `json:"data"`
	}
	c, err := Define[params]("job.run", Summary("Run"), Flag("limit").Required(), Flag("role").Enum("a", "b").Default("a"), Flag("dry_run"), Flag("data"))
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"value":["--","--json",18446744073709551615]}`
	got, err := c.Parse([]string{"--limit", "255", "--dry-run", "--data", raw})
	if err != nil || got["dry_run"] != true || got["role"] != "a" || got["limit"] != uint8(255) {
		t.Fatal(got, err)
	}
	b, _ := json.Marshal(got)
	copy, err := c.ValidateParams(b)
	if err != nil || !reflect.DeepEqual(copy, got) || !strings.Contains(string(b), raw) {
		t.Fatalf("%s %v", b, err)
	}
	for _, bad := range []string{`{"limit":256}`, `{"limit":-1}`, `{"limit":"7"}`, `{"limit":null}`, `{}`, `{"limit":3,"role":"c"}`, `{"limit":2,"unknown":"secret"}`, `{"limit":2,"limit":3}`, `{"limit":1}{}`} {
		if _, err := c.ValidateParams([]byte(bad)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s %v", bad, err)
		}
	}
}

func TestAdditionalTypes(t *testing.T) {
	type alias string
	type params struct {
		Recipients []alias `json:"recipients"`
		Approve    bool    `json:"approve"`
		Message    struct {
			Count int `json:"count"`
		} `json:"message"`
	}
	c, err := Define[params]("mail.send", Summary("Send"), Arg("recipients").Required(), Flag("approve").Required(), Flag("message"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Parse([]string{`["a","b"]`, "--approve=false", "--message", `{"count":12}`})
	if err != nil || !reflect.DeepEqual(got["recipients"], []string{"a", "b"}) || got["approve"] != false {
		t.Fatal(got, err)
	}
	if _, err = Define[params]("mail.send", Summary("Send"), Flag("message").Default(map[string]string{"count": "bad"})); err == nil {
		t.Error("accepted invalid nested default")
	}
	c.Fields[2].Default = json.RawMessage("{\"text\":\"\u009b\"}")
	if c.Validate() == nil || c.Help() != "" {
		t.Error("rendered unsafe description")
	}
}

func TestMixedArguments(t *testing.T) {
	for _, key := range []string{"source", "tags"} {
		c, err := Define[build]("copy", Summary("Copy"), Arg(key), Arg("name"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Parse([]string{"--" + key, "a", "b"})
		if err != nil || got["name"] != "b" {
			t.Errorf("%s: %v %v", key, got, err)
		}
		if _, err = c.Parse([]string{"a", "b", "--name", "c"}); err == nil {
			t.Error("accepted duplicate name")
		}
	}
}

func TestUnknownOption(t *testing.T) {
	c := image(t)
	_, err := c.Parse([]string{"--nme=secret"})
	if err == nil || err.Error() != "unknown option --nme. Did you mean --name?" {
		t.Errorf("%v", err)
	}
	_, err = c.Parse([]string{"--bad\x1bsecret"})
	if err == nil || err.Error() != "unknown option" {
		t.Errorf("%v", err)
	}
}

func TestHelpFor(t *testing.T) {
	c := image(t)
	help := c.HelpFor("demo")
	if !strings.Contains(help, "Usage: demo image build") || !strings.Contains(help, "See also: demo image inspect") || c.HelpFor("demo\x1b") != "" {
		t.Fatal(help)
	}
}

func TestNumericBool(t *testing.T) {
	type options struct {
		Interactive bool `json:"interactive"`
	}
	c, err := Define[options]("agent.create", Summary("Create an agent"), Flag("interactive").NumericBool())
	if err != nil {
		t.Fatal(err)
	}
	for arg, want := range map[string]bool{"0": false, "1": true} {
		got, err := c.Parse([]string{"--interactive", arg})
		if err != nil || got["interactive"] != want {
			t.Fatal(arg, got, err)
		}
	}
	if _, err := c.Parse([]string{"--interactive", "2"}); err == nil {
		t.Fatal("accepted non-boolean number")
	}
	if _, err := c.ValidateParams([]byte(`{"interactive":1}`)); err == nil {
		t.Fatal("accepted CLI shorthand in JSON")
	}
}
