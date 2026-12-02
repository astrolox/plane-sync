package item

import (
	"strings"
	"testing"
)

func TestFromHTML(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"blank", "  \n ", ""},
		{"paragraph", "<p>Hello</p>", "Hello"},
		{"two paragraphs", "<p>One</p><p>Two</p>", "One\n\nTwo"},
		{"bold and italic", "<p><strong>b</strong> and <em>i</em></p>", "**b** and _i_"},
		{"heading", "<h2>Title</h2><p>x</p>", "## Title\n\nx"},
		{"bullets", "<ul><li>a</li><li>b</li></ul>", "- a\n- b"},
		{"link", `<p><a href="https://example.com/x">text</a></p>`, "[text](https://example.com/x)"},
		{"bare link stays bare", `<p><a href="https://example.com/x">https://example.com/x</a></p>`, "https://example.com/x"},
		{"no escaping of markdown", "<p>*not italic* and _x_ # y</p>", "*not italic* and _x_ # y"},
		{"code block", "<pre><code>a\nb\n</code></pre>", "```\na\nb\n```"},
		{"inline code", "<p>use <code>go test</code></p>", "use `go test`"},
		{"br keeps newline", "<p>one<br>two</p>", "one\ntwo"},
		{"raw newline in paragraph", "<p>one\ntwo</p>", "one\ntwo"},
		{"indent in paragraph", "<p>- a\n  - nested</p>", "- a\n  - nested"},
		{"entities", "<p>a &lt;account&gt; &amp; b</p>", "a <account> & b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := FromHTML(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("FromHTML(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
		})
	}
}

func TestToHTML(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", "<p></p>"},
		{"blank", " \n", "<p></p>"},
		{"paragraph", "Hello", "<p>Hello</p>"},
		{"bold", "**b**", "<p><strong>b</strong></p>"},
		{"hard wrap", "one\ntwo", "<p>one<br>\ntwo</p>"},
		{"heading", "## T", "<h2>T</h2>"},
		{"placeholder survives", "use <account> here", "<p>use &lt;account&gt; here</p>"},
		{"html block is literal", "<div>x</div>", "<p>&lt;div&gt;x&lt;/div&gt;</p>"},
		{"strikethrough", "~~x~~", "<p><del>x</del></p>"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ToHTML(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("ToHTML(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
		})
	}
	t.Run("table", func(t *testing.T) {
		got, err := ToHTML("|a|b|\n|-|-|\n|1|2|")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "<table>") {
			t.Errorf("got %q", got)
		}
	})
}

// What a person writes in a file survives being sent to Plane and read back.
func TestMarkdownRoundTrip(t *testing.T) {
	for _, md := range []string{
		"Simple paragraph.",
		"One\n\nTwo",
		"Line one\nline two",
		"## Heading\n\ntext",
		"- a\n- b\n- c",
		"1. first\n2. second",
		"```\ncode here\n  indented\n```",
		"Use `inline` code.",
		"A [link](https://example.com).",
		"https://example.com/bare",
		"**bold** and _italic_",
		"Keep <placeholder> text",
	} {
		html, err := ToHTML(md)
		if err != nil {
			t.Fatalf("%q: %v", md, err)
		}
		back, err := FromHTML(html)
		if err != nil {
			t.Fatalf("%q: %v", md, err)
		}
		if back != md {
			t.Errorf("round trip changed text\n in  %q\n html %q\n out %q", md, html, back)
		}
	}
}
