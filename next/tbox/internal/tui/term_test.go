package tui

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/term"
)

// fakeSys records what openWith does to the process and the terminal.
type fakeSys struct {
	mu        sync.Mutex
	ttys      map[uintptr]bool
	raw       int
	restores  int
	notified  []os.Signal
	ch        chan<- os.Signal
	stopped   bool
	raised    []os.Signal
	raisedSig chan os.Signal
}

func newFakeSys(ttys ...uintptr) *fakeSys {
	f := &fakeSys{ttys: map[uintptr]bool{}, raisedSig: make(chan os.Signal, 1)}
	for _, fd := range ttys {
		f.ttys[fd] = true
	}
	return f
}

func (f *fakeSys) sys() sysDeps {
	return sysDeps{
		isTerminal: func(fd int) bool { return f.ttys[uintptr(fd)] },
		makeRaw: func(int) (*term.State, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.raw++
			return &term.State{}, nil
		},
		restore: func(int, *term.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.restores++
			return nil
		},
		notify: func(c chan<- os.Signal, sig ...os.Signal) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.ch, f.notified = c, sig
		},
		stop: func(chan<- os.Signal) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.stopped = true
		},
		raise: func(s os.Signal) {
			f.mu.Lock()
			f.raised = append(f.raised, s)
			f.mu.Unlock()
			f.raisedSig <- s
		},
	}
}

func pipeFiles(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r, w
}

func TestOpenRequiresTerminalOutput(t *testing.T) {
	in, out := pipeFiles(t)
	f := newFakeSys(in.Fd())
	if _, err := openWith(in, out, f.sys()); !errors.Is(err, ErrNoTerminal) {
		t.Fatalf("output not a terminal: got %v", err)
	}
	if f.raw != 0 {
		t.Fatal("raw mode entered without a terminal output")
	}
	f = newFakeSys(out.Fd())
	if _, err := openWith(in, out, f.sys()); !errors.Is(err, ErrNoTerminal) {
		t.Fatalf("input not a terminal: got %v", err)
	}
}

func TestSignalRestoresTerminalAndReraises(t *testing.T) {
	in, out := pipeFiles(t)
	f := newFakeSys(in.Fd(), out.Fd())
	tt, err := openWith(in, out, f.sys())
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	want := map[os.Signal]bool{syscall.SIGTERM: true, syscall.SIGHUP: true, syscall.SIGQUIT: true, syscall.SIGINT: true}
	for _, s := range f.notified {
		delete(want, s)
	}
	ch := f.ch
	f.mu.Unlock()
	if len(want) != 0 {
		t.Fatalf("signals not caught: %v", want)
	}
	ch <- syscall.SIGTERM
	select {
	case s := <-f.raisedSig:
		if s != syscall.SIGTERM {
			t.Fatalf("raised %v", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("signal not re-raised")
	}
	f.mu.Lock()
	restores, stopped := f.restores, f.stopped
	f.mu.Unlock()
	if restores != 1 || !stopped {
		t.Fatalf("restores=%d stopped=%v", restores, stopped)
	}
	_ = tt.Close()
	if f.restores != 1 {
		t.Fatalf("Close after signal restored again: %d", f.restores)
	}
}

func TestCloseStopsSignals(t *testing.T) {
	in, out := pipeFiles(t)
	f := newFakeSys(in.Fd(), out.Fd())
	tt, err := openWith(in, out, f.sys())
	if err != nil {
		t.Fatal(err)
	}
	_ = tt.Close()
	_ = tt.Close()
	if !f.stopped || f.restores != 1 {
		t.Fatalf("stopped=%v restores=%d", f.stopped, f.restores)
	}
	if len(f.raised) != 0 {
		t.Fatalf("raised %v", f.raised)
	}
}

// TestSignalQueuedAtCloseIsReraised checks that a signal that arrives while
// Close runs is not lost when the watcher sees done first.
func TestSignalQueuedAtCloseIsReraised(t *testing.T) {
	for i := 0; i < 50; i++ {
		in, out := pipeFiles(t)
		f := newFakeSys(in.Fd(), out.Fd())
		sys := f.sys()
		stop := sys.stop
		// The signal is delivered just before Close stops the notification.
		sys.stop = func(c chan<- os.Signal) {
			f.mu.Lock()
			ch := f.ch
			f.mu.Unlock()
			select {
			case ch <- syscall.SIGTERM:
			default:
			}
			stop(c)
		}
		tt, err := openWith(in, out, sys)
		if err != nil {
			t.Fatal(err)
		}
		_ = tt.Close()
		select {
		case s := <-f.raisedSig:
			if s != syscall.SIGTERM {
				t.Fatalf("raised %v", s)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("run %d: signal queued at Close was dropped", i)
		}
	}
}

func TestTerminalStream(t *testing.T) {
	in, out := pipeFiles(t)
	if _, err := Open(in, out); !errors.Is(err, ErrNoTerminal) {
		t.Fatal(err)
	}
	term := &realTerm{in: in, out: out, buf: []byte("\x1b[")}
	if cols, rows := term.Size(); cols != 80 || rows != 24 {
		t.Fatalf("fallback size %dx%d", cols, rows)
	}
	if _, err := term.Write([]byte("A\x01界\x1b")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []Key{{Code: KeyUp}, {Code: KeyRune, Rune: '界'}, {Code: KeyEsc}} {
		if got, err := term.ReadKey(); err != nil || got != want {
			t.Fatalf("got %+v, %v, want %+v", got, err, want)
		}
	}
	out.Close()
	if _, err := term.ReadKey(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestQuitExitsWithoutStackDump(t *testing.T) {
	if os.Getenv("TBOX_TEST_QUIT") == "1" {
		raiseDefault(syscall.SIGQUIT)
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestQuitExitsWithoutStackDump$")
	cmd.Env = append(os.Environ(), "TBOX_TEST_QUIT=1")
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 128+int(syscall.SIGQUIT) || len(out) > 0 {
		t.Fatalf("quit: %q, %v", out, err)
	}
}
