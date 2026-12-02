// Package item is the on-disk item file format: YAML front matter plus a
// markdown body with description and comments.
package item

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// NewHeading is the heading of a comment added locally and not yet pushed.
const NewHeading = "new"

// RelationTypes in the fixed order they are written to a file.
var RelationTypes = []string{
	"blocked_by", "blocking", "relates_to", "duplicate",
	"start_after", "start_before", "finish_after", "finish_before",
}

// Inverse maps a relation type to the type the other item records.
var Inverse = map[string]string{
	"blocked_by": "blocking", "blocking": "blocked_by",
	"relates_to": "relates_to", "duplicate": "duplicate",
	"start_after": "start_before", "start_before": "start_after",
	"finish_after": "finish_before", "finish_before": "finish_after",
}

// Priorities Plane accepts.
var Priorities = []string{"urgent", "high", "medium", "low", "none"}

// Comment is one "## ..." block of the comments section.
type Comment struct {
	ID      string // short id such as c-7f3a9e; empty for a new comment
	Heading string // heading text without "## "
	Body    string
}

// Item is the parsed form of an item file. Empty strings mean unset.
type Item struct {
	ID          string
	Title       string
	State       string
	Priority    string
	Labels      []string
	Modules     []string
	Assignees   []string
	Parent      string
	Relations   map[string][]string // by relation type
	StartDate   string
	TargetDate  string
	Description string
	Comments    []Comment
}

// Clone returns a deep copy.
func (it *Item) Clone() *Item {
	c := *it
	c.Labels = slices.Clone(it.Labels)
	c.Modules = slices.Clone(it.Modules)
	c.Assignees = slices.Clone(it.Assignees)
	c.Comments = slices.Clone(it.Comments)
	c.Relations = map[string][]string{}
	for k, v := range it.Relations {
		c.Relations[k] = slices.Clone(v)
	}
	return &c
}

// HasRelation reports whether the item lists other under relation type typ.
func (it *Item) HasRelation(typ, other string) bool {
	return slices.Contains(it.Relations[typ], other)
}

// SetRelation adds or removes one relation entry.
func (it *Item) SetRelation(typ, other string, present bool) {
	if it.Relations == nil {
		it.Relations = map[string][]string{}
	}
	list := slices.DeleteFunc(slices.Clone(it.Relations[typ]), func(s string) bool { return s == other })
	if present {
		list = append(list, other)
		SortIdentifiers(list)
	}
	it.Relations[typ] = list
}

// SplitIdentifier splits EXAMPLE-21 into ("EXAMPLE", 21).
func SplitIdentifier(id string) (string, int) {
	i := strings.LastIndexByte(id, '-')
	if i < 0 {
		return id, 0
	}
	n, _ := strconv.Atoi(id[i+1:])
	return id[:i], n
}

// CompareIdentifiers orders identifiers by project, then number.
func CompareIdentifiers(a, b string) int {
	ap, an := SplitIdentifier(a)
	bp, bn := SplitIdentifier(b)
	if c := strings.Compare(ap, bp); c != 0 {
		return c
	}
	if an != bn {
		return an - bn
	}
	return strings.Compare(a, b)
}

// SortIdentifiers sorts in place with CompareIdentifiers.
func SortIdentifiers(ids []string) { slices.SortFunc(ids, CompareIdentifiers) }

type frontMatter struct {
	ID           string   `yaml:"id"`
	Title        string   `yaml:"title"`
	State        string   `yaml:"state"`
	Priority     string   `yaml:"priority"`
	Labels       []string `yaml:"labels"`
	Modules      []string `yaml:"modules"`
	Assignees    []string `yaml:"assignees"`
	Parent       string   `yaml:"parent"`
	BlockedBy    []string `yaml:"blocked_by"`
	Blocking     []string `yaml:"blocking"`
	RelatesTo    []string `yaml:"relates_to"`
	Duplicate    []string `yaml:"duplicate"`
	StartAfter   []string `yaml:"start_after"`
	StartBefore  []string `yaml:"start_before"`
	FinishAfter  []string `yaml:"finish_after"`
	FinishBefore []string `yaml:"finish_before"`
	StartDate    string   `yaml:"start_date"`
	TargetDate   string   `yaml:"target_date"`
}

func (f *frontMatter) relations() map[string]*[]string {
	return map[string]*[]string{
		"blocked_by": &f.BlockedBy, "blocking": &f.Blocking,
		"relates_to": &f.RelatesTo, "duplicate": &f.Duplicate,
		"start_after": &f.StartAfter, "start_before": &f.StartBefore,
		"finish_after": &f.FinishAfter, "finish_before": &f.FinishBefore,
	}
}

// Split separates the front matter block from the body. ok is false when the
// data does not start with a front matter block.
func Split(data []byte) (front, body string, ok bool) {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	s = strings.TrimPrefix(s, "\ufeff")
	rest, found := strings.CutPrefix(s, "---\n")
	if !found {
		return "", "", false
	}
	for off := 0; off < len(rest); {
		end := strings.IndexByte(rest[off:], '\n')
		line, next := rest[off:], len(rest)
		if end >= 0 {
			line, next = rest[off:off+end], off+end+1
		}
		if strings.TrimRight(line, " \t") == "---" {
			return rest[:off], rest[next:], true
		}
		off = next
	}
	return "", "", false
}

var (
	titleLine = regexp.MustCompile(`(?m)^title[ \t]*:`)
	idLine    = regexp.MustCompile(`(?m)^id[ \t]*:[ \t]*["']?([A-Za-z0-9_]+-[0-9]+)`)
)

// LooksLikeItem reports whether data is an item file: it starts with a front
// matter block that has a title field. This holds even if the YAML is broken,
// so that a damaged item file is reported rather than ignored.
func LooksLikeItem(data []byte) bool {
	front, _, ok := Split(data)
	return ok && titleLine.MatchString(front)
}

// GuessID extracts the id from a file whose front matter does not parse.
func GuessID(data []byte) string {
	front, _, _ := Split(data)
	if m := idLine.FindStringSubmatch(front); m != nil {
		return strings.ToUpper(m[1])
	}
	return ""
}

// Parse reads an item file. Unknown front matter fields are an error, so a
// typo (or a field not yet supported) is never silently ignored.
func Parse(data []byte) (*Item, error) {
	front, body, ok := Split(data)
	if !ok {
		return nil, fmt.Errorf("no front matter block")
	}
	var f frontMatter
	dec := yaml.NewDecoder(strings.NewReader(front))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("front matter: %w", err)
	}
	it := &Item{
		ID: f.ID, Title: f.Title, State: f.State, Priority: f.Priority,
		Labels: f.Labels, Modules: f.Modules, Assignees: f.Assignees,
		Parent: f.Parent, StartDate: f.StartDate, TargetDate: f.TargetDate,
		Relations: map[string][]string{},
	}
	for typ, list := range f.relations() {
		if len(*list) > 0 {
			it.Relations[typ] = *list
		}
	}
	for _, d := range []string{it.StartDate, it.TargetDate} {
		if d != "" {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				return nil, fmt.Errorf("date %q is not YYYY-MM-DD", d)
			}
		}
	}
	it.Description, it.Comments = parseBody(body)
	return it, nil
}

var (
	commentHeading = regexp.MustCompile(`^## (?:(new)|\d{4}-\d\d-\d\d \d\d:\d\d · .* · (c-[0-9a-f]{6,32}))[ \t]*$`)
	escapable      = regexp.MustCompile(`(?m)^(## (?:new|\d{4}-\d\d-\d\d \d\d:\d\d · .* · c-[0-9a-f]{6,32})[ \t]*)$`)
)

func parseBody(body string) (string, []Comment) {
	lines := strings.Split(body, "\n")
	// The comments section starts at the first "# Comments" line followed by
	// a comment heading or nothing, so that a description may use that
	// heading itself.
	split := -1
	for i, l := range lines {
		if strings.TrimRight(l, " \t") != "# Comments" {
			continue
		}
		j := i + 1
		for j < len(lines) && strings.TrimSpace(lines[j]) == "" {
			j++
		}
		if j == len(lines) || commentHeading.MatchString(lines[j]) {
			split = i
			break
		}
	}
	desc := lines
	if split >= 0 {
		desc = lines[:split]
	}
	for i, l := range desc {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if strings.TrimRight(l, " \t") == "# Description" {
			desc = desc[i+1:]
		}
		break
	}
	var comments []Comment
	if split >= 0 {
		var cur *Comment
		var buf []string
		flush := func() {
			if cur != nil {
				cur.Body = TrimBlock(strings.Join(buf, "\n"))
				comments = append(comments, *cur)
			}
			buf = nil
		}
		for _, l := range lines[split+1:] {
			if m := commentHeading.FindStringSubmatch(l); m != nil {
				flush()
				cur = &Comment{ID: m[2], Heading: strings.TrimRight(l[3:], " \t")}
				continue
			}
			buf = append(buf, l)
		}
		flush()
	}
	return TrimBlock(strings.Join(desc, "\n")), comments
}

// TrimBlock removes leading blank lines and trailing white space, keeping the
// indentation of the first line.
func TrimBlock(s string) string {
	s = strings.TrimRight(s, " \t\r\n")
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 || strings.TrimSpace(s[:i]) != "" {
			return s
		}
		s = s[i+1:]
	}
}

// EscapeHeadings stops text that came from the server from being read back as
// a comment heading.
func EscapeHeadings(s string) string { return escapable.ReplaceAllString(s, `\$1`) }

func scalar(v string) *yaml.Node {
	n := &yaml.Node{}
	n.SetString(v)
	if strings.Contains(v, "\n") {
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

func dateNode(v string) *yaml.Node {
	if v == "" {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Value: v}
}

func listNode(values []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	for _, v := range values {
		n.Content = append(n.Content, scalar(v))
	}
	return n
}

// Render writes the item in the canonical file format. Field and section order
// are fixed. List order is preserved; the caller sorts server data.
func Render(it *Item) []byte {
	m := &yaml.Node{Kind: yaml.MappingNode}
	add := func(key string, v *yaml.Node) {
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, v)
	}
	if it.ID != "" {
		add("id", scalar(it.ID))
	}
	add("title", scalar(it.Title))
	add("state", scalar(it.State))
	add("priority", scalar(it.Priority))
	add("labels", listNode(it.Labels))
	add("modules", listNode(it.Modules))
	add("assignees", listNode(it.Assignees))
	if it.Parent != "" {
		add("parent", scalar(it.Parent))
	}
	for _, typ := range RelationTypes {
		if typ == "blocked_by" || typ == "blocking" || len(it.Relations[typ]) > 0 {
			add(typ, listNode(it.Relations[typ]))
		}
	}
	if it.StartDate != "" {
		add("start_date", dateNode(it.StartDate))
	}
	add("target_date", dateNode(it.TargetDate))

	var b bytes.Buffer
	b.WriteString("---\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(m); err != nil {
		panic(fmt.Sprintf("encoding front matter: %v", err)) // only strings: cannot fail
	}
	_ = enc.Close()
	b.WriteString("---\n\n# Description\n")
	if it.Description != "" {
		b.WriteString("\n" + it.Description + "\n")
	}
	b.WriteString("\n# Comments\n")
	for _, c := range it.Comments {
		b.WriteString("\n## " + c.Heading + "\n")
		if c.Body != "" {
			b.WriteString(c.Body + "\n")
		}
	}
	return b.Bytes()
}
