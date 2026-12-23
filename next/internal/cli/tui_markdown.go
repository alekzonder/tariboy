package cli

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

var markdown = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough))

type reply []byte

func chatMarkdown(source string, width int) string {
	r := reply(source)
	root := markdown.Parser().Parse(text.NewReader(r))
	return r.blocks(root, width)
}

func (r reply) blocks(parent ast.Node, width int) string {
	var b strings.Builder
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		if b.Len() > 0 {
			b.WriteByte('\n')
			if n.HasBlankPreviousLines() {
				b.WriteByte('\n')
			}
		}
		b.WriteString(r.block(n, width))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (r reply) block(node ast.Node, width int) string {
	switch n := node.(type) {
	case *ast.Heading:
		return lipgloss.NewStyle().Bold(true).Render(strings.Repeat("#", n.Level) + " " + r.inline(n))
	case *ast.Blockquote:
		return prefixLines(muted.Render("│ "), r.blocks(n, width-2))
	case *ast.List:
		var items []string
		for item, i := n.FirstChild(), n.Start; item != nil; item, i = item.NextSibling(), i+1 {
			marker := "• "
			if n.IsOrdered() {
				marker = fmt.Sprintf("%d. ", i)
			}
			body := r.blocks(item, width-len(marker))
			items = append(items, marker+strings.ReplaceAll(body, "\n", "\n  "))
		}
		return strings.Join(items, "\n")
	case *ast.FencedCodeBlock:
		return prefixLines("  ", codeText(string(n.Lines().Value(r)), string(n.Language(r))))
	case *ast.HTMLBlock, *ast.CodeBlock:
		return prefixLines("  ", strings.TrimSuffix(string(node.Lines().Value(r)), "\n"))
	case *ast.ThematicBreak:
		return muted.Render(strings.Repeat("─", max(1, width)))
	case *ext.Table:
		return r.table(n, width)
	}
	return ansi.Wrap(r.inline(node), max(1, width), "")
}

func prefixLines(prefix, body string) string {
	return prefix + strings.ReplaceAll(body, "\n", "\n"+prefix)
}

func (r reply) inline(parent ast.Node) string {
	var b strings.Builder
	for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Text:
			b.Write(n.Segment.Value(r))
			if n.HardLineBreak() || n.SoftLineBreak() {
				b.WriteByte('\n')
			}
		case *ast.String:
			b.Write(n.Value)
		case *ast.Emphasis:
			b.WriteString(lipgloss.NewStyle().Bold(n.Level == 2).Italic(n.Level == 1).Render(r.inline(n)))
		case *ext.Strikethrough:
			b.WriteString(muted.Strikethrough(true).Render(r.inline(n)))
		case *ast.CodeSpan:
			b.WriteString(mint.Render(r.inline(n)))
		case *ast.Link:
			label := r.inline(n)
			b.WriteString(mint.Underline(true).Render(label))
			if label != string(n.Destination) {
				b.WriteString(muted.Render(" (" + string(n.Destination) + ")"))
			}
		case *ast.AutoLink:
			b.WriteString(mint.Underline(true).Render(string(n.Label(r))))
		case *ast.RawHTML:
			b.Write(n.Segments.Value(r))
		default:
			b.WriteString(r.inline(node))
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (r reply) table(n *ext.Table, width int) string {
	var rows [][]string
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		var cells []string
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			cells = append(cells, r.inline(c))
		}
		rows = append(rows, cells)
	}
	if width < 5*len(n.Alignments)+1 {
		var lines []string
		for _, cells := range rows {
			lines = append(lines, strings.Join(cells, " | "))
		}
		return strings.Join(lines, "\n")
	}
	t := table.New().Border(lipgloss.NormalBorder()).BorderStyle(muted).Headers(rows[0]...).Rows(rows[1:]...).StyleFunc(func(row, col int) lipgloss.Style {
		return lipgloss.NewStyle().Bold(row == table.HeaderRow).Padding(0, 1)
	})
	rendered := t.String()
	if lipgloss.Width(rendered) > width {
		return t.Width(width).String()
	}
	return rendered
}

func codeText(source, lang string) string {
	source = strings.TrimSuffix(source, "\n")
	if lang == "" || len(source) > 16<<10 {
		return source
	}
	lexer := lexers.Get(lang)
	if lexer == nil {
		return source
	}
	tokens, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, source)
	if err != nil {
		return source
	}
	var b strings.Builder
	for token := tokens(); token != chroma.EOF; token = tokens() {
		switch token.Type.Category() {
		case chroma.Keyword:
			b.WriteString(violet.Render(token.Value))
		case chroma.Comment:
			b.WriteString(muted.Render(token.Value))
		case chroma.Literal:
			b.WriteString(mint.Render(token.Value))
		default:
			b.WriteString(token.Value)
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}
