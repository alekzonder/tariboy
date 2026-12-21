package cli

import (
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/version"
)

func helpFor(commands remote.Catalog, path string, w io.Writer) error {
	if b, ok := commands[path]; ok {
		_, err := io.WriteString(w, b.Definition.HelpFor("tariboy"))
		return err
	}
	var text, examples strings.Builder
	if path == "" {
		fmt.Fprintf(&text, "Tariboy %s\nUsage: tariboy [global flags] COMMAND\n\nCommands:\n  help [COMMAND]  Show built-in or module help\n", version.Version)
	} else {
		fmt.Fprintf(&text, "Usage: tariboy %s COMMAND\n\nCommands:\n", path)
	}
	for _, key := range commands.Paths() {
		if path != "" && !strings.HasPrefix(key, path+" ") {
			continue
		}
		c := commands[key].Definition
		fmt.Fprintf(&text, "  %-24s %s\n", key, c.Summary)
		if path != "" && len(c.Examples) > 0 {
			fmt.Fprintln(&examples, " ", c.Examples[0])
		}
	}
	if path == "" {
		text.WriteString("\nGlobal flags:\n  -h, --help    Show help\n  -v, --verbose Show additional columns and details\n      --debug   Show diagnostics\n      --json    Output JSON instead of plain text (also for pipes)\n      --context NAME  Select saved credentials, local or root\n      --version Show version\n")
		config.Help(&text)
		examples.WriteString("  tariboy help image build\n")
	}
	if examples.Len() > 0 {
		text.WriteString("\nExamples:\n" + examples.String())
	}
	text.WriteString("\nRun tariboy help COMMAND for full usage.\n")
	_, err := io.WriteString(w, text.String())
	return err
}

func completion(commands remote.Catalog, out io.Writer) error {
	var script strings.Builder
	script.WriteString(`_tariboy() {
    local cur="${COMP_WORDS[COMP_CWORD]}" path="" words="" arg i
    for ((i=1; i<COMP_CWORD; i++)); do
        arg=${COMP_WORDS[i]}
        case "$arg" in
            --context) ((i++)); continue ;;
            --) COMPREPLY=(); return ;;
            --*=*|-h|--help|-v|--verbose|--debug|--json|--watch|--proxy) continue ;;
`)
	var globals []string
	config.Flags().VisitAll(func(f *flag.Flag) {
		globals = append(globals, "--"+f.Name)
		if _, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok {
			fmt.Fprintf(&script, "            --%s) ((i++)); continue ;;\n", f.Name)
		}
	})
	script.WriteString(`            -*) continue ;;
            help) [[ -z "$path" ]] && continue ;;
        esac
        path="${path:+$path }$arg"
    done
    case "$path" in
`)
	var roots []string
	groups := map[string][]string{}
	for _, key := range commands.Paths() {
		first, last, _ := strings.Cut(key, " ")
		if _, ok := groups[first]; !ok {
			roots = append(roots, first)
		}
		for {
			word, tail, more := strings.Cut(last, " ")
			groups[first] = append(groups[first], word)
			if !more {
				break
			}
			first, last = first+" "+word, tail
		}
		fmt.Fprintf(&script, "        '%s'|'%s '*) words='%s' ;;\n", key, key, strings.Join(commands[key].Definition.Completions(), " "))
	}
	for _, group := range slices.Sorted(maps.Keys(groups)) {
		if groups[group][0] != "" {
			fmt.Fprintf(&script, "        '%s') words='%s' ;;\n", group, strings.Join(groups[group], " "))
		}
	}
	fmt.Fprintf(&script, `        '') words='help %s --version' ;;
    esac
    words+=" %s --context --json --help -h --verbose -v --debug"
    COMPREPLY=( $(compgen -W "$words" -- "$cur" | sort -u) )
}
complete -F _tariboy tariboy
`, strings.Join(roots, " "), strings.Join(globals, " "))
	_, err := io.WriteString(out, script.String())
	return err
}
