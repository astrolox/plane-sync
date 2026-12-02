package item

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	md "github.com/JohannesKaufmann/html-to-markdown"
	"github.com/JohannesKaufmann/html-to-markdown/plugin"
	"github.com/PuerkitoBio/goquery"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	ghtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
	"golang.org/x/net/html"
)

// Much of the text on Plane is markdown typed as plain text: raw newlines and
// indentation inside a paragraph. An HTML converter would collapse those, so
// they are swapped for placeholders (private use characters) first.
const (
	newlineMark = "\ue000"
	spaceMark   = "\ue001"
)

var (
	brNewline  = regexp.MustCompile(`(<br\s*/?>)\r?\n`)
	blankLines = regexp.MustCompile(`\n{3,}`)
)

// FromHTML converts Plane's HTML to markdown.
func FromHTML(src string) (string, error) {
	if strings.TrimSpace(src) == "" {
		return "", nil
	}
	src = brNewline.ReplaceAllString(src, "$1")
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return "", fmt.Errorf("parsing HTML: %w", err)
	}
	protect(doc, false)
	var buf bytes.Buffer
	if err := html.Render(&buf, doc); err != nil {
		return "", fmt.Errorf("rendering HTML: %w", err)
	}
	// Escaping is off: the text is usually markdown already.
	conv := md.NewConverter("", true, &md.Options{
		EscapeMode:       "disabled",
		CodeBlockStyle:   "fenced",
		BulletListMarker: "-",
		HeadingStyle:     "atx",
	})
	conv.Use(plugin.GitHubFlavored())
	// A link whose text is its address stays a bare address.
	conv.AddRules(md.Rule{Filter: []string{"a"}, Replacement: func(content string, sel *goquery.Selection, _ *md.Options) *string {
		href, _ := sel.Attr("href")
		if href != "" && sel.Text() == href && strings.Contains(href, "://") {
			return md.String(href)
		}
		return nil // the default rule
	}})
	out, err := conv.ConvertString(buf.String())
	if err != nil {
		return "", fmt.Errorf("converting HTML to markdown: %w", err)
	}
	out = strings.ReplaceAll(out, spaceMark, " ")
	lines := strings.Split(strings.ReplaceAll(out, newlineMark, "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return TrimBlock(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")), nil
}

// protect marks the line breaks and indentation that must survive conversion.
func protect(n *html.Node, inText bool) {
	if n.Type == html.ElementNode {
		switch n.Data {
		case "pre":
			trimCodeEnd(n)
			return
		case "p", "div":
			inText = n.Data == "p"
		case "ul", "ol", "table":
			inText = false
		}
	}
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		switch {
		case c.Type == html.ElementNode && c.Data == "br":
			n.InsertBefore(&html.Node{Type: html.TextNode, Data: newlineMark}, c)
			n.RemoveChild(c)
		case c.Type == html.TextNode && inText:
			atStart := c.PrevSibling == nil ||
				(c.PrevSibling.Type == html.TextNode && strings.HasSuffix(c.PrevSibling.Data, newlineMark))
			c.Data = markText(c.Data, atStart)
		default:
			protect(c, inText)
		}
		c = next
	}
}

// trimCodeEnd drops the final newline of a code block, which would otherwise
// add a blank line inside the fence on every round trip.
func trimCodeEnd(n *html.Node) {
	for n.LastChild != nil {
		n = n.LastChild
		if n.Type == html.TextNode {
			n.Data = strings.TrimRight(n.Data, "\n")
			return
		}
	}
}

func markText(s string, atStart bool) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if i > 0 || atStart {
			rest := strings.TrimLeft(l, " ")
			lines[i] = strings.Repeat(spaceMark, len(l)-len(rest)) + rest
		}
	}
	return strings.Join(lines, newlineMark)
}

// literalHTML renders anything that looks like raw HTML as text, so that
// placeholders such as <account> are not dropped.
type literalHTML struct{}

func (literalHTML) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindRawHTML, func(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			segs := n.(*ast.RawHTML).Segments
			for i := 0; i < segs.Len(); i++ {
				seg := segs.At(i)
				_, _ = w.Write(util.EscapeHTML(seg.Value(source)))
			}
		}
		return ast.WalkSkipChildren, nil
	})
	reg.Register(ast.KindHTMLBlock, func(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			var raw bytes.Buffer
			lines := n.Lines()
			for i := 0; i < lines.Len(); i++ {
				seg := lines.At(i)
				raw.Write(seg.Value(source))
			}
			if block := n.(*ast.HTMLBlock); block.HasClosure() {
				seg := block.ClosureLine
				raw.Write(seg.Value(source))
			}
			text := util.EscapeHTML(bytes.TrimRight(raw.Bytes(), "\n"))
			_, _ = w.WriteString("<p>")
			_, _ = w.Write(bytes.ReplaceAll(text, []byte("\n"), []byte("<br>\n")))
			_, _ = w.WriteString("</p>\n")
		}
		return ast.WalkContinue, nil
	})
}

var toHTML = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(
		ghtml.WithHardWraps(),
		renderer.WithNodeRenderers(util.Prioritized(literalHTML{}, 100)),
	),
)

// ToHTML converts markdown to the HTML sent to Plane.
func ToHTML(src string) (string, error) {
	if strings.TrimSpace(src) == "" {
		return "<p></p>", nil
	}
	var buf bytes.Buffer
	if err := toHTML.Convert([]byte(src), &buf); err != nil {
		return "", fmt.Errorf("converting markdown to HTML: %w", err)
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}
