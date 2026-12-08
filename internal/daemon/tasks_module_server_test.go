package daemon

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

// A module server that returns on its own is reported once, with its error.
func TestEmbeddedServerReportsADeathOutsideStop(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := runEmbeddedServer(func() error {
		<-release
		return errors.New("listener closed")
	})
	died := make(chan error, 2)
	watched := make(chan struct{})
	go func() {
		srv.watch(func(err error) { died <- err })
		close(watched)
	}()
	close(release)
	select {
	case err := <-died:
		if err == nil || err.Error() != "listener closed" {
			t.Fatalf("died with %v, want the serve error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the death of the server was not reported")
	}
	<-watched
	if len(died) != 0 {
		t.Fatal("the death was reported twice")
	}
}

// A server that returns without an error still counts as a death outside
// stop.
func TestEmbeddedServerReportsACleanReturnOutsideStop(t *testing.T) {
	t.Parallel()
	srv := runEmbeddedServer(func() error { return nil })
	var got error
	srv.watch(func(err error) { got = err })
	if got == nil {
		t.Fatal("a server that returned on its own was not reported")
	}
}

// The end the daemon asks for is not a death.
func TestEmbeddedServerStopIsNotADeath(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := runEmbeddedServer(func() error {
		<-release
		return errors.New("shut down")
	})
	watched := make(chan struct{})
	reported := false
	go func() {
		srv.watch(func(error) { reported = true })
		close(watched)
	}()
	srv.markStopping()
	close(release)
	if err := srv.wait(); err == nil || err.Error() != "shut down" {
		t.Fatalf("wait = %v", err)
	}
	<-watched
	if reported {
		t.Fatal("the stop the daemon asked for was reported as a death")
	}
	srv.markStopping() // a second stop is harmless
}

// downMarker records the modules MarkEmbeddedDown was called for.
type downMarker struct{ names []string }

func (m *downMarker) MarkEmbeddedDown(name string) { m.names = append(m.names, name) }

// The death of the module server is logged as an error and marks the module
// down in the host, which keeps its manifest active: its routes answer 503
// module_unavailable instead of disappearing.
func TestEmbeddedServerDeathMarksTheModuleDown(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	marker := &downMarker{}
	srv := runEmbeddedServer(func() error { return errors.New("listener closed") })
	srv.watch(embeddedDied(log, marker, "tasks"))
	if !slices.Equal(marker.names, []string{"tasks"}) {
		t.Fatalf("MarkEmbeddedDown calls = %v, want [tasks]", marker.names)
	}
	line := buf.String()
	for _, want := range []string{`"level":"ERROR"`, `"msg":"embedded module server stopped"`, `"module":"tasks"`, `"err":"listener closed"`} {
		if !strings.Contains(line, want) {
			t.Fatalf("log %q lacks %s", line, want)
		}
	}
}
