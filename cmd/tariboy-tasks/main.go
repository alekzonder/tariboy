package main

import (
	"context"
	"os"

	"github.com/alekzonder/tariboy/internal/cli"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskcli"
)

func main() {
	os.Exit(taskcli.Runner{Host: cli.ModuleHost{}}.Run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}
