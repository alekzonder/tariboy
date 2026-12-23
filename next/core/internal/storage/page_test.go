package storage

import (
	"errors"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestJSONPageLimits(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Two quotes and two array brackets.
	body := strings.Repeat("x", PageBytes-4)
	page, err := JSONPage[string](s.DB.Query("SELECT ? UNION ALL SELECT 'null'", `"`+body+`"`))
	if err != nil || len(page) != 1 || page[0] != body {
		t.Fatal(len(page), err)
	}
	_, err = JSONPage[string](s.DB.Query("SELECT ?", `"`+body+`x"`))
	if !errors.Is(err, rpckit.ErrTooLarge) {
		t.Fatal(err)
	}
	nums, err := JSONPage[int](s.DB.Query("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<101) SELECT i FROM n"))
	if err != nil || len(nums) != 100 || nums[99] != 100 {
		t.Fatal(nums, err)
	}
}
