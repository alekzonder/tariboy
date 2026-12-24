package main

import (
	"context"
	"log"

	"example.com/host/echo"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func main() {
	var registry rpckit.Registry
	if err := rpckit.Register(&registry, "test.forward", func(ctx context.Context, in struct{}) (string, error) {
		client := echo.NewClient(rpckit.PeerFromContext(ctx))
		reply, err := client.Messages.Ping(ctx, echo.MessagesPingParams{})
		return string(reply), err
	}); err != nil {
		log.Fatal(err)
	}
	if err := moduleproto.Serve(context.Background(), "relay", "1", &registry); err != nil {
		log.Fatal(err)
	}
}
