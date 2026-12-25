// Package output renders operator results without changing the JSON protocol.
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"

	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/clipperhouse/displaywidth"
	"golang.org/x/term"
)

type Encoder struct {
	w                         io.Writer
	machine, verbose, printed bool
	layout                    *ck.Output
	width                     int
}

// Buffer captures results for a pane with a known column count.
type Buffer struct {
	bytes.Buffer
	Width int
}

func New(w io.Writer, machine, verbose bool, layout *ck.Output) *Encoder {
	e := &Encoder{w: w, machine: machine, verbose: verbose, layout: layout}
	if f, ok := w.(*os.File); ok && !machine {
		e.width, _, _ = term.GetSize(int(f.Fd()))
	} else if b, ok := w.(*Buffer); ok {
		e.width = b.Width
	}
	return e
}

func (e *Encoder) Encode(v any) error {
	if e.machine {
		return json.NewEncoder(e.w).Encode(v)
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var result any
	if err := d.Decode(&result); err != nil {
		return err
	}
	var b strings.Builder
	if e.printed {
		b.WriteByte('\n')
	}
	render(&b, result, "", e.layout, e.width, e.verbose)
	_, err = io.WriteString(e.w, b.String())
	e.printed = true
	return err
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, s)
}

func scalar(v any) string {
	if v == nil || v == "" {
		return "-"
	}
	return clean(fmt.Sprint(v))
}

func label(key string) string {
	s := strings.ReplaceAll(clean(key), "\n", "?")
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return "-"
	}
	first := []rune(s)
	first[0] = unicode.ToUpper(first[0])
	return string(first)
}

func complexValue(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

func render(b *strings.Builder, v any, indent string, layout *ck.Output, width int, verbose bool) {
	switch value := v.(type) {
	case map[string]any:
		if len(value) == 0 {
			fmt.Fprintln(b, indent+"OK")
			return
		}
		keys := slices.Sorted(maps.Keys(value))
		n := 0
		seen := map[string]bool{}
		raw := false
		for _, k := range keys {
			l := label(k)
			raw = raw || seen[l]
			seen[l] = true
			n = min(128, max(n, displaywidth.String(l)))
		}
		for _, k := range keys {
			key := label(k)
			if raw {
				key = strings.ReplaceAll(clean(k), "\n", "?")
			}
			if complexValue(value[k]) {
				fmt.Fprintln(b, indent+key)
				var sub *ck.Output
				if layout != nil && layout.ListField == k {
					sub = &ck.Output{Columns: layout.Columns}
				}
				render(b, value[k], indent+"  ", sub, width, verbose)
				continue
			}
			text := strings.ReplaceAll(scalar(value[k]), "\n", "\n"+indent+"  ")
			fmt.Fprintln(b, indent+pad(key, n)+"  "+text)
		}
	case []any:
		if len(value) == 0 {
			fmt.Fprintln(b, indent+"No results")
			return
		}
		if table(b, value, indent, layout, width, verbose) {
			return
		}
		blocks := slices.ContainsFunc(value, complexValue)
		for i, item := range value {
			if i > 0 && blocks {
				b.WriteByte('\n')
			}
			render(b, item, indent, nil, width, verbose)
		}
	default:
		fmt.Fprintln(b, indent+strings.ReplaceAll(scalar(v), "\n", "\n"+indent))
	}
}

func pad(s string, n int) string { return s + strings.Repeat(" ", max(0, n-displaywidth.String(s))) }
