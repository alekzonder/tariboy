package daemon

import (
	"errors"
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
