package plugins

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Remove lets lifecycle tests request an unconditional stop and removal.
func (h *Host) Remove(name string) error {
	return h.RemoveForOperator(name, true)
}

// TestMain lets the test binary re-exec itself as a real plugin process (no
// python in `go test`). The execRunner spawns os.Args[0] with TARIBOY_FAKE_PLUGIN=1.
func TestMain(m *testing.M) {
	switch os.Getenv("TARIBOY_FAKE_PLUGIN") {
	case "1":
		fakePluginMain()
		return
	case "silent":
		// Carry-forward 2 helper: a stubborn plugin that never prints a
		// handshake and ignores SIGTERM, so only a SIGKILL to its process
		// group reaps it. Used to prove the handshake-timeout kill path.
		silentPluginMain()
		return
	case "module":
		fakeModuleMain()
		return
	}
	os.Exit(m.Run())
}

// fakePluginMain is a minimal mail-source+sink plugin: it prints its
// handshake line, listens on the assigned socket, serves /health and /deliver.
func fakePluginMain() {
	name := os.Getenv("TARIBOY_PLUGIN_NAME")
	sock := os.Getenv("TARIBOY_PLUGIN_SOCKET")
	fmt.Printf(`{"name":%q,"version":"0.0.1","types":["mail-source","mail-sink"],"protocol_version":1,"socket":%q}`+"\n", name, sock)
	os.Stdout.Sync()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("/deliver", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(200)
	})
	_ = http.Serve(ln, mux)
}

// silentPluginMain prints no handshake and ignores SIGTERM, blocking forever.
// The supervisor must time out the handshake and SIGKILL the process group.
func silentPluginMain() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGTERM)
	select {} // block until SIGKILL
}

// Environment of the fake protocol 2 module (TARIBOY_FAKE_PLUGIN=module).
const (
	// fakeModuleLogEnv names the file the module appends its records to:
	// "start <pid>", "hook <name> <reason>" and "signal TERM".
	fakeModuleLogEnv = "TARIBOY_FAKE_MODULE_LOG"
	// fakeModuleHangEnv names a hook the module never answers.
	fakeModuleHangEnv = "TARIBOY_FAKE_MODULE_HANG"
	// fakeModuleIgnoreTermEnv makes the module record SIGTERM and keep running.
	fakeModuleIgnoreTermEnv = "TARIBOY_FAKE_MODULE_IGNORE_TERM"
	// fakeModuleSetsidEnv makes the module start its own session, like a
	// plugin process the host spawned.
	fakeModuleSetsidEnv = "TARIBOY_FAKE_MODULE_SETSID"
	// fakeModuleSlowEnv names a hook the module answers after one second,
	// recording "hook done <name>" just before the answer.
	fakeModuleSlowEnv = "TARIBOY_FAKE_MODULE_SLOW"
	// fakeModuleChildEnv makes the module start a member of its process
	// group that ignores SIGTERM, recording "child <pid>".
	fakeModuleChildEnv = "TARIBOY_FAKE_MODULE_CHILD"
)

// startIgnoringChild starts the silent helper (it ignores SIGTERM) in the
// module's process group and records its pid.
func startIgnoringChild() {
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), "TARIBOY_FAKE_PLUGIN=silent")
	if err := child.Start(); err != nil {
		return
	}
	f, err := os.OpenFile(os.Getenv(fakeModuleLogEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintf(f, "child %d\n", child.Process.Pid)
		f.Close()
	}
}

// fakeModuleMain is a protocol 2 module. It prints its handshake and serves
// /health, /commands/..., /tools/..., /deliver and /hooks/... on the
// assigned socket.
// It records its start, every hook call and SIGTERM (after which it exits) in
// the file named by fakeModuleLogEnv.
func fakeModuleMain() {
	name := os.Getenv("TARIBOY_PLUGIN_NAME")
	sock := os.Getenv("TARIBOY_PLUGIN_SOCKET")
	hang := os.Getenv(fakeModuleHangEnv)
	slow := os.Getenv(fakeModuleSlowEnv)
	if os.Getenv(fakeModuleSetsidEnv) != "" {
		_, _ = syscall.Setsid()
	}
	if os.Getenv(fakeModuleChildEnv) != "" {
		startIgnoringChild()
	}
	record := func(line string) {
		f, err := os.OpenFile(os.Getenv(fakeModuleLogEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		fmt.Fprintln(f, line)
		f.Close()
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	go func() {
		<-sigs
		record("signal TERM")
		if os.Getenv(fakeModuleIgnoreTermEnv) != "" {
			select {} // only SIGKILL ends it
		}
		os.Exit(0)
	}()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(1)
	}
	record(fmt.Sprintf("start %d", os.Getpid()))
	fmt.Printf(`{"name":%q,"version":"1.0.0","types":[],"protocol_version":2,"socket":%q}`+"\n", name, sock)
	os.Stdout.Sync()
	ok := func(w http.ResponseWriter, result map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("/commands/", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"module": name, "command": strings.TrimPrefix(r.URL.Path, "/commands/"), "pid": os.Getpid()})
	})
	mux.HandleFunc("/tools/", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"module": name, "path": r.URL.Path, "agent": r.Header.Get("X-Tariboy-Agent"), "pid": os.Getpid()})
	})
	mux.HandleFunc("/deliver", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Letter struct {
				ID string `json:"id"`
			} `json:"letter"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		record("deliver " + body.Letter.ID)
		ok(w, map[string]any{})
	})
	mux.HandleFunc("/hooks/", func(w http.ResponseWriter, r *http.Request) {
		hook := strings.TrimPrefix(r.URL.Path, "/hooks/")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		reason, _ := body["reason"].(string)
		record(strings.TrimSpace("hook " + hook + " " + reason))
		if hook == hang {
			<-r.Context().Done()
			return
		}
		if hook == slow {
			time.Sleep(time.Second)
			record("hook done " + hook)
		}
		ok(w, map[string]any{"hook": hook})
	})
	_ = http.Serve(ln, mux)
}
