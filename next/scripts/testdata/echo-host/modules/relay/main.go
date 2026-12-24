package main

import (
	"context"
	"log"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/modules/echo/sdk/go"
	"github.com/alekzonder/tariboy/next/sdk/go/peer"
)

func main() {
	var registry rpckit.Registry
	if err := rpckit.Register(&registry, "test.forward", func(ctx context.Context, in struct{}) (string, error) {
		channel := rpckit.PeerFromContext(ctx)
		if _, err := peer.NewClient(channel).Core.Agent.List(ctx, peer.CoreAgentListParams{}); err != nil {
			return "", err
		}
		client := echo.NewClient(channel)
		reply, err := client.Messages.Ping(ctx, echo.MessagesPingParams{})
		return string(reply), err
	}); err != nil {
		log.Fatal(err)
	}
	if err := moduleproto.Serve(context.Background(), "relay", "1", &registry); err != nil {
		log.Fatal(err)
	}
}
