package storeproto

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	sourceID = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	control  = `{"id":"ABCDEFGHIJKLMNOPQRSTUVWXYZ"}`
	manual   = `{"event":"preflight","id":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","name":"basic","path":"/image","source_path":"/image","commit":"","lock_digest":""}`
	ready    = `{"event":"ready","id":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","path":"/assembled"}`
	logLine  = `{"event":"log","id":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","data":"/wAK"}`
	failure  = `{"event":"error","id":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","status":400,"code":"bad_imagefile","message":"bad layer"}`
)

func TestSourceRequests(t *testing.T) {
	t.Parallel()
	if OpenPath != "/sources/open" || ConfirmPath != "/sources/confirm" || CheckPath != "/sources/check" ||
		StreamContentType != "application/x-ndjson" {
		t.Fatal("source routes or content type changed")
	}
	for kind, wire := range map[string]string{
		KindImage:    `{"kind":"image","selector":"dev/basic"}`,
		KindAuto:     `{"kind":"auto","selector":"dev/basic"}`,
		KindWorkflow: `{"kind":"workflow","selector":"dev/basic"}`,
	} {
		want := OpenRequest{Kind: kind, Selector: "dev/basic"}
		if raw, err := json.Marshal(want); err != nil || string(raw) != wire {
			t.Fatalf("marshal %s: %s, %v", kind, raw, err)
		}
		if got, err := DecodeOpenRequest([]byte(wire)); err != nil || got != want {
			t.Fatalf("open %s: %+v, %v", kind, got, err)
		}
	}
	// The catalog owns selector diagnostics, including for an empty selector.
	if _, err := DecodeOpenRequest([]byte(`{"kind":"auto","selector":""}`)); err != nil {
		t.Fatal(err)
	}
	for _, wire := range []string{
		`{}`, `{"kind":"auto"}`, `{"kind":"image","selector":null}`, `{"kind":"manual","selector":"dev/basic"}`,
		`{"kind":"image","selector":"dev/basic","path":""}`, `{"Kind":"image","selector":"dev/basic"}`,
		`{"kind":"auto","kind":"image","selector":"dev/basic"}`, `{"kind":"auto","selector":12}`,
		`{"kind":"image","selector":"dev/basic"}{}`, `{"kind":"image","selector":"\ud800"}`,
		`{"kind":"auto","selector":"` + "\xff" + `"}`,
	} {
		if _, err := DecodeOpenRequest([]byte(wire)); err == nil {
			t.Errorf("accepted open %q", wire)
		}
	}
}

func TestSourceControl(t *testing.T) {
	t.Parallel()
	if raw, err := json.Marshal(SourceID{ID: sourceID}); err != nil || string(raw) != control {
		t.Fatalf("control: %s, %v", raw, err)
	}
	var id SourceID
	if err := modproto.DecodeServiceResult([]byte(`{"ok":true,"result":`+control+`}`), &id); err != nil || id.ID != sourceID {
		t.Fatalf("acknowledgement: %v, %v", id, err)
	}
	if err := json.Unmarshal([]byte(`{"id":"`+rand.Text()+`"}`), &id); err != nil {
		t.Fatal(err)
	}
	for _, wire := range []string{
		`null`, `{}`, `{"id":null}`, `{"id":1}`, `{"id":"short"}`,
		strings.ReplaceAll(control, "A", "1"), strings.ToLower(control), strings.ReplaceAll(control, "Z", "ZA"),
		strings.ReplaceAll(control, "id", "ID"), `{"id":"x",` + control[1:], `{"extra":"",` + control[1:],
	} {
		if err := modproto.DecodeServiceResult([]byte(`{"ok":true,"result":`+wire+`}`), &id); err == nil {
			t.Errorf("accepted control %q", wire)
		}
	}
}

func TestSourceEventWire(t *testing.T) {
	t.Parallel()
	image := SourceEvent{Event: EventPreflight, ID: sourceID, Name: "basic", Path: "/image", SourcePath: "/image"}
	auto := image
	auto.Path, auto.Commit, auto.LockDigest = "/export", strings.Repeat("a", 40), "sha256:"+strings.Repeat("b", 64)
	for _, tc := range []struct {
		kind  string
		event SourceEvent
		wire  string
	}{
		{KindImage, image, manual},
		{KindAuto, auto, `{"event":"preflight","id":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","name":"basic","path":"/export","source_path":"/image","commit":"` + auto.Commit + `","lock_digest":"` + auto.LockDigest + `"}`},
		{KindImage, SourceEvent{Event: EventLog, ID: sourceID, Data: []byte{0xff, 0, '\n'}}, logLine},
		{KindWorkflow, SourceEvent{Event: EventReady, ID: sourceID, Path: "/assembled"}, ready},
		{KindImage, SourceEvent{Event: EventError, ID: sourceID, Status: 400, Code: "bad_imagefile", Message: "bad layer"}, failure},
	} {
		raw, err := EncodeEvent(tc.kind, tc.event)
		if err != nil || string(raw) != tc.wire+"\n" {
			t.Fatalf("encode %s: %q, %v", tc.event.Event, raw, err)
		}
		if got, err := DecodeEvent(tc.kind, raw); err != nil || !reflect.DeepEqual(got, tc.event) {
			t.Fatalf("decode %s: %+v, %v", tc.event.Event, got, err)
		}
	}
}

func TestSourceInvalidEvents(t *testing.T) {
	t.Parallel()
	for _, wire := range []string{
		`{}`, `null`, ready + ready, ready + "\n", strings.ReplaceAll(ready, ",", ",\n"),
		strings.ReplaceAll(ready, sourceID, "wrong"), strings.ReplaceAll(ready, "ready", "other"),
		strings.ReplaceAll(ready, "path", "Path"), strings.ReplaceAll(ready, "/assembled", "relative"),
		strings.ReplaceAll(ready, "/assembled", "/\xff"), strings.ReplaceAll(ready, "/assembled", `/\ud800`),
		strings.ReplaceAll(ready, "/assembled", `/a\u0000b`), strings.ReplaceAll(ready, `"/assembled"`, "null"),
		`{"unknown":0,` + ready[1:], `{"status":0,` + ready[1:], `{"id":"` + sourceID + `",` + ready[1:],
		strings.ReplaceAll(manual, `"commit":"",`, ""), strings.ReplaceAll(manual, `,"lock_digest":""`, ""),
		strings.ReplaceAll(manual, `"commit":""`, `"commit":null`), strings.ReplaceAll(manual, "basic", ".."),
		strings.ReplaceAll(manual, `"source_path":"/image"`, `"source_path":"rel"`),
		strings.ReplaceAll(logLine, "/wAK", ""), strings.ReplaceAll(logLine, "/wAK", "!"),
		strings.ReplaceAll(logLine, `"/wAK"`, `[255,0,10]`),
		strings.ReplaceAll(failure, "400", "399"), strings.ReplaceAll(failure, "400", "600"),
		strings.ReplaceAll(failure, "bad_imagefile", ""), strings.ReplaceAll(failure, "bad layer", ""),
	} {
		if _, err := DecodeEvent(KindImage, []byte(wire+"\n")); err == nil {
			t.Errorf("accepted event %q", wire)
		}
	}
	if _, err := DecodeEvent(KindImage, []byte(ready)); err == nil {
		t.Error("accepted unterminated line")
	}
	for _, wire := range []string{manual, logLine, failure} {
		if _, err := DecodeEvent(KindWorkflow, []byte(wire+"\n")); err == nil {
			t.Errorf("accepted workflow event %s", wire)
		}
	}
	if _, err := DecodeEvent(KindAuto, []byte(manual+"\n")); err == nil {
		t.Error("accepted manual provenance for auto")
	}
	for _, e := range []SourceEvent{
		{Event: EventReady, ID: sourceID, Path: "/bad\xff"},
		{Event: EventLog, ID: sourceID, Data: []byte("log"), Path: "/extra"},
		{Event: EventError, ID: sourceID, Code: "bad_store", Message: "bad", Status: 200},
	} {
		if _, err := EncodeEvent(KindImage, e); err == nil {
			t.Errorf("encoded invalid %+v", e)
		}
	}
}

func TestSourceAutoProvenance(t *testing.T) {
	t.Parallel()
	e := SourceEvent{Event: EventPreflight, ID: sourceID, Name: "reviewer", Path: "/export", SourcePath: "/original"}
	digest := "sha256:" + strings.Repeat("a", 64)
	commit := strings.Repeat("b", 40)
	for _, tc := range []struct {
		commit, digest string
		want           bool
	}{
		{commit, digest, true}, {strings.Repeat("c", 64), digest, true},
		{commit[:7], digest, false}, {strings.Repeat("g", 40), digest, false},
		{commit, "", false}, {commit, digest[7:], false}, {commit, digest[1:], false}, {commit, digest + "0", false},
		{commit, strings.ToUpper(digest), false},
	} {
		e.Commit, e.LockDigest = tc.commit, tc.digest
		_, err := EncodeEvent(KindAuto, e)
		if (err == nil) != tc.want {
			t.Errorf("%+v: %v", tc, err)
		}
		if _, err := EncodeEvent(KindImage, e); err == nil {
			t.Error("manual preflight included Git metadata")
		}
	}
}

func TestSourceEventLimits(t *testing.T) {
	t.Parallel()
	if MaxLineBytes != 128<<10 || MaxLogBytes != 32<<10 {
		t.Fatal("source limits changed")
	}
	for _, tc := range []struct {
		wire, field string
		limit       int
	}{
		{ready, "/assembled", MaxLineBytes},
		{failure, "bad layer", modproto.MaxServiceErrorBody},
	} {
		for _, n := range []int{tc.limit, tc.limit + 1} {
			field := tc.field + strings.Repeat("x", n-len(tc.wire)-1)
			wire := strings.ReplaceAll(tc.wire, tc.field, field) + "\n"
			e := SourceEvent{Event: EventReady, ID: sourceID, Path: field}
			if tc.wire == failure {
				e = SourceEvent{Event: EventError, ID: sourceID, Status: 400, Code: "bad_imagefile", Message: field}
			}
			if _, err := EncodeEvent(KindImage, e); (err == nil) != (n == tc.limit) {
				t.Errorf("encode %d-byte line: %v", n, err)
			}
			if _, err := DecodeEvent(KindImage, []byte(wire)); (err == nil) != (n == tc.limit) {
				t.Errorf("decode %d-byte line: %v", n, err)
			}
		}
	}
	for _, n := range []int{MaxLogBytes, MaxLogBytes + 1} {
		data := bytes.Repeat([]byte{0xff}, n)
		e := SourceEvent{Event: EventLog, ID: sourceID, Data: data}
		wire := strings.ReplaceAll(logLine, "/wAK", base64.StdEncoding.EncodeToString(data)) + "\n"
		if _, err := EncodeEvent(KindImage, e); (err == nil) != (n == MaxLogBytes) {
			t.Errorf("encode %d log bytes: %v", n, err)
		}
		got, err := DecodeEvent(KindImage, []byte(wire))
		if (err == nil) != (n == MaxLogBytes) || (err == nil && !bytes.Equal(got.Data, data)) {
			t.Errorf("decode %d log bytes: %v", n, err)
		}
	}
}
