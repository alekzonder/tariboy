// Command tariboy-module-stores serves the image Store catalog and image transfers.
package main

import (
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/version"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(version.Version)
		return
	}
	m := stores.New(version.Version, os.Getenv("TARIBOY_STORES_PLUGINS_DIR"))
	modkit.Main(m.Module, m.Start)
}
