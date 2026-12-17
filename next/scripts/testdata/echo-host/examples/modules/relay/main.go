package main

import (
	"context"
	"log"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func main() {
	var registry rpckit.Registry
	if err := rpckit.Register(&registry, "test.forward", func(ctx context.Context, in struct{}) (string, error) {
		var reply string
		err := rpckit.PeerFromContext(ctx).Call(ctx, "echo.messages.ping", in, &reply)
		return reply, err
	}); err != nil {
		log.Fatal(err)
	}
	if err := moduleproto.Serve(context.Background(), "relay", "1", &registry); err != nil {
		log.Fatal(err)
	}
}
