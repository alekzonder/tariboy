package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/version"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type identity struct {
	Build    version.Build `json:"build,omitempty,omitzero"`
	PID      int           `json:"pid,omitempty"`
	Version  string        `json:"version,omitempty"`
	Instance string        `json:"instance,omitempty"`
}

type status struct {
	Status     string `json:"status"`
	configHash string
	identity
}

type rootKey struct{}

func rootContext(ctx context.Context, c config.Config) (context.Context, error) {
	if c.Mode != "secure" {
		return ctx, nil
	}
	token, err := config.RootToken(c)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, rootKey{}, token), nil
}

func control(ctx context.Context, c config.Config, args []string, command string) (status, error) {
	if err := ctx.Err(); err != nil {
		return status{}, err
	}
	ctx, err := rootContext(ctx, c)
	if err != nil {
		return status{}, err
	}
	start := command == "daemon start" || command == "daemon restart"
	if start {
		if err := paths.EnsureFormat(c.BaseDir); err != nil {
			return status{}, err
		}
	}
	state, err := probe(ctx, c)
	if err != nil {
		return status{}, err
	}
	if command == "daemon start" && c.Mode == "secure" && state.PID != 0 && state.configHash != c.Fingerprint() {
		return status{}, errors.New("running daemon settings differ, check recovery mode and stop it explicitly")
	}
	var binary string
	if start || command == "doctor" {
		binary, err = preflight(c)
		if err != nil {
			return status{}, err
		}
	}
	if command == "daemon stop" && state.PID != 0 {
		return shutdown(ctx, c, state)
	}
	if !start || command == "daemon start" && state.PID != 0 {
		return state, nil
	}
	log, err := config.OpenLog(c)
	if err != nil {
		return status{}, err
	}
	defer log.Close()
	if state.PID != 0 {
		if _, err := shutdown(ctx, c, state); err != nil {
			return status{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return status{}, err
	}
	return launch(ctx, c, args, binary)
}

func checkLaunchToken(ctx context.Context, c config.Config) error {
	if c.Mode != "secure" {
		return nil
	}
	token, _ := ctx.Value(rootKey{}).(string)
	store, err := authkit.Open(c.BaseDir, c.Auth)
	if err != nil {
		return err
	}
	defer store.Close()
	if !store.Root(token) {
		return errors.New("invalid root token")
	}
	return nil
}

func launch(ctx context.Context, c config.Config, args []string, binary string) (status, error) {
	if err := checkLaunchToken(ctx, c); err != nil {
		return status{}, err
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = config.ChildEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Leave child streams on the null device. Only the daemon writes structured logs.
	if err := cmd.Start(); err != nil {
		return status{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return wait(ctx, c, cmd.Process.Pid, done)
}

func shutdown(ctx context.Context, c config.Config, state status) (status, error) {
	var ok bool
	if err := callRPC(ctx, c, "daemon.shutdown", map[string]string{"instance": state.Instance}, &ok); err != nil {
		return status{}, fmt.Errorf("shutdown failed, check daemon status: %w", err)
	}
	if !ok {
		return status{}, errors.New("daemon refused shutdown")
	}
	return wait(ctx, c, 0, nil)
}

func wait(ctx context.Context, c config.Config, pid int, done <-chan error) (status, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return status{}, fmt.Errorf("waiting for daemon, check %s: %w", c.Log(), ctx.Err())
		case err := <-done:
			return status{}, fmt.Errorf("tariboyd exited (%v), check %s", err, c.Log())
		case <-tick.C:
			if state, err := probe(ctx, c); err == nil && state.PID == pid {
				return state, nil
			}
		}
	}
}

func callRPC(ctx context.Context, c config.Config, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	client := rpckit.HTTPClient{URL: "http://local/rpc", Client: rpckit.UnixClient(c.Socket())}
	if c.Mode == "secure" {
		token, _ := ctx.Value(rootKey{}).(string)
		if token == "" {
			return errors.New("root token required")
		}
		cl, err := config.AdminClient(c)
		if err != nil {
			return err
		}
		client.URL = "http://" + c.AdminListen + "/rpc"
		client.Client = cl
		client.Header = http.Header{"Authorization": {"Bearer " + token}}
	}
	defer client.Client.CloseIdleConnections()
	return client.Call(ctx, method, params, result)
}

func probe(ctx context.Context, c config.Config) (status, error) {
	st, err := os.Lstat(c.RuntimeDir)
	if errors.Is(err, os.ErrNotExist) {
		return stopped(c)
	}
	if err != nil {
		return status{}, fmt.Errorf("daemon inaccessible: %w", err)
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return status{}, fmt.Errorf("daemon inaccessible: check ownership and permissions at %s", c.RuntimeDir)
	}
	if c.Mode != "secure" {
		st, err = os.Lstat(c.Socket())
		if errors.Is(err, os.ErrNotExist) {
			return stopped(c)
		}
		if err != nil {
			return status{}, fmt.Errorf("daemon inaccessible: %w", err)
		}
		if st.Mode()&os.ModeSocket == 0 {
			return status{}, fmt.Errorf("daemon inaccessible: expected Unix socket at %s", c.Socket())
		}
	} else if _, err := os.Lstat(c.PIDFile()); errors.Is(err, os.ErrNotExist) {
		return stopped(c)
	} else if err != nil {
		return status{}, err
	}
	var id identity
	err = callRPC(ctx, c, "daemon.status", struct{}{}, &id)
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return stopped(c)
	case errors.Is(err, os.ErrPermission):
		return status{}, fmt.Errorf("daemon inaccessible: %w", err)
	case err != nil:
		return status{}, fmt.Errorf("daemon unresponsive: %w", err)
	}
	f, err := privateFile(c.PIDFile())
	if err != nil {
		return status{}, fmt.Errorf("daemon identity inaccessible: %w", err)
	}
	defer f.Close()
	var expected struct {
		identity
		Config string `json:"config_hash"`
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &expected) != nil || expected.identity != id || id.PID <= 0 || id.Instance == "" || id.Version == "" {
		return status{}, fmt.Errorf("daemon identity mismatch, check %s", c.PIDFile())
	}
	return status{Status: "running", identity: id, configHash: expected.Config}, nil
}

// A dead socket can survive a crash. Only a free storage lock confirms a stop.
func stopped(c config.Config) (status, error) {
	state := status{Status: "stopped"}
	f, err := os.OpenFile(filepath.Join(c.BaseDir, "core.db.lock"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return status{}, fmt.Errorf("daemon inaccessible: %w", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return status{}, fmt.Errorf("daemon unresponsive or storage in use, check %s", c.Socket())
		}
		return status{}, fmt.Errorf("daemon lock inaccessible: %w", err)
	}
	return state, nil
}
