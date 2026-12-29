package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/daemon"
	"github.com/alekzonder/tariboy/next/internal/install"
	"github.com/alekzonder/tariboy/next/internal/version"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--auth-schema" {
		fmt.Println("1")
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.Current().Display(version.Version))
		return
	}
	c, err := config.Load(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		config.Help(os.Stdout)
		return
	}
	var unlock func()
	if err == nil {
		unlock, err = install.LockDaemon()
	}
	if err == nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		config.ScrubEnv()
		err = daemon.Run(ctx, c, os.Args[1:]...)
		stop()
		unlock()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tariboyd:", err)
		os.Exit(1)
	}
}
