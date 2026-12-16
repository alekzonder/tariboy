package agent

import "testing"

func TestAgentUpdatePreservesLegacySchedule(t *testing.T) {
	as := newAliasStore(t)
	if err := as.Create(Agent{Name: "a1", OnTimeout: "restart", OnError: "restart"}); err != nil {
		t.Fatal(err)
	}
	rule := "DTSTART:20261018T140700\nRRULE:FREQ=DAILY;BYHOUR=9;BYMINUTE=30;BYSECOND=0"
	if _, err := as.db.Exec("UPDATE agents SET schedule_rrule=? WHERE name='a1'", rule); err != nil {
		t.Fatal(err)
	}
	a, err := as.Get("a1")
	if err != nil {
		t.Fatal(err)
	}
	if err := as.Update(a); err != nil {
		t.Fatal(err)
	}
	var after string
	if err := as.db.QueryRow("SELECT schedule_rrule FROM agents WHERE name='a1'").Scan(&after); err != nil || after != rule {
		t.Fatal(after, err)
	}
}
