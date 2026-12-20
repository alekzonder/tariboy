package output

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/clipperhouse/displaywidth"
)

func columns(items []any, layout *ck.Output, verbose bool) []ck.Column {
	keys := map[string]bool{}
	for _, v := range items {
		row, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		for k := range row {
			keys[k] = true
		}
	}
	var cols []ck.Column
	if layout != nil && layout.ListField == "" {
		found := false
		for _, c := range layout.Columns {
			if !c.Verbose || verbose {
				cols = append(cols, c)
				if c.Parent == "" {
					found = found || keys[c.Field]
				} else if !found {
					found = slices.ContainsFunc(items, func(item any) bool { _, ok := lookup(c, item); return ok })
				}
			}
		}
		if found {
			return cols
		}
	}
	cols = nil
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		cols = append(cols, ck.Column{Field: k})
	}
	return cols
}

func lookup(c ck.Column, item any) (any, bool) {
	row := item.(map[string]any)
	if c.Parent != "" {
		row, _ = row[c.Parent].(map[string]any)
	}
	v, ok := row[c.Field]
	return v, ok
}

func formatted(c ck.Column, item any) any {
	v, _ := lookup(c, item)
	if on, ok := v.(bool); ok && c.Format == "running" {
		if on {
			return "running"
		}
		return "stopped"
	}
	return v
}

func heading(c ck.Column) string {
	if c.Title != "" {
		return c.Title
	}
	return label(c.Field)
}

func table(b *strings.Builder, items []any, indent string, layout *ck.Output, width int, verbose bool) bool {
	cols := columns(items, layout, verbose)
	// Bound expansion of sparse rows from a provider.
	if len(cols) == 0 || len(cols)*len(items) > 1<<20 {
		return false
	}
	rows := make([][]string, 1, len(items)+1)
	seen := map[string]bool{}
	for _, c := range cols {
		name := strings.ToUpper(heading(c))
		if seen[name] {
			return false
		}
		seen[name] = true
		rows[0] = append(rows[0], name)
	}
	cards := false
	for _, item := range items {
		row := make([]string, len(cols))
		for i, c := range cols {
			v := formatted(c, item)
			if complexValue(v) {
				cards = true
				continue
			}
			row[i] = scalar(v)
			cards = cards || strings.Contains(row[i], "\n")
		}
		rows = append(rows, row)
	}
	sizes := fit(rows, cols, width, len(indent), verbose)
	if cards || sizes == nil {
		// Sparse records can multiply a long heading by the whole page.
		longest := 0
		for _, name := range rows[0] {
			longest = max(longest, len(name))
		}
		if (len(indent)+longest+4)*len(cols)*len(items) > 8<<20 {
			return false
		}
		for i, item := range items {
			if i > 0 {
				b.WriteByte('\n')
			}
			fields := map[string]any{}
			for _, c := range cols {
				fields[heading(c)] = formatted(c, item)
			}
			render(b, fields, indent, nil, width, verbose)
		}
		return true
	}
	for _, row := range rows {
		b.WriteString(indent)
		for i, s := range row {
			if displaywidth.String(s) > sizes[i] {
				s = displaywidth.TruncateString(s, sizes[i], "...")
			}
			if i < len(cols)-1 {
				b.WriteString(pad(s, sizes[i]) + "  ")
			} else {
				fmt.Fprintln(b, s)
			}
		}
	}
	return true
}

func fit(rows [][]string, cols []ck.Column, width, indent int, verbose bool) []int {
	sizes := make([]int, len(cols))
	total := indent + 2*(len(cols)-1)
	for i := range cols {
		for _, row := range rows {
			sizes[i] = max(sizes[i], displaywidth.String(row[i]))
		}
		total += sizes[i]
	}
	// Avoid multiplying one huge value by every row when padding.
	if total*len(rows) > 8<<20 {
		return nil
	}
	if width == 0 || total <= width {
		return sizes
	}
	for i, c := range cols {
		if verbose || !c.Truncate || protected(c.Field) {
			continue
		}
		room := sizes[i] - max(4, displaywidth.String(rows[0][i]))
		cut := min(total-width, max(0, room))
		sizes[i] -= cut
		total -= cut
		if total <= width {
			return sizes
		}
	}
	return nil
}

func protected(field string) bool {
	key := strings.ToLower(field)
	switch key {
	case "id", "name", "image", "model", "digest", "cursor", "after", "before", "ref":
		return true
	}
	return strings.HasSuffix(key, "_id")
}
