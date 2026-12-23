package main

import (
	"context"
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/next/modules/tasks/internal/cli"
)

func main() {
	if err := cli.Run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ttasks:", err)
		os.Exit(1)
	}
}
