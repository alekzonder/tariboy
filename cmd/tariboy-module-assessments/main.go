// Command tariboy-module-assessments serves assessments and metrics.
package main

import (
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/assessments"
	"github.com/alekzonder/tariboy/internal/version"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(version.Version)
		return
	}
	m := assessments.New(version.Version)
	modkit.Main(m.Module, m.Start)
}
