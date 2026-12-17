package main

import (
	"context"
	"net/http"
	"os"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/mailkit/cli"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func main() {
	client := &rpckit.HTTPClient{URL: "http://local/rpc", Client: rpckit.UnixClient(os.Getenv("TARIBOY_TOOLS_SOCKET")), Header: http.Header{}}
	client.Header.Set("Authorization", "Bearer "+os.Getenv("TARIBOY_TOOLS_TOKEN"))
	os.Exit(cli.Run(context.Background(), mailkit.Client{RPC: client}, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}
