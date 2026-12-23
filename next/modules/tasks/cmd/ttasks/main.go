package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"

	"github.com/alekzonder/tariboy/next/modules/tasks/internal/cli"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
)

func main() {
	args := os.Args[1:]
	err := cli.Run(context.Background(), args, os.Stdout)
	if err == nil {
		return
	}
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[:i]
	}
	machine := slices.Contains(args, "--json")
	if e, ok := errors.AsType[*exec.ExitError](err); ok && e.Exited() {
		// Only the automatic version lookup captures stderr and forces JSON.
		if d := taskerr.Decode(e.Stderr); d != nil && !machine {
			fmt.Fprintln(os.Stderr, "ttasks:", d)
		} else {
			os.Stderr.Write(e.Stderr)
		}
		os.Exit(e.ExitCode())
	}
	if d, ok := errors.AsType[*taskerr.Diagnostic](err); ok && machine {
		fmt.Fprintln(os.Stderr, string(d.Data()))
	} else {
		fmt.Fprintln(os.Stderr, "ttasks:", err)
	}
	os.Exit(1)
}
