package remote

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

//go:generate go test ./generate -run ^TestCatalog$ -update-catalog
//go:embed catalog.json
var catalog []byte

type command struct {
	Method, Summary string
	Path, Args      []string
	Watch           bool
	Fields          map[string]string
}

var builtins = map[string]command{
	"rpc methods":  {Summary: "List live RPC methods"},
	"rpc describe": {Summary: "Show RPC schemas", Args: []string{"method"}},
	"rpc call":     {Summary: "Call an RPC method", Args: []string{"method", "[JSON]"}},
	"rpc watch":    {Summary: "Watch an RPC read", Args: []string{"method", "[JSON]"}},
}

func init() {
	var commands []command
	if err := json.Unmarshal(catalog, &commands); err != nil {
		panic(err)
	}
	for _, c := range commands {
		builtins[strings.Join(c.Path, " ")] = c
	}
}

func Paths() []string { return slices.Sorted(maps.Keys(builtins)) }

func Help(path []string, w io.Writer) error {
	prefix := strings.Join(path, " ")
	var help strings.Builder
	for _, key := range Paths() {
		if prefix != "" && key != prefix && !strings.HasPrefix(key, prefix+" ") {
			continue
		}
		c := builtins[key]
		fmt.Fprintf(&help, "  %s %s\t%s\n", key, strings.Join(c.Args, " "), c.Summary)
		if key == prefix {
			if c.Watch {
				help.WriteString("    --watch\n")
			}
			for _, k := range slices.Sorted(maps.Keys(c.Fields)) {
				kind := c.Fields[k]
				if kind == "" || kind == "array" {
					kind = "JSON"
				}
				fmt.Fprintf(&help, "    --%s %s\n", strings.ReplaceAll(k, "_", "-"), kind)
			}
		}
	}
	if help.Len() == 0 {
		return fmt.Errorf("unknown command %q", prefix)
	}
	_, err := io.WriteString(w, help.String())
	return err
}
