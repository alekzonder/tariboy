package moduleapi_test

import (
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	_ "modernc.org/sqlite"
)

func TestHandoverClientRoundTrip(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`
		CREATE TABLE module_handover(table_name TEXT);
		CREATE TABLE scripts(id INTEGER PRIMARY KEY AUTOINCREMENT);
		INSERT INTO scripts VALUES(9007199254740993);`); err != nil {
		t.Fatal(err)
	}
	client := moduleapitest.NewClient(t, moduleapi.Config{Handover: moduleapi.NewStoreHandover(db, nil)}, modulehost.Identity{
		Name: "scripts", Protocol: modproto.ProtocolV2, LegacyTables: []string{"scripts"},
	})
	const id = 9007199254740993
	page, err := client.Handover(t.Context(), "scripts", 0, 1)
	if err != nil || page.Done || page.More || len(page.Rows) != 1 ||
		page.Rows[0]["id"] != json.Number("9007199254740993") || page.Next != id || page.Sequence == nil || *page.Sequence != id {
		t.Fatalf("first pass = %#v, %v", page, err)
	}
	if _, err := db.Exec("DELETE FROM scripts"); err != nil {
		t.Fatal(err)
	}
	page, err = client.Handover(t.Context(), "scripts", 0, 1)
	if err != nil || page.Done || page.More || page.Rows == nil || len(page.Rows) != 0 ||
		page.Next != 0 || page.Sequence == nil || *page.Sequence != id {
		t.Fatalf("empty pass = %#v, %v", page, err)
	}
}
