package main

import (
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/core/shim"
)

func main() {
	if err := shim.Main(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "tariboy-shim:", err)
		os.Exit(1)
	}
}
