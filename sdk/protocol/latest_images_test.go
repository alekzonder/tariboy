package protocol

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestLatestImagesWire(t *testing.T) {
	t.Parallel()
	req := LatestImagesRequest{Names: []string{"z", "a", "m", "b"}}
	body, err := json.Marshal(req)
	if err != nil || string(body) != `{"names":["z","a","m","b"]}` {
		t.Fatalf("request = %s, %v", body, err)
	}
	want := LatestImagesResponse{Rows: []LatestImage{
		{Name: "z", Status: "built", Version: "1.2.3"},
		{Name: "a", Status: "missing"},
		{Name: "m", Status: "unversioned"},
		{Name: "b", Status: "error", Error: "unreadable"},
	}}
	body, err = json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got LatestImagesResponse
	if err := json.Unmarshal(body, &got); err != nil || !slices.Equal(got.Rows, want.Rows) {
		t.Fatalf("response = %s, decoded %+v, %v", body, got, err)
	}
	if err := got.Validate(req.Names); err != nil {
		t.Fatal(err)
	}
}

func TestLatestImagesExactFields(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{}`, `{"rows":null}`, `{"rows":[],"rows":[]}`, `{"rows":[],"extra":1}`,
		`{"Rows":[]}`, `{"rows":[null]}`,
		`{"rows":[{"name":"a","status":"missing","version":"","error":"","extra":1}]}`,
	} {
		if err := json.Unmarshal([]byte(body), new(LatestImagesResponse)); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
	fields := []string{`"name":"a"`, `"status":"missing"`, `"version":""`, `"error":""`}
	for i, field := range fields {
		key, _, _ := strings.Cut(field, ":")
		others := slices.Delete(slices.Clone(fields), i, i+1)
		for _, suffix := range []string{"", "," + key + ":null", "," + field + "," + field} {
			body := `{"rows":[{` + strings.Join(others, ",") + suffix + `}]}`
			if err := json.Unmarshal([]byte(body), new(LatestImagesResponse)); err == nil {
				t.Errorf("accepted %s", body)
			}
		}
	}
}

func TestLatestImagesValidateCorrespondence(t *testing.T) {
	t.Parallel()
	a := LatestImage{Name: "a", Status: "missing"}
	b := LatestImage{Name: "b", Status: "missing"}
	for _, rows := range [][]LatestImage{nil, {a}, {a, b, a}, {b, a}, {a, a}} {
		resp := LatestImagesResponse{Rows: rows}
		if err := resp.Validate([]string{"a", "b"}); err == nil {
			t.Errorf("accepted %+v", rows)
		}
	}
}

func TestLatestImagesValidateStatus(t *testing.T) {
	t.Parallel()
	for _, row := range []LatestImage{
		{Name: "a", Status: "unknown"},
		{Name: "a", Status: "built"},
		{Name: "a", Status: "built", Version: "1.2.3", Error: "failed"},
		{Name: "a", Status: "error"},
		{Name: "a", Status: "error", Version: "1.2.3", Error: "failed"},
		{Name: "a", Status: "missing", Version: "1.2.3"},
		{Name: "a", Status: "missing", Error: "failed"},
		{Name: "a", Status: "unversioned", Version: "1.2.3"},
		{Name: "a", Status: "unversioned", Error: "failed"},
	} {
		resp := LatestImagesResponse{Rows: []LatestImage{row}}
		if err := resp.Validate([]string{"a"}); err == nil {
			t.Errorf("accepted %+v", row)
		}
	}
}
