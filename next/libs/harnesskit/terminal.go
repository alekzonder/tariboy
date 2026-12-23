package harnesskit

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
)

// TerminalConfig integrates a host's optional pane supervisor. Supervisor is the
// complete command prefix. Env supplies its private window variables.
type TerminalConfig struct {
	Session, LogPath string
	Supervisor, Env  []string
	LogCommand       []string // Optional pipe-pane consumer in place of appending to LogPath.
	Exited           <-chan struct{}
	ExitCode         func() (int, error)
}

type terminal struct {
	*TerminalConfig
	bin, dir, cwd, pane string
	env                 []string
	input               sync.Mutex
	mu                  sync.Mutex
	clients             map[*attachment]bool
	closed              bool
}

func (t *terminal) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, t.bin, append([]string{"-u", "-S", filepath.Join(t.dir, "server"), "-f", "/dev/null"}, args...)...)
	cmd.Env = t.env[:len(t.env):len(t.env)]
	cmd.Dir = t.cwd
	return cmd
}

func (t *terminal) call(ctx context.Context, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := t.command(ctx, args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	out, err := cmd.Output()
	if err != nil {
		return "", ErrClosed
	}
	return string(out), nil
}

func startTerminal(ctx context.Context, c Config, argv, env []string) (*terminal, int, error) {
	bin, err := c.executable("tmux")
	if err != nil {
		return nil, 0, err
	}
	dir, err := os.MkdirTemp("/tmp", "harnesskit-")
	if err != nil {
		return nil, 0, ErrClosed
	}
	t := &terminal{TerminalConfig: c.Tmux, bin: bin, dir: dir, cwd: c.CWD, env: env, clients: make(map[*attachment]bool)}
	if t.Session == "" {
		t.Session = "harness"
	}
	pid, err := t.bootstrap(ctx, argv)
	if err != nil {
		t.close()
		return nil, 0, err
	}
	return t, pid, nil
}
func shellJoin(argv []string) string {
	quoted := make([]string, 0, len(argv))
	for _, arg := range argv {
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// Hold the pane at a gate until output collection and the exact target are ready.
func (t *terminal) bootstrap(ctx context.Context, argv []string) (int, error) {
	// A supervisor with durable status needs no dead pane if the host dies.
	remain := "on"
	if len(t.Supervisor) > 0 && t.ExitCode != nil {
		remain = "off"
	}
	_, err := t.call(ctx, "", "new-session", "-d", "-x", "120", "-y", "38", "-s", t.Session, "/bin/sleep 60",
		";", "set-option", "-g", "default-shell", "/bin/sh",
		";", "set-option", "-g", "history-limit", "10000",
		";", "set-option", "-gw", "remain-on-exit", remain,
		";", "set-option", "-gw", "window-size", "latest")
	if err != nil {
		return 0, err
	}
	args := []string{"new-window", "-P", "-F", "#{pane_id} #{pane_pid}", "-c", t.cwd}
	for _, kv := range t.Env {
		args = append(args, "-e", kv)
	}
	if len(t.Supervisor) == 0 {
		// Save the foreground result before stopping the entire group, including
		// this shell. Its unreaped PID pins the group until the kill.
		const supervise = `trap 'kill -KILL 0' HUP
exec 4<&0
"$@" <&4 4<&- &
wait "$!"
"$0" set-option -p -t "$TMUX_PANE" @harness_exit "$?"
kill -KILL 0`
		argv = append([]string{"/bin/sh", "-c", supervise, t.bin}, argv...)
	}
	gate := shellQuote(t.bin) + " wait-for launch && exec "
	args = append(args, gate+shellJoin(append(t.Supervisor, argv...)))
	result, err := t.call(ctx, "", args...)
	parts := strings.Fields(result)
	if err != nil || len(parts) != 2 {
		return 0, ErrClosed
	}
	t.pane = parts[0]
	pid, err := strconv.Atoi(parts[1])
	if err != nil || pid <= 0 {
		return 0, ErrClosed
	}
	if len(t.LogCommand) > 0 || t.LogPath != "" {
		command := "cat >> " + shellQuote(t.LogPath)
		if len(t.LogCommand) > 0 {
			command = "exec " + shellJoin(t.LogCommand)
		}
		command = strings.NewReplacer("#", "##", "%", "%%").Replace(command)
		if _, err = t.call(ctx, "", "pipe-pane", "-t", t.pane, command); err != nil {
			return 0, err
		}
	}
	_, err = t.call(ctx, "", "kill-window", "-t", "@0", ";", "wait-for", "-S", "launch")
	return pid, err
}

func (t *terminal) close() {
	t.mu.Lock()
	t.closed = true
	for a := range t.clients {
		a.detach()
	}
	t.mu.Unlock()
	t.call(context.Background(), "", "kill-server")
	os.RemoveAll(t.dir)
}

func (t *terminal) wait(ctx context.Context) int {
	defer t.close()
	format := "#{pane_dead} #{pane_dead_status}"
	if len(t.Supervisor) == 0 {
		format = "#{pane_dead} #{@harness_exit}"
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			t.call(context.Background(), "", "kill-session", "-t", "="+t.Session)
			if t.Exited != nil {
				select {
				case <-t.Exited:
				case <-time.After(5 * time.Second):
				}
			}
			return t.exitCode(-1)
		case <-t.Exited:
			// The supervisor reports before returning. Let the pane flush its log.
			for range 20 {
				state, err := t.call(ctx, "", "display-message", "-p", "-t", t.pane, "#{pane_dead}")
				if err != nil || strings.TrimSpace(state) == "1" {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			return t.exitCode(-1)
		case <-ticker.C:
			state, err := t.call(ctx, "", "display-message", "-p", "-t", t.pane, format)
			if ctx.Err() != nil {
				continue
			}
			if err != nil {
				return t.exitCode(-1)
			}
			if strings.HasPrefix(state, "1 ") {
				code, err := strconv.Atoi(strings.TrimSpace(state[2:]))
				if err != nil {
					code = -1
				}
				return t.exitCode(code)
			}
		}
	}
}
func (t *terminal) exitCode(code int) int {
	if t.ExitCode != nil {
		v, err := t.ExitCode()
		if err != nil {
			return -1
		}
		return v
	}
	return code
}

func (p *process) terminal() (*terminal, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.caps.Terminal != Supported {
		return nil, ErrUnsupported
	}
	if p.status.State != "running" {
		return nil, ErrClosed
	}
	return p.term, nil
}
func (p *process) Screen() (string, error) {
	t, err := p.terminal()
	if err != nil {
		return "", err
	}
	return t.call(context.Background(), "", "capture-pane", "-p", "-e", "-S", "-10000", "-t", t.pane)
}

func (p *process) Send(text string) error {
	return p.SendKeys([]KeyItem{{Text: text}, {Key: "Enter"}})
}

// tmux treats an unknown key name as literal input.
var terminalKey = regexp.MustCompile(`^(Enter|Escape|Tab|BTab|Space|BSpace|Up|Down|Left|Right|Home|End|Insert|Delete|PageUp|PageDown|F([1-9]|1[0-2])|C-[a-z])$`)

func (p *process) SendKeys(items []KeyItem) error {
	t, err := p.terminal()
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return ErrInvalid
	}
	for _, item := range items {
		if (item.Text == "") == (item.Key == "") || !utf8.ValidString(item.Text) || strings.ContainsRune(item.Text, 0) || item.Key != "" && !terminalKey.MatchString(item.Key) {
			return ErrInvalid
		}
	}
	t.input.Lock()
	defer t.input.Unlock()
	if _, err = p.terminal(); err != nil {
		return err
	}
	ctx := context.Background()
	for _, item := range items {
		if item.Key != "" {
			_, err = t.call(ctx, "", "send-keys", "-t", t.pane, item.Key)
		} else {
			_, err = t.call(ctx, item.Text, "load-buffer", "-b", "literal", "-", ";",
				"paste-buffer", "-b", "literal", "-d", "-r", "-p", "-t", t.pane)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type attachment struct {
	*os.File
	terminal *terminal
	cmd      *exec.Cmd
}

func (a *attachment) detach() {
	delete(a.terminal.clients, a)
	a.cmd.Process.Kill()
	a.File.Close()
	a.cmd.Wait()
}
func (a *attachment) Close() error {
	t := a.terminal
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.clients[a] {
		a.detach()
	}
	return nil
}
func dimensions(cols, rows int) (*pty.Winsize, error) {
	if cols < 1 || rows < 1 || cols > 65535 || rows > 65535 {
		return nil, ErrInvalid
	}
	return &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}, nil
}
func (p *process) Attach(cols, rows int) (io.ReadWriteCloser, error) {
	t, err := p.terminal()
	if err != nil {
		return nil, err
	}
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	size, err := dimensions(cols, rows)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	cmd := t.command(context.Background(), "attach-session", "-t", "="+t.Session)
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	cmd.Stderr = io.Discard
	f, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return nil, ErrClosed
	}
	a := &attachment{f, t, cmd}
	t.clients[a] = true
	return a, nil
}
func (p *process) Resize(cols, rows int) error {
	t, err := p.terminal()
	if err != nil {
		return err
	}
	size, err := dimensions(cols, rows)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.clients) == 0 {
		return ErrClosed
	}
	for a := range t.clients {
		if pty.Setsize(a.File, size) != nil {
			return ErrClosed
		}
	}
	return nil
}
