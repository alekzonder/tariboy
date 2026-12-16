package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	referenceVersion     = "0123456789abcdef0123456789abcdef"
	nextReferenceVersion = "abcdef0123456789abcdef0123456789"
)

type referenceTransport func(*http.Request) *http.Response

func (f referenceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	return f(req), nil
}

func referenceClient(t *testing.T, method string, reply func(int, *http.Request) *http.Response) *Client {
	t.Helper()
	c := NewClient("", "sentinel")
	calls := 0
	c.http.Transport = referenceTransport(func(r *http.Request) *http.Response {
		if r.Method != method || r.URL.Path != modproto.APIPrefix+"agent-references" || r.Header.Get("Authorization") != "Bearer sentinel" {
			t.Fatal("wrong reference request")
		}
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > callTimeout {
			t.Fatal("missing call timeout")
		}
		calls++
		if method == http.MethodPatch && calls > 1 {
			t.Fatal("retried a patch")
		}
		return reply(calls, r)
	})
	return c
}

func referenceResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {"/other"}}}
}

func referenceList(n int) []modproto.AgentReference {
	pairs := make([]modproto.AgentReference, n)
	for i := range pairs {
		pairs[i] = modproto.AgentReference{Name: fmt.Sprintf("agent-%04d", i), Incarnation: fmt.Sprintf("%032x", i)}
	}
	return pairs
}

func referencePageBody(t *testing.T, version string, refs []modproto.AgentReference, total int64) string {
	t.Helper()
	b, err := json.Marshal(modproto.AgentReferencePage{Version: version, References: refs, Total: total})
	if err != nil {
		t.Fatal(err)
	}
	return `{"ok":true,"result":` + string(b) + "}\n"
}

func TestClientAgentReferences(t *testing.T) {
	t.Parallel()
	for _, split := range []int{500, 1} {
		t.Run(strconv.Itoa(split), func(t *testing.T) {
			want := referenceList(501)
			if split == 1 {
				// Neither large pair fits on the same page as the other.
				want[0].Name += strings.Repeat("a", 1<<20)
				want[1].Name += strings.Repeat("b", 1<<20)
			}
			c := referenceClient(t, "GET", func(call int, r *http.Request) *http.Response {
				q := r.URL.Query()
				if q.Get("limit") != "500" {
					t.Fatal("wrong page size")
				}
				switch call {
				case 1:
					if q.Get("offset") != "0" || q.Has("version") {
						t.Fatalf("first query: %v", q)
					}
					return referenceResponse(200, referencePageBody(t, referenceVersion, want[:split], 501))
				case 2:
					if q.Get("offset") != strconv.Itoa(split) || q.Get("version") != referenceVersion {
						t.Fatalf("continuation: %v", q)
					}
					return referenceResponse(200, referencePageBody(t, referenceVersion, want[split:], 501))
				default:
					t.Fatal("extra page")
					return nil
				}
			})
			got, err := c.AgentReferences(t.Context())
			if err != nil || len(got.References) != 501 || got.Total != 501 || got.Version != referenceVersion || !slices.Equal(got.References, want) {
				t.Fatalf("got %d of %d references, version %q, err %v", len(got.References), got.Total, got.Version, err)
			}
		})
	}
	for _, version := range []string{"0", referenceVersion} {
		c := referenceClient(t, "GET", func(_ int, _ *http.Request) *http.Response {
			return referenceResponse(200, referencePageBody(t, version, referenceList(0), 0))
		})
		got, err := c.AgentReferences(t.Context())
		if err != nil || got.References == nil || len(got.References) != 0 || got.Total != 0 || got.Version != version {
			t.Fatalf("empty set = %+v, %v", got, err)
		}
	}
}

func TestClientAgentReferencesRejectsPartialSet(t *testing.T) {
	t.Parallel()
	refs := referenceList(3)
	first := referencePageBody(t, referenceVersion, refs[1:2], 2)
	last := referencePageBody(t, referenceVersion, refs[2:], 2)
	entry, err := json.Marshal(refs[2])
	if err != nil {
		t.Fatal(err)
	}
	change := func(old, new string) string { return strings.Replace(last, old, new, 1) }
	for name, broken := range map[string]string{
		"order":                change("agent-0002", "agent-0000"),
		"duplicate name":       change("agent-0002", "agent-0001"),
		"no progress":          referencePageBody(t, referenceVersion, refs[:0], 2),
		"overrun":              referencePageBody(t, referenceVersion, append(refs[2:], modproto.AgentReference{Name: "z", Incarnation: referenceVersion}), 2),
		"total":                change(`"total":2`, `"total":3`),
		"fraction":             change(`"total":2`, `"total":2.0`),
		"version":              change(referenceVersion, nextReferenceVersion),
		"null array":           referencePageBody(t, referenceVersion, nil, 2),
		"null entry":           change(string(entry), "null"),
		"bad name":             change("agent-0002", "x&y"),
		"bad incarnation":      change(refs[2].Incarnation, "x"),
		"missing key":          change(`,"total":2`, ""),
		"extra pair key":       change(`"name":`, `"other":1,"name":`),
		"duplicate pair key":   change(`"name":`, `"na\u006de":"a","name":`),
		"duplicate result key": change(`"total":`, `"total":2,"total":`),
		"mixed":                change(`"ok":true`, `"ok":true,"error":null`),
		"trailing":             last + "{}",
		"too large":            last + strings.Repeat(" ", modproto.MaxAgentReferenceBytes+1-len(last)),
	} {
		t.Run(name, func(t *testing.T) {
			rejectReferencePages(t, first, broken)
		})
	}
	for name, broken := range map[string]string{
		"bad first version": referencePageBody(t, "x", refs, 3),
		"initial but held":  referencePageBody(t, "0", refs, 3),
		"too many":          referencePageBody(t, referenceVersion, referenceList(501), 501),
		"negative":          referencePageBody(t, referenceVersion, refs[:0], -1),
		"unsorted":          referencePageBody(t, referenceVersion, []modproto.AgentReference{refs[1], refs[0]}, 2),
		"null":              referencePageBody(t, "0", nil, 0),
	} {
		t.Run(name, func(t *testing.T) { rejectReferencePages(t, broken) })
	}
	rejectReferencePages(t, referencePageBody(t, referenceVersion, refs, math.MaxInt64), last)
	c := referenceClient(t, "GET", func(call int, _ *http.Request) *http.Response {
		if call == 1 {
			return referenceResponse(200, first)
		}
		if call != 2 {
			t.Fatal("retried a conflicted page")
		}
		return referenceResponse(409, `{"ok":false,"error":{"code":"reference_conflict","message":"changed","details":{}}}`)
	})
	got, err := c.AgentReferences(t.Context())
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != 409 || ce.Code != modproto.CodeReferenceConflict || got.References != nil || got.Version != "" || got.Total != 0 {
		t.Fatalf("conflicted continuation = %+v, %v", got, err)
	}
}

func rejectReferencePages(t *testing.T, bodies ...string) {
	t.Helper()
	c := referenceClient(t, "GET", func(call int, _ *http.Request) *http.Response {
		if call > len(bodies) {
			t.Fatal("continued after invalid page")
		}
		return referenceResponse(200, bodies[call-1])
	})
	got, err := c.AgentReferences(t.Context())
	if err == nil || got.References != nil || got.Version != "" || got.Total != 0 {
		t.Fatalf("expected no partial result, got %d references, %v", len(got.References), err)
	}
}

func TestClientAgentReferencePatch(t *testing.T) {
	t.Parallel()
	const ack = `{"ok":true,"result":{"version":"` + nextReferenceVersion + `"}}`
	const conflict = `{"ok":false,"error":{"code":"reference_conflict","message":"sentinel"}}`
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	req := modproto.AgentReferencePatch{Version: referenceVersion}
	c := referenceClient(t, "PATCH", func(_ int, r *http.Request) *http.Response {
		if d, _ := r.Context().Deadline(); !d.Equal(deadline) || r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
			t.Error("wrong patch deadline or headers")
		}
		var payload modproto.AgentReferencePatch
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Version != req.Version || payload.Validate() != nil {
			t.Fatalf("bad empty patch: %+v, %v", payload, err)
		}
		return referenceResponse(200, ack)
	})
	if got, err := c.PatchAgentReferences(ctx, req); err != nil || got.Version != nextReferenceVersion {
		t.Fatalf("ack: %+v, %v", got, err)
	}
	for _, code := range []string{modproto.CodeReferenceConflict, modproto.CodeAgentChanged, modproto.CodeAgentRemoving} {
		c := referenceClient(t, "PATCH", func(_ int, _ *http.Request) *http.Response {
			return referenceResponse(409, strings.Replace(conflict, "reference_conflict", code, 1))
		})
		got, err := c.PatchAgentReferences(t.Context(), req)
		var ce *CoreError
		if got.Version != "" || !errors.As(err, &ce) || ce.Status != 409 || ce.Code != code || strings.Contains(err.Error(), "sentinel") {
			t.Fatalf("expected sanitized %s: %v", code, err)
		}
	}
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"redirect", 307, ack},
		{"partial", 206, ack},
		{"unchanged", 200, strings.Replace(ack, nextReferenceVersion, referenceVersion, 1)},
		{"initial", 200, strings.Replace(ack, nextReferenceVersion, "0", 1)},
		{"malformed", 200, strings.Replace(ack, nextReferenceVersion, "X", 1)},
		{"missing", 200, `{"ok":true,"result":{}}`},
		{"duplicate", 200, strings.Replace(ack, `"version":`, `"version":"0","version":`, 1)},
		{"extra", 200, ack + "{}"},
		{"interrupted", 200, ack},
		{"wrong status", 500, conflict},
		{"null details", 409, strings.Replace(conflict, `"message":`, `"details":null,"message":`, 1)},
		{"wrong code", 409, strings.Replace(conflict, "reference_conflict", "other", 1)},
		{"no message", 409, strings.Replace(conflict, `,"message":"sentinel"`, "", 1)},
		{"ambiguous", 409, strings.Replace(conflict, `"ok":false`, `"ok":false,"result":null`, 1)},
		{"duplicate code", 409, strings.Replace(conflict, `"code":`, `"code":"other","code":`, 1)},
		{"trailing failure", 409, conflict + "1"},
		{"large failure", 409, conflict + strings.Repeat(" ", maxErrorBody)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := referenceClient(t, "PATCH", func(_ int, _ *http.Request) *http.Response {
				res := referenceResponse(tc.status, tc.body)
				if tc.name == "interrupted" {
					res.Body = io.NopCloser(io.MultiReader(res.Body, iotest.ErrReader(io.ErrUnexpectedEOF)))
				}
				return res
			})
			got, err := c.PatchAgentReferences(t.Context(), req)
			var ce *CoreError
			if got.Version != "" || err == nil || errors.As(err, &ce) {
				t.Fatalf("accepted malformed reply: %+v, %v", got, err)
			}
		})
	}
}

func TestAgentReferenceBatch(t *testing.T) {
	t.Parallel()
	pairs := referenceList(504)
	pairs[1].Name += "-second-agent"
	// With the initial version the first two pairs exactly fill the request.
	overhead := pairs[0].JSONSize() - len(pairs[0].Name)
	pairs[0].Name = strings.Repeat("x", modproto.AgentReferencePatchBudget("0")-pairs[1].JSONSize()-1-overhead)
	for _, release := range []bool{false, true} {
		var got []modproto.AgentReference
		version := "0"
		for _, want := range []int{2, 500, 2} {
			req := modproto.AgentReferencePatch{Version: version, Hold: pairs[len(got):]}
			if release {
				req.Release, req.Hold = req.Hold, nil
			}
			batch, err := AgentReferenceBatch(req)
			part := batch.Hold
			if release {
				part = batch.Release
			}
			if err != nil || batch.Version != version || len(part) != want || batch.Validate() != nil {
				t.Fatalf("want %d pairs, got %d, %v", want, len(part), err)
			}
			if version == "0" {
				b, err := json.Marshal(batch)
				if err != nil || len(b) != modproto.MaxAgentReferenceBytes {
					t.Fatalf("encoded %d bytes, %v", len(b), err)
				}
			}
			got = append(got, part...)
			version = fmt.Sprintf("%032x", len(got))
		}
		if !slices.Equal(got, pairs) {
			t.Error("changed pair sequence")
		}
	}
	full := modproto.AgentReferencePatch{Version: referenceVersion, Hold: pairs[:2]}
	if batch, err := AgentReferenceBatch(full); err != nil || len(batch.Hold) != 1 {
		t.Fatalf("full version selected %d pairs, %v", len(batch.Hold), err)
	}
	empty, err := AgentReferenceBatch(modproto.AgentReferencePatch{Version: "0"})
	if err != nil || empty.Validate() != nil {
		t.Fatalf("empty batch: %+v, %v", empty, err)
	}
	c := referenceClient(t, "PATCH", func(_ int, _ *http.Request) *http.Response {
		t.Fatal("sent invalid request")
		return nil
	})
	for _, request := range []modproto.AgentReferencePatch{full, {Version: "0", Hold: pairs[2:]}} {
		if _, err := c.PatchAgentReferences(t.Context(), request); err == nil {
			t.Error("silently shortened oversized patch")
		}
	}
	large := pairs[0]
	large.Name = strings.Repeat("x", modproto.AgentReferencePageBudget(referenceVersion, math.MaxInt64)-overhead+1)
	for _, request := range []modproto.AgentReferencePatch{
		{Version: "0", Hold: []modproto.AgentReference{large}},
		{Version: "0", Hold: pairs[1:2], Release: pairs[2:3]},
		{Version: "0", Hold: []modproto.AgentReference{pairs[1], pairs[1]}},
		{Version: "invalid"},
	} {
		if _, err := AgentReferenceBatch(request); err == nil {
			t.Error("invalid batch")
		}
		if _, err := c.PatchAgentReferences(t.Context(), request); err == nil {
			t.Error("invalid patch")
		}
	}
}
