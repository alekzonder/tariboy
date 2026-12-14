// Command tariboy-module-compose serves team portability and first-run setup.
package main

import (
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/compose"
	"github.com/alekzonder/tariboy/internal/version"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(version.Version)
		return
	}
	m := compose.New(version.Version)
	modkit.Main(m.Module, m.Start)
}
