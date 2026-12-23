package moduleproto

import (
	"strings"
	"testing"
)

const sample = `{
 "name":"sample","version":"1.0","protocol":1,"binary":"sample-bin",
 "services":[{"name":"text","methods":["count"]}],
 "events":["counted"],
 "commands":[{"name":"count","method":"text.count"}],
 "tools":[{"name":"measure","method":"text.count"}],
 "permissions":{"methods":["other.text.count"],"subscriptions":["core.agent.created"]}
}`

func TestManifest(t *testing.T) {
	available := Permissions{Methods: []string{"other.text.count"}, Subscriptions: []string{"core.agent.created"}}
	decode := func(s string) error { _, err := Decode(strings.NewReader(s), available); return err }
	if err := decode(sample); err != nil {
		t.Fatal(err)
	}
	for _, binary := range []string{"", "..", "../run", "/run", "bin/run", `run\\bin`, "module.json", "-run", "run arg"} {
		if decode(strings.Replace(sample, "sample-bin", binary, 1)) == nil {
			t.Errorf("accepted binary %q", binary)
		}
	}
	for _, pair := range [][2]string{
		{"sample", "daemon"}, {"sample", "core"}, {"sample", "one.two"}, {"1.0", ".."},
		{"sample", "rpc"}, {`"services":[`, `"services":[{"name":"rpc","methods":["read"]},`},
		{`"protocol":1`, `"protocol":2`},
		{`"services":[`, `"services":[{"name":"text","methods":["other"]},`},
		{`"services":[`, `"services":[{"name":"empty"},`},
		{`["count"]`, `["count","count"]`},
		{"counted", `same","same`}, {"counted", "*"},
		{`"tools":[`, `"tools":[{"name":"measure","method":"text.count"},`},
		{"measure", "--help"}, {"text.count", "foreign.text.count"},
		{"other.text.count", "other.text.other"}, {"core.agent.created", "core.agent.other"},
		{"other.text.count", `other.text.count","other.text.count`},
		{`"binary"`, `"extra":1,"binary"`},
		{`"binary"`, `"binary":"other","binary"`},
		{`"binary"`, `"Binary"`},
		{`"binary"`, `"binary":"other","b\u0069nary"`},
		{`"permissions"`, `"permissions":{},"permissions"`},
		{`"subscriptions"`, `"subscriptions":[],"subscriptions"`},
		{`"subscriptions"`, `"SUBSCRIPTIONS"`},
		{`"method"`, `"method":"other","method"`},
		{`"methods"`, `"methodſ"`},
	} {
		if decode(strings.Replace(sample, pair[0], pair[1], 1)) == nil {
			t.Errorf("accepted %q -> %q", pair[0], pair[1])
		}
	}
	for _, bad := range []string{sample + "{}", "{}", sample + strings.Repeat(" ", 1<<20)} {
		if decode(bad) == nil {
			t.Fatal("bad manifest accepted")
		}
	}
	if _, err := Decode(strings.NewReader(sample), Permissions{}); err == nil {
		t.Fatal("empty catalog granted access")
	}
	for _, method := range []string{"daemon.host.stop", "core.agent.*", "core.agent", "bad..method"} {
		available.Methods = []string{method}
		if decode(strings.Replace(sample, "other.text.count", method, 1)) == nil {
			t.Errorf("accepted %q", method)
		}
	}
}

func TestProgramDeclarations(t *testing.T) {
	available := Permissions{Methods: []string{"other.text.count"}, Subscriptions: []string{"core.agent.created"}}
	decode := func(programs string) error {
		s := strings.Replace(sample, `"permissions":`, `"caller_context":true,"programs":[`+programs+`],"permissions":`, 1)
		_, err := Decode(strings.NewReader(s), available)
		return err
	}
	const good = `{"name":"tcount","tools":["measure"]}`
	if err := decode(good); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../tool", "ttool", "tmail", "tariboy", "tariboyd", "module.json", "sample-bin", "agent"} {
		if decode(strings.Replace(good, "tcount", name, 1)) == nil {
			t.Errorf("accepted program %q", name)
		}
	}
	for _, bad := range []string{good + "," + good, `{"name":"prog"}`, `{"name":"prog","tools":["count"]}`, `{"name":"prog","tools":["measure","measure"]}`} {
		if decode(bad) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
