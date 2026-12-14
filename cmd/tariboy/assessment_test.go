package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/assessments"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
)

// serveRoutes answers every request on a new unix socket with result and
// records "METHOD path?query".
func serveRoutes(t *testing.T, result string) (string, func() []string) {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "d.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var routes []string
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		routes = append(routes, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":` + result + `}`))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return sock, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), routes...)
	}
}

func TestAssessmentRunsTheAssessmentClient(t *testing.T) {
	isolate(t)
	sock, routes := serveRoutes(t, `{"assessments":[]}`)
	out, errOut, code := runCLI(t, "--socket", sock, "assessment", "ls", "--agent", "dev", "--json")
	if got := routes(); code != 0 || len(got) != 1 || got[0] != "GET /api/assessments?agent=dev" {
		t.Fatalf("operator ls: code=%d stdout=%q stderr=%q routes=%q", code, out, errOut, got)
	}
	_, errOut, code = runCLI(t, "--socket", sock, "assessment", "add", "--file", "-")
	if code != 2 || !strings.Contains(errOut, "operators cannot record assessments") {
		t.Fatalf("operator add: code=%d stderr=%q", code, errOut)
	}

	tools, toolRoutes := serveRoutes(t, `{"assessments":[]}`)
	t.Setenv("TARIBOY_TOOLS_SOCKET", tools)
	file := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(file, []byte(`{"summary":"s"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code = runCLI(t, "assessment", "add", "--file", file, "--json")
	if got := toolRoutes(); code != 0 || len(got) != 1 || got[0] != "POST /tools/assessment/add?" {
		t.Fatalf("agent add: code=%d stdout=%q stderr=%q routes=%q", code, out, errOut, got)
	}
}

// Sequential because isolate changes the environment.
func TestAssessmentsModuleCommandsOffline(t *testing.T) {
	isolate(t)
	for _, state := range []string{"before installation", "installed", "off"} {
		switch state {
		case "installed":
			installModuleManifest(t, assessments.Manifest(version.Version))
		case "off":
			t.Setenv("TARIBOY_MODULES", "off")
		}
		for _, tc := range []struct {
			args []string
			want []string
		}{
			{[]string{"--help"}, []string{"Read assessments of iterations and tasks", "Task, agent, image, workflow and server metrics"}},
			{[]string{"assessment", "--help"}, []string{"assessment ls", "assessment show", "assessment add"}},
			{[]string{"metrics", "--help"}, []string{"task", "server"}},
		} {
			out, stderr, code := runCLI(t, tc.args...)
			for _, want := range tc.want {
				if code != 0 || stderr != "" || !strings.Contains(out, want) {
					t.Fatalf("%s %v = %d %q %q, want %q", state, tc.args, code, out, stderr, want)
				}
			}
		}
	}
}

// Sequential because isolate changes the environment.
func TestMetricsCLI(t *testing.T) {
	isolate(t)
	installModuleManifest(t, assessments.Manifest(version.Version))
	for _, tc := range []struct {
		args          []string
		result, route string
		table, fields []string
	}{
		{[]string{"task", "OLD-1"},
			`{"key":"DEV-1","title":"one","lead_time_s":5400,"quality":null,"agents":[{"agent":"alice","images":[{"image_ref":"developer:latest","image_version":"1.0.0"}]}]}`,
			"GET /api/metrics/tasks/OLD-1?",
			[]string{"DEV-1 one", "lead time", "1h 30m", "quality", "-", "alice", "developer:latest", "1.0.0"},
			[]string{`"key":"DEV-1"`, `"lead_time_s":5400`, `"quality":null`}},
		{[]string{"server", "-a", "alice", "--image", "developer:1.0.0", "-w", "none", "-s", "2026-01-01T00:00:00Z", "--until", "2026-02-01T00:00:00Z"},
			`{"total":{"usage":{"cost_usd":0.25},"tasks":{"lead_time_median_s":5400,"lead_time_avg_s":null}},"agents":[{"name":"alice"}],"images":[{"name":"developer","version":"1.0.0"}],"workflows":[{"name":"none"}]}`,
			"GET /api/metrics?agent=alice&image=developer%3A1.0.0&since=2026-01-01T00%3A00%3A00Z&until=2026-02-01T00%3A00%3A00Z&workflow=none",
			[]string{"total", "alice", "developer", "1.0.0", "none", "1h 30m", "0.25"},
			[]string{`"lead_time_median_s":5400`, `"lead_time_avg_s":null`, `"cost_usd":0.25`}},
	} {
		sock, routes := serveRoutes(t, tc.result)
		args := append([]string{"--socket", sock, "metrics"}, tc.args...)
		out, stderr, code := runCLI(t, args...)
		for _, want := range tc.table {
			if code != 0 || stderr != "" || !strings.Contains(out, want) {
				t.Fatalf("%v = %d %q %q, want %q", args, code, out, stderr, want)
			}
		}
		out, stderr, code = runCLI(t, append(args, "--json")...)
		for _, field := range tc.fields {
			if code != 0 || stderr != "" || !json.Valid([]byte(out)) || !strings.Contains(out, field) {
				t.Fatalf("%v --json = %d %q %q, want %q", args, code, out, stderr, field)
			}
		}
		if got := routes(); !slices.Equal(got, []string{tc.route, tc.route}) {
			t.Fatalf("%v routes = %v", args, got)
		}
	}
}
