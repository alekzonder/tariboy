package daemon

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestResolveCustomerLogin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, value, want string }{
		{"absent", "", modproto.DefaultCustomerLogin},
		{"blank", " \t ", modproto.DefaultCustomerLogin},
		{"configured", " shared ", "shared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := storetest.Open(t)
			if tc.name != "absent" {
				if err := st.ConfigSet(customerLoginKey, tc.value); err != nil {
					t.Fatal(err)
				}
			}
			login, err := resolveCustomerLogin(st)
			if err != nil || login != tc.want {
				t.Fatalf("login=%q, %v; want %q", login, err, tc.want)
			}
			stored, ok, err := st.ConfigGet(customerLoginKey)
			wantStored := tc.want
			if tc.name == "configured" {
				wantStored = tc.value
			}
			if err != nil || !ok || stored != wantStored {
				t.Fatalf("stored login=%q, %t, %v", stored, ok, err)
			}
			var count int
			if err := st.DB.QueryRow(`SELECT count(*) FROM module_events WHERE type=?`, modproto.EventCustomerRenamed).Scan(&count); err != nil || count != 0 {
				t.Fatalf("rename events=%d, %v", count, err)
			}
		})
	}
}

func TestResolveCustomerLoginConfigErrors(t *testing.T) {
	t.Parallel()
	for _, stmt := range []string{
		`DROP TABLE daemon_config`,
		`CREATE TRIGGER reject_login BEFORE INSERT ON daemon_config BEGIN SELECT RAISE(FAIL,'unwritable'); END`,
	} {
		st := storetest.Open(t)
		if _, err := st.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		if _, err := resolveCustomerLogin(st); err == nil {
			t.Errorf("missing configuration error after %s", stmt)
		}
	}
}
