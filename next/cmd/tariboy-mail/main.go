package main

import (
	"context"
	"os"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/mailkit/cli"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func main() {
	client := observe.NewToolClient(os.Getenv("TARIBOY_TOOLS_SOCKET"), os.Getenv("TARIBOY_TOOLS_TOKEN"))
	code := cli.Run(context.Background(), mailkit.Client{RPC: client}, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv)
	client.Close()
	os.Exit(code)
}
