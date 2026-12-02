package item

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func fullItem() *Item {
	return &Item{
		ID:        "EXAMPLE-21",
		Title:     "Fix interval prefix parsing",
		State:     "In Progress",
		Priority:  "high",
		Labels:    []string{"defect", "cli"},
		Modules:   []string{"Example module"},
		Assignees: []string{"jane"},
		Parent:    "EXAMPLE-106",
		Relations: map[string][]string{
			"blocked_by": {"EXAMPLE-52"},
			"blocking":   {},
			"relates_to": {"EXAMPLE-3", "EXAMPLE-10"},
		},
		StartDate:   "2026-11-20",
		TargetDate:  "2026-12-05",
		Description: "First paragraph.\n\n- a\n- b",
		Comments: []Comment{
			{ID: "c-7f3a9e", Heading: "2026-11-29 09:15 · jane · c-7f3a9e", Body: "Existing comment."},
			{Heading: NewHeading, Body: "A new one."},
		},
	}
}

func TestRenderParseRoundTrip(t *testing.T) {
	it := fullItem()
	data := Render(it)
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse(Render()) error: %v\n%s", err, data)
	}
	if got.ID != it.ID || got.Title != it.Title || got.State != it.State || got.Priority != it.Priority ||
		got.Parent != it.Parent || got.StartDate != it.StartDate || got.TargetDate != it.TargetDate ||
		got.Description != it.Description {
		t.Errorf("scalar fields differ:\n got %+v\nwant %+v", got, it)
	}
	if !slices.Equal(got.Labels, it.Labels) || !slices.Equal(got.Modules, it.Modules) || !slices.Equal(got.Assignees, it.Assignees) {
		t.Errorf("lists differ: %+v", got)
	}
	if !slices.Equal(got.Relations["blocked_by"], []string{"EXAMPLE-52"}) ||
		!slices.Equal(got.Relations["relates_to"], []string{"EXAMPLE-3", "EXAMPLE-10"}) {
		t.Errorf("relations differ: %v", got.Relations)
	}
	if len(got.Relations["blocking"]) != 0 {
		t.Errorf("empty relation came back non-empty: %v", got.Relations["blocking"])
	}
	if !reflect.DeepEqual(got.Comments, it.Comments) {
		t.Errorf("comments differ:\n got %+v\nwant %+v", got.Comments, it.Comments)
	}
	// The canonical form is stable: rendering what was parsed gives the same bytes.
	if again := Render(got); string(again) != string(data) {
		t.Errorf("render is not stable:\n--- first\n%s\n--- second\n%s", data, again)
	}
}

func TestRenderFormat(t *testing.T) {
	it := &Item{ID: "X-1", Title: "T", State: "Todo", Priority: "none"}
	want := `---
id: X-1
title: T
state: Todo
priority: none
labels: []
modules: []
assignees: []
blocked_by: []
blocking: []
target_date: null
---

# Description

# Comments
`
	if got := string(Render(it)); got != want {
		t.Errorf("Render mismatch:\n--- got\n%s\n--- want\n%s", got, want)
	}
}

func TestRenderOmitsEmptyOptionalFields(t *testing.T) {
	out := string(Render(&Item{Title: "T"}))
	for _, key := range []string{"id:", "parent:", "start_date:", "relates_to:", "duplicate:"} {
		if strings.Contains(out, key) {
			t.Errorf("unset field %q was written:\n%s", key, out)
		}
	}
	if !strings.Contains(out, "target_date: null") {
		t.Errorf("target_date should always be written:\n%s", out)
	}
}

func TestRenderQuotesAwkwardStrings(t *testing.T) {
	for _, title := range []string{
		"has: colon", "# starts with hash", "- dash", "true", "null", "123", `quote "x"`,
		"it's", "multi\nline", "trailing space ", "[bracket]", "{brace}", "emoji 🚀 ünïcode",
	} {
		it := &Item{ID: "X-1", Title: title, Labels: []string{title}}
		got, err := Parse(Render(it))
		if err != nil {
			t.Errorf("title %q: %v", title, err)
			continue
		}
		if got.Title != title {
			t.Errorf("title %q came back as %q", title, got.Title)
		}
		if len(got.Labels) != 1 || got.Labels[0] != title {
			t.Errorf("label %q came back as %q", title, got.Labels)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]struct {
		in   string
		want string
	}{
		"no front matter":   {"# Hello\n", "no front matter"},
		"unterminated":      {"---\ntitle: x\n", "no front matter"},
		"unknown field":     {"---\ntitle: x\nbogus: 1\n---\n", "bogus"},
		"bad yaml":          {"---\ntitle: [unclosed\n---\n", "front matter"},
		"bad date":          {"---\ntitle: x\nstart_date: 20/11/2026\n---\n", "YYYY-MM-DD"},
		"bad target date":   {"---\ntitle: x\ntarget_date: tomorrow\n---\n", "YYYY-MM-DD"},
		"impossible date":   {"---\ntitle: x\ntarget_date: 2026-13-45\n---\n", "YYYY-MM-DD"},
		"attachments field": {"---\ntitle: x\nattachments: [a.png]\n---\n", "attachments"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(c.in))
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

func TestParseTolerates(t *testing.T) {
	t.Run("CRLF and BOM", func(t *testing.T) {
		in := "\ufeff---\r\nid: X-1\r\ntitle: T\r\n---\r\n\r\n# Description\r\n\r\nBody\r\n"
		it, err := Parse([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if it.ID != "X-1" || it.Description != "Body" {
			t.Errorf("got %+v", it)
		}
	})
	t.Run("no Description heading", func(t *testing.T) {
		it, err := Parse([]byte("---\ntitle: T\n---\n\nJust text.\n"))
		if err != nil {
			t.Fatal(err)
		}
		if it.Description != "Just text." {
			t.Errorf("description = %q", it.Description)
		}
	})
	t.Run("trailing space after closing fence", func(t *testing.T) {
		if _, err := Parse([]byte("---\ntitle: T\n---  \n\nbody\n")); err != nil {
			t.Error(err)
		}
	})
	t.Run("closing fence at end of file", func(t *testing.T) {
		it, err := Parse([]byte("---\ntitle: T\n---"))
		if err != nil {
			t.Fatal(err)
		}
		if it.Title != "T" || it.Description != "" {
			t.Errorf("got %+v", it)
		}
	})
}

func TestCommentsSectionInDescription(t *testing.T) {
	// A description may contain a "# Comments" heading of its own; only a
	// heading followed by a comment heading (or nothing) starts the section.
	it := &Item{
		Title:       "T",
		Description: "Intro\n\n# Comments\n\nthese are my notes",
		Comments:    []Comment{{Heading: NewHeading, Body: "real comment"}},
	}
	got, err := Parse(Render(it))
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != it.Description {
		t.Errorf("description = %q, want %q", got.Description, it.Description)
	}
	if len(got.Comments) != 1 || got.Comments[0].Body != "real comment" {
		t.Errorf("comments = %+v", got.Comments)
	}
}

func TestCommentBodyKeepsInnerStructure(t *testing.T) {
	body := "line one\n\n```\ncode\n```\n\nline two"
	it := &Item{Title: "T", Comments: []Comment{{Heading: NewHeading, Body: body}}}
	got, err := Parse(Render(it))
	if err != nil {
		t.Fatal(err)
	}
	if got.Comments[0].Body != body {
		t.Errorf("body = %q, want %q", got.Comments[0].Body, body)
	}
}

func TestCommentHeadingIDs(t *testing.T) {
	in := "---\ntitle: T\n---\n\n# Comments\n\n## 2026-11-29 09:15 · jane · c-7f3a9e\nold\n\n## new\nfresh\n"
	it, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(it.Comments) != 2 {
		t.Fatalf("comments = %+v", it.Comments)
	}
	if it.Comments[0].ID != "c-7f3a9e" || it.Comments[0].Body != "old" {
		t.Errorf("first = %+v", it.Comments[0])
	}
	if it.Comments[1].ID != "" || it.Comments[1].Heading != NewHeading || it.Comments[1].Body != "fresh" {
		t.Errorf("second = %+v", it.Comments[1])
	}
}

func TestEscapeHeadings(t *testing.T) {
	text := "before\n## new\nmiddle\n## 2026-11-29 09:15 · jane · c-7f3a9e\nafter\n## unrelated"
	esc := EscapeHeadings(text)
	if strings.Contains(esc, "\n## new") || strings.Contains(esc, "\n## 2026") {
		t.Errorf("comment headings were not escaped:\n%s", esc)
	}
	if !strings.Contains(esc, "\n## unrelated") {
		t.Errorf("an ordinary heading was escaped:\n%s", esc)
	}
	// Escaped text placed in a comment must not be read back as new comments.
	it := &Item{Title: "T", Comments: []Comment{{Heading: NewHeading, Body: esc}}}
	got, err := Parse(Render(it))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Comments) != 1 {
		t.Errorf("escaped text split into %d comments", len(got.Comments))
	}
}

func TestSplit(t *testing.T) {
	front, body, ok := Split([]byte("---\na: 1\n---\nrest\n"))
	if !ok || front != "a: 1\n" || body != "rest\n" {
		t.Errorf("got %q %q %v", front, body, ok)
	}
	for _, in := range []string{"", "text", "--\na\n---\n", " ---\na\n---\n"} {
		if _, _, ok := Split([]byte(in)); ok {
			t.Errorf("Split(%q) should not find front matter", in)
		}
	}
}

func TestLooksLikeItem(t *testing.T) {
	cases := map[string]bool{
		"---\ntitle: x\n---\n":          true,
		"---\ntitle : x\n---\n":         true,
		"---\nid: A-1\ntitle: x\n---\n": true,
		"---\ntitle: [broken\n---\n":    true, // damaged files are reported, not ignored
		"---\nname: x\n---\n":           false,
		"---\n  title: nested\n---\n":   false,
		"# Readme\n":                    false,
		"title: x\n":                    false,
		"---\nsubtitle: x\n---\n":       false,
		"":                              false,
	}
	for in, want := range cases {
		if got := LooksLikeItem([]byte(in)); got != want {
			t.Errorf("LooksLikeItem(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestGuessID(t *testing.T) {
	cases := map[string]string{
		"---\nid: example-21\ntitle: [broken\n---\n": "EXAMPLE-21",
		"---\nid: \"AB_C-7\"\ntitle: x\n---\n":       "AB_C-7",
		"---\nid: 'X-1'\n---\n":                      "X-1",
		"---\ntitle: x\n---\n":                       "",
		"---\nid: nonsense\n---\n":                   "",
		"no front matter":                            "",
	}
	for in, want := range cases {
		if got := GuessID([]byte(in)); got != want {
			t.Errorf("GuessID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIdentifiers(t *testing.T) {
	p, n := SplitIdentifier("EXAMPLE-21")
	if p != "EXAMPLE" || n != 21 {
		t.Errorf("got %q %d", p, n)
	}
	p, n = SplitIdentifier("A-B-7")
	if p != "A-B" || n != 7 {
		t.Errorf("got %q %d", p, n)
	}
	p, n = SplitIdentifier("NODASH")
	if p != "NODASH" || n != 0 {
		t.Errorf("got %q %d", p, n)
	}

	ids := []string{"B-1", "A-10", "A-9", "A-2", "A-100", "B-0"}
	SortIdentifiers(ids)
	want := []string{"A-2", "A-9", "A-10", "A-100", "B-0", "B-1"}
	if !slices.Equal(ids, want) {
		t.Errorf("sorted = %v, want %v", ids, want)
	}
	if CompareIdentifiers("A-1", "A-1") != 0 {
		t.Error("equal identifiers should compare equal")
	}
}

func TestRelations(t *testing.T) {
	var it Item
	if it.HasRelation("blocked_by", "X-1") {
		t.Error("zero item has a relation")
	}
	it.SetRelation("blocked_by", "X-10", true)
	it.SetRelation("blocked_by", "X-2", true)
	it.SetRelation("blocked_by", "X-2", true) // adding twice does not duplicate
	if !slices.Equal(it.Relations["blocked_by"], []string{"X-2", "X-10"}) {
		t.Errorf("relations = %v", it.Relations["blocked_by"])
	}
	if !it.HasRelation("blocked_by", "X-10") {
		t.Error("HasRelation false after SetRelation")
	}
	it.SetRelation("blocked_by", "X-2", false)
	if it.HasRelation("blocked_by", "X-2") || !it.HasRelation("blocked_by", "X-10") {
		t.Errorf("relations = %v", it.Relations["blocked_by"])
	}
	it.SetRelation("blocked_by", "X-99", false) // removing an absent entry is fine
}

func TestInverseIsSymmetric(t *testing.T) {
	for _, typ := range RelationTypes {
		inv, ok := Inverse[typ]
		if !ok {
			t.Errorf("no inverse for %s", typ)
			continue
		}
		if Inverse[inv] != typ {
			t.Errorf("Inverse[Inverse[%s]] = %s", typ, Inverse[inv])
		}
	}
	if len(Inverse) != len(RelationTypes) {
		t.Errorf("Inverse has %d entries, RelationTypes %d", len(Inverse), len(RelationTypes))
	}
}

func TestEveryRelationTypeRoundTrips(t *testing.T) {
	it := &Item{Title: "T", Relations: map[string][]string{}}
	for i, typ := range RelationTypes {
		it.Relations[typ] = []string{"X-" + string(rune('1'+i))}
	}
	got, err := Parse(Render(it))
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range RelationTypes {
		if !slices.Equal(got.Relations[typ], it.Relations[typ]) {
			t.Errorf("%s: got %v want %v", typ, got.Relations[typ], it.Relations[typ])
		}
	}
}

func TestClone(t *testing.T) {
	orig := fullItem()
	c := orig.Clone()
	if !reflect.DeepEqual(orig, c) {
		t.Fatalf("clone differs:\n%+v\n%+v", orig, c)
	}
	c.Labels[0] = "changed"
	c.Modules[0] = "changed"
	c.Assignees[0] = "changed"
	c.Comments[0].Body = "changed"
	c.Relations["blocked_by"][0] = "changed"
	c.Relations["new"] = []string{"x"}
	if orig.Labels[0] == "changed" || orig.Modules[0] == "changed" || orig.Assignees[0] == "changed" ||
		orig.Comments[0].Body == "changed" || orig.Relations["blocked_by"][0] == "changed" {
		t.Error("clone shares memory with the original")
	}
	if _, ok := orig.Relations["new"]; ok {
		t.Error("clone shares the relations map")
	}
}

func TestTrimBlock(t *testing.T) {
	cases := map[string]string{
		"":                  "",
		"\n\n  text  \n\n":  "  text",
		"\n   \n\tx\n":      "\tx",
		"a\n\nb\n\n":        "a\n\nb",
		"   \n":             "",
		"keep   indent\r\n": "keep   indent",
	}
	for in, want := range cases {
		if got := TrimBlock(in); got != want {
			t.Errorf("TrimBlock(%q) = %q, want %q", in, got, want)
		}
	}
}
