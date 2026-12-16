package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGoalMailSenderAndKind(t *testing.T) {
	t.Parallel()
	if GoalMailSender != "system:goal" || GoalMailKind != "task.goal" {
		t.Fatalf("Goal mail sender and kind = %q, %q, want system:goal, task.goal", GoalMailSender, GoalMailKind)
	}
}

func TestConditionalMailWire(t *testing.T) {
	t.Parallel()
	const incarnation = "0123456789abcdef0123456789abcdef"
	const to = `"to":"agent:worker"`
	const goal = `{"incarnation":"` + incarnation + `","goal_config_revision":0}`
	const seq = `{"source_seq":0}`
	for _, tc := range []struct {
		field, object, number string
		dst                   any
	}{
		{"if_goal", goal, "goal_config_revision", new(MailSendRequest)},
		{"if_recipient", seq, "source_seq", new(MailCloseRequest)},
	} {
		body := `{` + to + `,"` + tc.field + `":` + tc.object + `}`
		if err := json.Unmarshal([]byte(body), tc.dst); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(tc.dst)
		if err != nil || !strings.Contains(string(encoded), `"`+tc.field+`":`+tc.object) {
			t.Fatalf("explicit zero: %s %v", encoded, err)
		}
		invalid := []string{
			body + `{}`, strings.Replace(body, tc.field, strings.ToUpper(tc.field), 1),
			strings.Replace(body, to, to+`,"TO":"agent:worker"`, 1),
			strings.Replace(body, to, to+`,"`+tc.field+`":null`, 1),
			strings.Replace(body, to, to+`,"`+strings.ToUpper(tc.field)+`":null`, 1),
			strings.Replace(body, tc.number, strings.ToUpper(tc.number), 1),
		}
		for _, obj := range []string{"null", "{}", `{"extra":1,` + tc.object[1:], `{"` + tc.number + `":0,` + tc.object[1:], `{"` + strings.ToUpper(tc.number) + `":0,` + tc.object[1:]} {
			invalid = append(invalid, strings.Replace(body, tc.object, obj, 1))
		}
		for _, num := range []string{"null", "-1", "1.0", "1e0", "true", `"1"`, "18446744073709551616"} {
			invalid = append(invalid, strings.Replace(body, ":0}", ":"+num+"}", 1))
		}
		for _, name := range []string{"", "worker", "agent:", "agent:../worker", "agent:worker ", " agent:worker", "agent:worker,", "agent:worker,agent:b", "group:worker", "user:customer"} {
			invalid = append(invalid, strings.Replace(body, "agent:worker", name, 1))
		}
		if tc.field == "if_goal" {
			for _, id := range []string{"", strings.ToUpper(incarnation), incarnation[:31]} {
				invalid = append(invalid, strings.Replace(body, incarnation, id, 1))
			}
		} else {
			invalid = append(invalid, strings.Replace(body, ":0}", ":9223372036854775808}", 1))
		}
		for _, raw := range invalid {
			if err := json.Unmarshal([]byte(raw), tc.dst); err == nil {
				t.Errorf("accepted %s", raw)
			}
		}
		if err := json.Unmarshal([]byte(`{"to":"group:dev","data":null,"additive":1}`), tc.dst); err != nil {
			t.Fatalf("ordinary request: %v", err)
		}
	}
}
