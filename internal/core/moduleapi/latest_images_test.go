package moduleapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type latestImageReader struct {
	calls  int
	ctx    context.Context
	names  []string
	result modproto.LatestImagesResponse
	err    error
}

func (f *latestImageReader) LatestImages(ctx context.Context, req modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error) {
	f.calls++
	f.ctx = ctx
	f.names = req.Names
	return f.result, f.err
}

func TestLatestImages(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := readToken(t, reg, "images.latest")
	want := []modproto.LatestImage{
		{Name: "z-test.2", Status: "built", Version: "1.2.3"},
		{Name: "a", Status: "missing"},
		{Name: "x", Status: "error", Error: "broken tag"},
		{Name: "b_1", Status: "unversioned"},
	}
	reader := &latestImageReader{result: modproto.LatestImagesResponse{Rows: want}}
	a := New(Config{Tokens: reg, LatestImages: reader, Log: quiet()})
	body := `{"names":["z-test.2","a","x","b_1"]}`
	req := httptest.NewRequestWithContext(t.Context(), "POST", latestImagesPath, strings.NewReader(body))
	req.Header.Set("X-Module-Token", tok)
	rr := httptest.NewRecorder()
	a.ServeHTTP(rr, req)
	var got modproto.LatestImagesResponse
	if rr.Code != 200 || modproto.DecodeServiceResult(rr.Body.Bytes(), &got) != nil || !slices.Equal(got.Rows, want) {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if reader.calls != 1 || reader.ctx != req.Context() || !slices.Equal(reader.names, []string{"z-test.2", "a", "x", "b_1"}) {
		t.Errorf("reader got %d calls, context %v, names %v", reader.calls, reader.ctx, reader.names)
	}

	for _, tc := range []latestImageReader{
		{result: modproto.LatestImagesResponse{Rows: want}, err: errors.New("private failure")},
		{result: modproto.LatestImagesResponse{Rows: want[:1]}},
	} {
		a.cfg.LatestImages = &tc
		rr := call(a, "POST", latestImagesPath, tok, body)
		if rr.Code != 500 || errCode(t, rr) != "internal" ||
			strings.Contains(rr.Body.String(), "private") || strings.Contains(rr.Body.String(), "z-test") {
			t.Errorf("read with %d rows and error %v gave %d %s", len(tc.result.Rows), tc.err, rr.Code, rr.Body)
		}
	}
}

func TestLatestImageNames(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := readToken(t, reg, "images.latest")
	reader := &latestImageReader{}
	a := New(Config{Tokens: reg, LatestImages: reader, Log: quiet()})
	var names []string
	for i := range 512 {
		name := fmt.Sprintf("image-%d", i)
		names = append(names, name)
		reader.result.Rows = append(reader.result.Rows, modproto.LatestImage{Name: name, Status: "missing"})
	}
	body := func(names []string) string {
		t.Helper()
		raw, err := json.Marshal(modproto.LatestImagesRequest{Names: names})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, bad := range []string{
		`{}`, `{"names":null}`, `{"names":[]}`, `{"names":[""]}`, `{"names":["a",null]}`, `{"names":["a","b","a"]}`,
		`{"names":["a",".."]}`, `{"names":["x/y"]}`, `{"names":["a:latest"]}`, `{"names":["a "]}`,
		`{"names":["a"],"tag":"latest"}`, `{"names":["a"],"names":["b"]}`, body(append(names, "extra")),
	} {
		if rr := call(a, "POST", latestImagesPath, tok, bad); rr.Code != 400 || errCode(t, rr) != "bad_request" {
			t.Errorf("invalid selector %.80s gave %d %.150s", bad, rr.Code, rr.Body)
		}
	}
	if reader.calls != 0 {
		t.Fatalf("invalid names reached reader %d times", reader.calls)
	}
	for _, n := range []int{1, 512} {
		reader.result.Rows = reader.result.Rows[:n]
		if rr := call(a, "POST", latestImagesPath, tok, body(names[:n])); rr.Code != 200 || !slices.Equal(reader.names, names[:n]) {
			t.Errorf("%d names gave %d %.150s", n, rr.Code, rr.Body)
		}
	}
}
