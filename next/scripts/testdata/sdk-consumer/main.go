// Exercise both generated clients over the same isolated operator connection.
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"

	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	"github.com/alekzonder/tariboy/next/modules/tasks/sdk/go"
	"github.com/alekzonder/tariboy/next/sdk/go/core"
)

func main() {
	ctx := context.Background()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", os.Args[1])
	}}
	c, err := sdk.New("http://local", sdk.Options{Anonymous: true, Client: &http.Client{Transport: tr}})
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	status, err := core.NewClient(c).Daemon.Status(ctx, core.DaemonStatusParams{})
	if err != nil || status.Pid == 0 {
		log.Fatalf("status: %v", err)
	}
	queues, err := tasks.NewClient(c).Items.Queues(sdk.WithWebSocket(ctx), tasks.ItemsQueuesParams{})
	if os.Args[2] == "disabled" {
		if !errors.Is(err, sdk.ErrIncompatible) {
			log.Fatalf("disabled provider: %v", err)
		}
		return
	}
	if err != nil || len(queues) != 1 || queues[0].Prefix != "DEV" {
		log.Fatalf("queues: %+v, %v", queues, err)
	}
}
