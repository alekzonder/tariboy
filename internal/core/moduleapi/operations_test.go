package moduleapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/events"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	opPath    = modproto.APIPrefix + "operations"
	opCreate  = `{"kind":"workflow.build","path":" /missing ","initiator":"  cli "}`
	opLog     = `{"line":"100% %s"}`
	opSuccess = `{"workflow_result":{"name":"demo","version":"1","digest":"abc","tags":[],"created":false}}`
	opFailure = `{"failure":{"code":"broken","message":"bad build"}}`
)

func operationIdentity() modulehost.Identity {
	return modulehost.Identity{Name: "builder", Protocol: 2, Bundled: true, Permissions: []string{modproto.PermOperationsWrite}}
}

func TestOperationAuth(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg})
	id := operationIdentity()
	valid, _ := reg.Mint(id)
	revoked, _ := reg.Mint(id)
	reg.Revoke(revoked)
	id.Protocol = 1
	v1, _ := reg.Mint(id)
	id.Protocol, id.Bundled = 2, false
	external, _ := reg.Mint(id)
	id.Bundled, id.Permissions = true, nil
	unpermitted, _ := reg.Mint(id)
	for _, path := range []string{opPath, opPath + "/1/log", opPath + "/1/finish"} {
		for _, tc := range []struct {
			token, query, code string
			status             int
		}{
			{"", "", "unauthorized", 401},
			{"", "?token=" + valid, "unauthorized", 401},
			{revoked, "", "unauthorized", 401},
			{v1, "", "forbidden", 403},
			{external, "", "forbidden", 403},
			{unpermitted, "", "forbidden", 403},
			{valid, "", "unavailable", 503},
		} {
			rr := call(a, "POST", path+tc.query, tc.token, "{}")
			if rr.Code != tc.status || errCode(t, rr) != tc.code || strings.Contains(rr.Body.String(), "plg-") {
				t.Errorf("%s: got status %d, want %d %s without credentials", path, rr.Code, tc.status, tc.code)
			}
		}
	}
}

type operationServer struct {
	*API
	store         *operations.Store
	server        *http.Server
	socket, token string
	client        *http.Client
	daemonDone    chan struct{}
}

func newOperationServer(t *testing.T, emit func(events.Event)) *operationServer {
	t.Helper()
	st := &operations.Store{DB: storetest.Open(t).DB, Dir: t.TempDir()}
	runner := operations.NewRunner(t.Context(), st, emit, quiet())
	t.Cleanup(runner.Shutdown)
	reg := modulehost.NewTokenRegistry(nil)
	tok, err := reg.Mint(operationIdentity())
	if err != nil {
		t.Fatal(err)
	}
	daemonDone := make(chan struct{})
	a := New(Config{Tokens: reg, Operations: runner, DaemonDone: daemonDone, Log: quiet()})
	socket := filepath.Join(testutil.ShortDir(t), "api.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := api.NewHTTPServer(a)
	go srv.Serve(ln)
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	t.Cleanup(func() {
		tr.CloseIdleConnections()
		a.StopOperations()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			srv.Close()
			t.Error(err)
		}
	})
	return &operationServer{a, st, srv, socket, tok, &http.Client{Transport: tr, Timeout: 15 * time.Second}, daemonDone}
}

func (s *operationServer) request(t *testing.T, path, body string, chunked bool) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://core"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Module-Token", s.token)
	if chunked {
		req.ContentLength = -1
	}
	return req
}

func (s *operationServer) post(t *testing.T, path, body string, chunked bool, want int) *http.Response {
	t.Helper()
	resp, err := s.client.Do(s.request(t, path, body, chunked))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != want {
		t.Fatalf("POST %s = %d, want %d", path, resp.StatusCode, want)
	}
	return resp
}

func readOperation(t *testing.T, b []byte) modproto.Operation {
	t.Helper()
	var env struct {
		OK     bool
		Result modproto.OperationStarted
	}
	if err := json.Unmarshal(b, &env); err != nil || !env.OK || env.Result.Operation.ID <= 0 || bytes.Contains(b, []byte("plg-")) {
		t.Fatal("invalid operation envelope or token in response")
	}
	return env.Result.Operation
}

func (s *operationServer) open(t *testing.T, body string, chunked bool) (modproto.Operation, io.ReadCloser) {
	t.Helper()
	resp := s.post(t, opPath, body, chunked, 200)
	line, err := bufio.NewReader(resp.Body).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	op := readOperation(t, line)
	if op.Status != operations.StatusRunning {
		t.Fatalf("opening status = %s", op.Status)
	}
	return op, resp.Body
}

func (s *operationServer) stored(t *testing.T, id int64, status string) modproto.Operation {
	t.Helper()
	rec, ok, err := s.store.Get(id)
	if err != nil || !ok || rec.Status != status || strings.Contains(fmt.Sprint(rec)+string(rec.Result), s.token) {
		t.Fatalf("expected stored %s without credentials, got status %q (found %v, err %v)", status, rec.Status, ok, err)
	}
	return operations.View(rec)
}

func (s *operationServer) rejectWrites(t *testing.T, id int64, tok string) {
	t.Helper()
	for action, body := range map[string]string{"log": opLog, "finish": opFailure} {
		rr := call(s.API, "POST", fmt.Sprintf("%s/%d/%s", opPath, id, action), tok, body)
		if rr.Code != 404 || errCode(t, rr) != "not_found" || strings.Contains(rr.Body.String(), "plg-") {
			t.Errorf("%s: expected 404 without credentials, got %d", action, rr.Code)
		}
	}
}

func TestOperationLease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		key, target, create, finish, status, last string
	}{
		{"path", "/missing", opCreate, opSuccess, "succeeded", "succeeded in "},
		{"source", "store/demo", `{"kind":"workflow.build","source":" store/demo ","initiator":"  cli "}`, opFailure, "failed", "failed: broken: bad build"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()
			hints := make(chan events.Event, 16)
			s := newOperationServer(t, func(e events.Event) { hints <- e })
			op, body := s.open(t, tc.create, false)
			if op.Kind != "workflow.build" || op.Title != "workflow build "+tc.target || op.Initiator != "  cli " || !reflect.DeepEqual(op.Params, map[string]string{tc.key: tc.target}) || !reflect.DeepEqual(op, s.stored(t, op.ID, "running")) {
				t.Fatal("opening reply differs from stored operation or request")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if _, err := s.store.DB.ExecContext(ctx, "UPDATE operations SET title=title WHERE id=?", op.ID); err != nil {
				t.Fatal(err)
			}
			other := operationIdentity()
			other.Name = "foreign"
			foreign, _ := s.cfg.Tokens.Mint(other)
			s.rejectWrites(t, op.ID, foreign)
			restart, _ := s.cfg.Tokens.Mint(operationIdentity())
			s.rejectWrites(t, op.ID, restart)
			s.rejectWrites(t, op.ID+1, s.token)
			core, err := s.store.Create(operations.Spec{Kind: "workflow.build"})
			if err != nil {
				t.Fatal(err)
			}
			s.rejectWrites(t, core.ID, s.token)
			base := fmt.Sprintf("%s/%d/", opPath, op.ID)
			rr := call(s.API, "POST", base+"log", s.token, opLog)
			var ack struct {
				Result modproto.OperationAppendResponse
			}
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &ack) != nil || ack.Result.ID != op.ID || strings.Contains(rr.Body.String(), s.token) {
				t.Fatalf("log reply: status %d", rr.Code)
			}
			rr = call(s.API, "POST", base+"finish", s.token, tc.finish)
			if rr.Code != 200 {
				t.Fatalf("finish: status %d", rr.Code)
			}
			if tail, err := io.ReadAll(body); err != nil || len(tail) != 0 {
				t.Fatalf("lease did not end at EOF: %v", err)
			}
			got := readOperation(t, rr.Body.Bytes())
			var sent modproto.OperationFinishRequest
			if json.Unmarshal([]byte(tc.finish), &sent) != nil || !reflect.DeepEqual(got, s.stored(t, op.ID, tc.status)) || got.FinishedAt == "" || !reflect.DeepEqual(got.WorkflowResult, sent.WorkflowResult) {
				t.Fatal("wrong stored result")
			}
			if sent.Failure != nil && (got.ErrorCode != sent.Failure.Code || got.ErrorMessage != sent.Failure.Message) {
				t.Fatal("wrong stored failure")
			}
			s.rejectWrites(t, op.ID, s.token)
			chunk, err := s.store.ReadLog(op.ID, 0)
			if err != nil || !strings.HasPrefix(chunk.Content, op.Title+": started\n100% %s\n"+tc.last) || strings.Contains(chunk.Content, s.token) || strings.Count(chunk.Content, "\n") != 3 {
				t.Error("wrong operation log")
			}
			// Creation, three log lines and a single terminal event.
			if len(hints) != 5 {
				t.Fatalf("got %d operation events", len(hints))
			}
			for i := range 5 {
				e := <-hints
				status := "running"
				if i == 4 {
					status = tc.status
				}
				if e.Type != operations.EventType || !reflect.DeepEqual(e.Data, map[string]any{"id": op.ID, "status": status}) {
					t.Errorf("unexpected event %d", i)
				}
			}
		})
	}
}

func TestOperationPayloads(t *testing.T) {
	t.Parallel()
	for _, chunked := range []bool{false, true} {
		t.Run(fmt.Sprintf("chunked=%v", chunked), func(t *testing.T) {
			t.Parallel()
			s := newOperationServer(t, nil)
			padded := func(body string) string { return body + strings.Repeat(" ", maxBodyBytes-len(body)) }
			check := func(path, valid string, invalid ...string) {
				t.Helper()
				malformed := []string{"", " ", "{", valid + "{}", valid + "?", strings.Replace(valid, `":"`, `":"`+"\xff", 1)}
				invalid = append(invalid, "null", "[]", "{}", valid[:len(valid)-1]+`,"extra":1}`)
				for want, bodies := range map[string][]string{"bad_json": malformed, "bad_request": invalid} {
					for _, body := range bodies {
						resp := s.post(t, path, body, chunked, 400)
						data, err := io.ReadAll(resp.Body)
						resp.Body.Close()
						var env struct{ Error struct{ Code string } }
						if err != nil || bytes.Contains(data, []byte(s.token)) || json.Unmarshal(data, &env) != nil || env.Error.Code != want {
							t.Errorf("%s body %q: expected %s without credentials, got %q (read error %v)", path, body, want, env.Error.Code, err)
						}
					}
				}
				resp := s.post(t, path, padded(valid)+" ", chunked, 413)
				data, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil || !bytes.Contains(data, []byte("too_large")) {
					t.Errorf("%s oversize reply: %v", path, err)
				}
			}
			invalid := []string{
				`{"kind":"image.build","path":"p"}`, `{"kind":"workflow.build"}`,
				`{"path":"p"}`, `{"kind":"workflow.build","path":"  "}`,
				`{"kind":"workflow.build","path":"p","source":"s"}`,
				`{"kind":"workflow.build","path":"p","source":null}`,
				`{"kind":"workflow.build","path":"p","initiator":null}`,
				`{"kind":"workflow.build","path":"p","path":"q"}`,
				`{"Kind":"workflow.build","path":"p"}`,
			}
			for _, key := range []string{"id", "owner", "title", "status", "params", "created_at", "finished_at"} {
				invalid = append(invalid, opCreate[:len(opCreate)-1]+`,"`+key+`":"x"}`)
			}
			check(opPath, opCreate, invalid...)
			if _, n, err := s.store.List(1, 1); n != 0 || err != nil {
				t.Fatalf("invalid create left %d rows: %v", n, err)
			}
			op, body := s.open(t, padded(opCreate), chunked)
			base := fmt.Sprintf("%s/%d/", opPath, op.ID)
			check(base+"log", opLog, `{"line":null}`, `{"line":42}`, `{"line":"x","line":"y"}`, `{"line":"x","LINE":"y"}`)
			for _, id := range []string{"-1", "0", "abc", "9223372036854775808"} {
				for action, b := range map[string]string{"log": opLog, "finish": opSuccess} {
					rr := call(s.API, "POST", opPath+"/"+id+"/"+action, s.token, b)
					if rr.Code != 400 || errCode(t, rr) != "bad_request" {
						t.Errorf("%s/%s: %d", id, action, rr.Code)
					}
				}
			}
			invalid = []string{
				opSuccess[:len(opSuccess)-1] + "," + opFailure[1:],
				`{"failure":null}`, `{"workflow_result":null}`,
				`{"workflow_result":null,` + opFailure[1:],
				`{"failure":null,` + opSuccess[1:],
				`{"failure":{"message":"bad","code":" "}}`, `{"failure":{"code":"oops","message":""}}`,
				`{"failure":{"message":"bad","code":"x","extra":0}}`,
				strings.Replace(opSuccess, `"created":false`, `"created":false,"extra":0`, 1),
			}
			for _, field := range []string{`"name":"demo",`, `"version":"1",`, `"digest":"abc",`, `"tags":[],`, `,"created":false`} {
				invalid = append(invalid, strings.Replace(opSuccess, field, "", 1))
			}
			for _, value := range []string{`"demo"`, `"1"`, `"abc"`, "[]", "false"} {
				for _, bad := range []string{"null", `" "`} {
					invalid = append(invalid, strings.Replace(opSuccess, value, bad, 1))
				}
			}
			for _, tags := range []string{`["v",null]`, `[3]`, `[{}]`} {
				invalid = append(invalid, strings.Replace(opSuccess, "[]", tags, 1))
			}
			check(base+"finish", opSuccess, invalid...)
			s.stored(t, op.ID, "running")
			s.post(t, base+"log", padded(opLog), chunked, 200).Body.Close()
			s.post(t, base+"finish", padded(opSuccess), chunked, 200).Body.Close()
			body.Close()
			chunk, err := s.store.ReadLog(op.ID, 0)
			if err != nil || strings.Count(chunk.Content, "\n") != 3 {
				t.Error("invalid log mutated data")
			}
			s.stored(t, op.ID, "succeeded")
		})
	}
}

func TestOperationBeforeStart(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"revoke", "stop", "cancel"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := newOperationServer(t, nil)
			reader, writer := io.Pipe()
			defer writer.Close()
			req := httptest.NewRequest("POST", opPath, reader)
			ctx, cancel := context.WithCancel(req.Context())
			defer cancel()
			req.Header.Set("X-Module-Token", s.token)
			rr := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); s.ServeHTTP(rr, req.WithContext(ctx)) }()
			if _, err := io.WriteString(writer, opCreate[:len(opCreate)-1]); err != nil {
				t.Fatal(err)
			}
			switch what {
			case "revoke":
				s.cfg.Tokens.Revoke(s.token)
			case "stop":
				s.StopOperations()
				s.StopOperations()
			case "cancel":
				cancel()
			}
			if _, err := io.WriteString(writer, "}"); err != nil {
				t.Fatal(err)
			}
			writer.Close()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("handler blocked")
			}
			if what == "revoke" && rr.Code != 401 || what == "stop" && rr.Code != 503 {
				t.Fatalf("status %d", rr.Code)
			}
			if _, n, err := s.store.List(1, 1); n != 0 || err != nil {
				t.Fatalf("left %d rows: %v", n, err)
			}
		})
	}
}

type lostOpening struct {
	*httptest.ResponseRecorder
	failWrite bool
}

func (w lostOpening) Write(b []byte) (int, error) {
	if w.failWrite {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(b)
}

func (w lostOpening) FlushError() error {
	if w.failWrite {
		return nil
	}
	return io.ErrClosedPipe
}

func TestOperationLeaseLoss(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"encode", "flush", "unread", "close", "revoke", "stop", "daemon"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := newOperationServer(t, nil)
			status := "failed"
			switch what {
			case "encode", "flush":
				w := lostOpening{httptest.NewRecorder(), what == "encode"}
				done := make(chan struct{})
				go func() {
					defer close(done)
					req := httptest.NewRequest("POST", opPath, strings.NewReader(opCreate))
					req.Header.Set("X-Module-Token", s.token)
					s.ServeHTTP(w, req)
				}()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("failed response did not release lease")
				}
				if strings.Count(w.Body.String(), "\n") > 1 {
					t.Error("multiple envelopes")
				}
			case "unread":
				c := s.rawPost(t, opPath, opCreate, len(opCreate))
				if !testutil.WaitFor(3*time.Second, func() bool { _, n, _ := s.store.List(1, 1); return n == 1 }) {
					t.Fatal("not started")
				}
				c.Close()
			default:
				_, body := s.open(t, opCreate, false)
				switch what {
				case "close":
					body.Close()
				case "revoke":
					s.cfg.Tokens.Revoke(s.token)
				case "daemon":
					close(s.daemonDone)
					s.cfg.Tokens.Revoke(s.token)
					status = "interrupted"
				case "stop":
					s.StopOperations()
					status = "interrupted"
				}
			}
			if !testutil.WaitFor(3*time.Second, func() bool {
				rows, n, err := s.store.List(1, 1)
				return err == nil && n == 1 && rows[0].Status == status
			}) {
				t.Fatalf("operation did not reach %s", status)
			}
			rows, _, _ := s.store.List(1, 1)
			id := rows[0].ID
			s.stored(t, id, status)
			next, _ := s.cfg.Tokens.Mint(operationIdentity())
			if status == "interrupted" {
				if rr := call(s.API, "POST", opPath+"/1/log", next, opLog); rr.Code != 503 {
					t.Fatalf("log during shutdown = %d", rr.Code)
				}
			} else {
				s.rejectWrites(t, id, next)
			}
		})
	}
}

func (s *operationServer) rawPost(t *testing.T, path, body string, n int) net.Conn {
	t.Helper()
	c, err := net.Dial("unix", s.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: core\r\nX-Module-Token: %s\r\nContent-Length: %d\r\nExpect: 100-continue\r\n\r\n", path, s.token, n)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || resp.StatusCode != 100 {
		t.Fatalf("handler did not start: %v", err)
	}
	resp.Body.Close()
	if _, err := io.WriteString(c, body); err != nil {
		t.Fatal(err)
	}
	return c
}

type operationPipeListener struct {
	conn     net.Conn
	accepted bool
}

func (l *operationPipeListener) Accept() (net.Conn, error) {
	if l.accepted {
		return nil, net.ErrClosed
	}
	l.accepted = true
	return l.conn, nil
}

func (l *operationPipeListener) Addr() net.Addr { return l.conn.LocalAddr() }
func (l *operationPipeListener) Close() error   { return nil }

func (s *operationServer) stopReadingAfterOpeningChunk(t *testing.T) {
	t.Helper()
	// An unbuffered pipe blocks even the five-byte final HTTP chunk.
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	if err := s.server.Serve(&operationPipeListener{conn: server}); err != net.ErrClosed {
		t.Fatal(err)
	}
	if err := client.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
		t.Fatal(err)
	}
	req := s.request(t, opPath, opCreate, false)
	if err := req.Write(client); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(client)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !reflect.DeepEqual(resp.TransferEncoding, []string{"chunked"}) {
		t.Fatalf("expected chunked opening, got %s %v", resp.Status, resp.TransferEncoding)
	}
	var n int
	if _, err := fmt.Fscanf(r, "%x\n", &n); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, n+2)
	if _, err := io.ReadFull(r, chunk); err != nil || string(chunk[n:]) != "\r\n" {
		t.Fatalf("incomplete opening chunk: %v", err)
	}
	if readOperation(t, chunk[:n]).Status != operations.StatusRunning {
		t.Fatal("expected running operation")
	}
}

func TestOperationBlockedIO(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"body", "opening", "closing", "finish"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := newOperationServer(t, nil)
			path, body := opPath, opCreate
			switch what {
			case "body":
				s.rawPost(t, path, "{", len(body))
			case "closing":
				s.stopReadingAfterOpeningChunk(t)
			case "opening", "finish":
				large := strings.Repeat("<", 512<<10)
				if what == "opening" {
					body = strings.Replace(opCreate, "/missing", large, 1)
				} else {
					op, _ := s.open(t, opCreate, false)
					path = fmt.Sprintf("%s/%d/finish", opPath, op.ID)
					body = strings.Replace(opSuccess, "abc", large, 1)
				}
				c := s.rawPost(t, path, body, len(body))
				// The first byte proves the response started. Leave the remaining megabytes unread.
				if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s.StopOperations()
			if err := s.server.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}
			rows, n, err := s.store.List(1, 1)
			if err != nil {
				t.Fatal(err)
			}
			switch what {
			case "body":
				if n != 0 {
					t.Fatal("partial body created a row")
				}
			case "opening", "closing":
				if n != 1 || rows[0].Status != "interrupted" {
					t.Fatal("expected interrupted opening")
				}
			case "finish":
				if n != 1 || rows[0].Status != "succeeded" {
					t.Fatal("accepted outcome lost")
				}
			}
		})
	}
}

func TestOperationFinishRace(t *testing.T) {
	t.Parallel()
	t.Run("competing writes", func(t *testing.T) {
		t.Parallel()
		s := newOperationServer(t, nil)
		op, _ := s.open(t, opCreate, false)
		base := fmt.Sprintf("%s/%d/", opPath, op.ID)
		start := make(chan struct{})
		type reply struct {
			action string
			status int
		}
		const count = 32
		replies := make(chan reply, count)
		for i := range count {
			go func() {
				action, b := "log", opLog
				if i%2 == 0 {
					action, b = "finish", opSuccess
				}
				<-start
				replies <- reply{action, call(s.API, "POST", base+action, s.token, b).Code}
			}()
		}
		close(start)
		accepted := map[string]int{}
		timeout := time.After(5 * time.Second)
		for range count {
			select {
			case r := <-replies:
				if r.status == 200 {
					accepted[r.action]++
				} else if r.status != 404 {
					t.Errorf("%s status %d", r.action, r.status)
				}
			case <-timeout:
				t.Fatal("sender blocked")
			}
		}
		chunk, err := s.store.ReadLog(op.ID, 0)
		lines := strings.Split(strings.TrimSuffix(chunk.Content, "\n"), "\n")
		if err != nil || accepted["finish"] != 1 || !strings.HasPrefix(lines[len(lines)-1], "succeeded in ") || len(lines) != accepted["log"]+2 {
			t.Fatalf("accepted %v, log %q, err %v", accepted, chunk.Content, err)
		}
	})
	t.Run("lost finish reply", func(t *testing.T) {
		t.Parallel()
		s := newOperationServer(t, nil)
		op, body := s.open(t, opCreate, false)
		s.operationsMu.Lock()
		done := s.activeOperations[op.ID].done
		s.operationsMu.Unlock()
		tx, err := s.store.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		req := s.request(t, fmt.Sprintf("%s/%d/finish", opPath, op.ID), opSuccess, false)
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		dropped := make(chan error, 1)
		go func() {
			resp, err := s.client.Do(req.WithContext(ctx))
			if resp != nil {
				resp.Body.Close()
			}
			dropped <- err
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("finish not accepted")
		}
		cancel()
		if err := <-dropped; err == nil {
			t.Fatal("replied before persistence")
		}
		body.Close()
		s.cfg.Tokens.Revoke(s.token)
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if !testutil.WaitFor(3*time.Second, func() bool { rec, ok, err := s.store.Get(op.ID); return err == nil && ok && rec.Status == "succeeded" }) {
			t.Fatal("accepted result was lost")
		}
	})
}

func TestOperationFinishPersistence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, trigger, finish string
	}{
		{"rejected", `BEFORE UPDATE ON operations BEGIN SELECT RAISE(ABORT,'private failure'); END`, opSuccess},
		{"missing", `AFTER UPDATE ON operations BEGIN DELETE FROM operations WHERE id=NEW.id; END`, opSuccess},
		{"mismatch", `AFTER UPDATE ON operations BEGIN UPDATE operations SET result='{}' WHERE id=NEW.id; END`, opSuccess},
		{"failure", `AFTER UPDATE ON operations BEGIN UPDATE operations SET error_code='other' WHERE id=NEW.id; END`, opFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newOperationServer(t, nil)
			op, body := s.open(t, opCreate, false)
			if _, err := s.store.DB.Exec("CREATE TRIGGER reject_finish " + tc.trigger); err != nil {
				t.Fatal(err)
			}
			rr := call(s.API, "POST", fmt.Sprintf("%s/%d/finish", opPath, op.ID), s.token, tc.finish)
			if rr.Code != 500 || errCode(t, rr) != "internal" || strings.Contains(rr.Body.String(), "private") || strings.Contains(rr.Body.String(), s.token) {
				t.Fatalf("wanted masked infrastructure error, got %d", rr.Code)
			}
			if _, err := io.ReadAll(body); err != nil {
				t.Fatal(err)
			}
			s.rejectWrites(t, op.ID, s.token)
			if _, err := s.store.DB.Exec("DROP TRIGGER reject_finish"); err != nil {
				t.Fatal(err)
			}
			if tc.name == "rejected" {
				s.stored(t, op.ID, "running")
				if n, err := s.store.MarkInterrupted(); n != 1 || err != nil {
					t.Fatalf("recovered %d rows: %v", n, err)
				}
				s.stored(t, op.ID, "interrupted")
			}
		})
	}
}

type operationDeadlineWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *operationDeadlineWriter) SetWriteDeadline(d time.Time) error {
	w.deadline = d
	return nil
}

func TestOperationEarlyDeadline(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg})
	valid, _ := reg.Mint(operationIdentity())
	forbidden, _ := reg.Mint(module(modproto.PermOperationsWrite))
	for _, path := range []string{opPath, opPath + "/1/log", opPath + "/1/finish"} {
		for status, tok := range map[int]string{401: "", 403: forbidden, 503: valid} {
			req := httptest.NewRequest("POST", path, nil)
			req.Header.Set("X-Module-Token", tok)
			w := &operationDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			before := time.Now()
			a.ServeHTTP(w, req)
			if w.Code != status || w.deadline.Before(before.Add(4*time.Second)) || w.deadline.After(time.Now().Add(4*time.Second)) {
				t.Errorf("%s: status %d, want %d with four-second write deadline, got %v", path, w.Code, status, w.deadline)
			}
		}
	}
}

func TestOperationDuplicateFields(t *testing.T) {
	t.Parallel()
	for name, invalid := range map[string]string{
		"duplicate code":    `{"failure":{"code":"x","code":null,"message":"bad"}}`,
		"nested alias":      `{"failure":{"code":"x","Code":null,"message":"bad"}}`,
		"nested escaped":    `{"failure":{"code":"x","\u0063ode":null,"message":"bad"}}`,
		"merged results":    `{"workflow_result":{"name":"n","version":"1"},"workflow_result":{"digest":"d","tags":[],"created":false}}`,
		"duplicate created": strings.Replace(opSuccess, `"created":false`, `"created":true,"created":false`, 1),
		"case alias":        strings.Replace(opSuccess, `"digest"`, `"Digest"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newOperationServer(t, nil)
			op, _ := s.open(t, opCreate, false)
			path := fmt.Sprintf("%s/%d/finish", opPath, op.ID)
			rr := call(s.API, "POST", path, s.token, invalid)
			if rr.Code != 400 || errCode(t, rr) != "bad_request" {
				t.Errorf("status %d, want 400 bad_request", rr.Code)
			}
			s.stored(t, op.ID, "running")
			if rr = call(s.API, "POST", path, s.token, opSuccess); rr.Code != 200 {
				t.Fatal("valid finish refused")
			}
		})
	}
}
