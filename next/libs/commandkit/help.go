package commandkit

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
)

// Completions returns literal flag names in declaration order.
func (c Command) Completions() []string {
	if c.Validate() != nil {
		return nil
	}
	var flags []string
	for _, f := range c.Fields {
		flags = append(flags, "--"+f.Name)
		if f.Short != "" {
			flags = append(flags, "-"+f.Short)
		}
	}
	if c.Model == "operation" {
		flags = append(flags, "--detach")
	}
	if c.Watchable {
		flags = append(flags, "--watch")
	}
	return append(flags, "--help", "-h", "--verbose", "-v", "--debug", "--json")
}

func (c Command) unknown(name string) error {
	message := "unknown option"
	if len(name) <= 64 && (strings.HasPrefix(name, "--") && keyPattern.MatchString(name[2:]) || len(name) == 2 && shortPattern.MatchString(name[1:])) {
		message += " " + name
	}
	for _, candidate := range c.Completions() {
		if CloseName(name, candidate) {
			return fmt.Errorf("%s. Did you mean %s?", message, candidate)
		}
	}
	return errors.New(message)
}

// CloseName accepts one typo, including adjacent transposition.
func CloseName(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	for len(a) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	if len(a) < len(b) {
		return a == b[1:]
	}
	return len(a) > 0 && (a[1:] == b[1:] || len(a) > 1 && a[0] == b[1] && a[1] == b[0] && a[2:] == b[2:])
}

func (f Field) label() string {
	label := "    --" + f.Name
	if f.Short != "" {
		label = "-" + f.Short + ", --" + f.Name
	}
	if f.Positional {
		return "<" + f.Name + "> or " + strings.TrimSpace(label)
	}
	if f.Type != "bool" || f.Repeatable {
		label += " <" + f.Name + ">"
	}
	return label
}

func (f Field) details() string {
	notes := []string{f.Type}
	if f.Repeatable {
		notes = append(notes, "repeatable")
	}
	if len(f.Enum) > 0 {
		notes = append(notes, "one of "+strings.Join(f.Enum, ", "))
	}
	if f.Default != nil {
		notes = append(notes, "default "+string(f.Default))
	}
	return strings.TrimSpace(f.Help + " (" + strings.Join(notes, "; ") + ")")
}

func (c Command) Help() string { return c.HelpFor("") }

// HelpFor prefixes usage and related commands with program. Examples stay verbatim.
func (c Command) HelpFor(program string) string {
	if !safeText(program) || c.Validate() != nil {
		return ""
	}
	invocation := func(path string) string {
		return strings.TrimSpace(program + " " + strings.ReplaceAll(path, ".", " "))
	}
	var out strings.Builder
	fmt.Fprintln(&out, c.Summary)
	if c.Description != "" {
		fmt.Fprintln(&out, c.Description)
	}
	fmt.Fprint(&out, "Usage: ", invocation(c.Path))
	var args, required, optional []Field
	for _, f := range c.Fields {
		switch {
		case f.Positional:
			args = append(args, f)
			if f.Required {
				fmt.Fprintf(&out, " <%s>", f.Name)
			} else {
				fmt.Fprintf(&out, " [<%s>]", f.Name)
			}
		case f.Required:
			required = append(required, f)
		default:
			optional = append(optional, f)
		}
	}
	for _, f := range required {
		fmt.Fprint(&out, " --", f.Name)
		if f.Type != "bool" || f.Repeatable {
			fmt.Fprintf(&out, " <%s>", f.Name)
		}
	}
	fmt.Fprintln(&out, " [options]")
	w := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	fields := func(title string, fs []Field) {
		if len(fs) == 0 && title != "Options" {
			return
		}
		fmt.Fprintf(w, "\n%s:\n", title)
		for _, f := range fs {
			fmt.Fprintf(w, "  %s\t%s\n", f.label(), f.details())
		}
	}
	fields("Arguments", args)
	fields("Required options", required)
	fields("Options", optional)
	if c.Model == "operation" {
		fmt.Fprintln(w, "      --detach\tReturn the operation ID immediately")
	}
	if c.Watchable {
		fmt.Fprintln(w, "      --watch\tFollow changes")
	}
	fmt.Fprintln(w, "  -h, --help\tShow help\n  -v, --verbose\tShow detailed progress\n      --debug\tShow diagnostic messages\n      --json\tOutput JSON")
	w.Flush()
	if len(c.Examples) > 0 {
		fmt.Fprintln(&out, "\nExamples:\n  "+strings.Join(c.Examples, "\n  "))
	}
	if len(c.Related) > 0 {
		related := slices.Clone(c.Related)
		for i, p := range related {
			related[i] = invocation(p)
		}
		fmt.Fprintln(&out, "\nSee also: "+strings.Join(related, ", "))
	}
	return out.String()
}
