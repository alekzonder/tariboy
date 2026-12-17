package main

import (
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/internal/modules/scheduler"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(version.Version)
		return
	}
	m := scheduler.New(version.Version)
	modkit.Main(m.Module, m.Start)
}
