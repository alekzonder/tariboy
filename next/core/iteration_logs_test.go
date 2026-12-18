package core_test

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCombinedIterationLogs(t *testing.T) {
	t.Run("session", TestCodexIterationFailure)
	for _, mode := range []string{"exec", "tmux"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := exec.LookPath("tmux"); mode == "tmux" && err != nil {
				t.Skip(err)
			}
			ctx := t.Context()
			script := "printf 'one\\n'; sleep 0.1; printf two >&2; exit 23"
			if mode == "exec" {
				script = "head -c 600000 /dev/zero | tr '\\000' x; printf '\\n'; " + script
			}
			o := iterationOptions(t, script)
			o.BaseDir = filepath.Join(o.BaseDir, "a ' # %Y")
			r := runtimeForIteration(t, o)
			it := launchIteration(t, r, mode == "tmux", 10)
			awaitIteration(t, func() bool {
				row, err := r.Iterations.Get(ctx, it.ID)
				if err != nil || row.ExitCode != 23 {
					return false
				}
				data, err := r.Iterations.Logs(ctx, it.ID, "core")
				return err == nil && strings.Contains(string(data), "finished failed")
			})
			read := func(stream string) string {
				t.Helper()
				data, err := r.Iterations.Logs(ctx, it.ID, stream)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			log := read("")
			if !strings.Contains(log, "[shim]") || strings.Contains(log, "время неизвестно") || !strings.Contains(log, "[stdout] one") {
				t.Fatal(log[:min(len(log), 180)])
			}
			if mode == "tmux" {
				if strings.Contains(log, "\r\n") || !strings.Contains(log, "[stdout] two") || read("stdout") != "one\r\ntwo" {
					t.Fatal(log[:min(len(log), 180)])
				}
				return
			}
			if strings.Index(log, "[stdout] one") >= strings.Index(log, "[stderr] two") || !strings.Contains(log, "[stdout] xxxxx") {
				t.Fatal("missing or out-of-order process lines")
			}
			if read("stdout") != strings.Repeat("x", (512<<10)-5)+"\none\n" || read("stderr") != "two" {
				t.Fatal(log[:min(len(log), 180)])
			}
			dir := filepath.Join(o.BaseDir, "agents", "bob", "iterations", it.ID, "logs")
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if read("") != "" {
				t.Fatal("missing logs")
			}
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			write := func(name, data string) {
				if err := os.WriteFile(filepath.Join(dir, name+".log"), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const stamp = "2026-01-02T03:04:05Z "
			write("shim", stamp+"third\n")
			write("core", stamp+"first\n"+stamp+"second\n")
			write("harness.stdout", stamp+"legacy\npartial")
			log = read("")
			if !strings.Contains(log, "[core] first\n03:04:05 [core] second\n03:04:05 [shim] third") || !strings.Contains(log, "время неизвестно") || !strings.Contains(log, "[stdout] "+stamp+"legacy\n") || !strings.Contains(log, "[stdout] partial") {
				t.Fatal(log[:min(len(log), 180)])
			}
			stampTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			for _, name := range []string{"stdout", "stderr"} {
				write("harness."+name, "tie")
				record := binary.LittleEndian.AppendUint64(nil, 3)
				record = binary.LittleEndian.AppendUint64(record, uint64(stampTime.UnixNano()))
				if err := os.WriteFile(filepath.Join(dir, "harness."+name+".log.idx"), record, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if log = read(""); !strings.HasSuffix(log, "[shim] third\n03:04:05 [stdout] tie\n03:04:05 [stderr] tie\n") {
				t.Fatal(log)
			}
			if err := os.Remove(filepath.Join(dir, "harness.stderr.log")); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(dir, "harness.stdout.log.idx")); err != nil {
				t.Fatal(err)
			}
			write("harness.stdout", strings.Repeat("x", 600<<10)+"last")
			if log = read(""); len(log) > 512<<10 || !strings.HasPrefix(log, "время неизвестно [stdout] ") || !strings.HasSuffix(log, "last\n") {
				t.Fatal(len(log))
			}
			write("harness.stdout", strings.Repeat("\n", 512<<10)+"last")
			if log = read(""); len(log) > 512<<10 || !strings.Contains(log, "[stdout] last") {
				t.Fatal(len(log))
			}
			if err := os.Mkdir(filepath.Join(dir, "harness.stderr.log"), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Iterations.Logs(ctx, it.ID, ""); err == nil {
				t.Fatal("ignored read error")
			}
		})
	}
}
