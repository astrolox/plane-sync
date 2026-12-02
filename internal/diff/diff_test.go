package diff

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestUnifiedEqual(t *testing.T) {
	if got := Unified("a", "b", "same\n", "same\n"); got != "" {
		t.Errorf("got %q", got)
	}
	if got := Unified("a", "b", "", ""); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestUnifiedExact(t *testing.T) {
	cases := []struct {
		name, a, b, want string
	}{
		{
			"change one line",
			"one\ntwo\nthree\n", "one\nTWO\nthree\n",
			"--- a\n+++ b\n@@ -1,3 +1,3 @@\n one\n-two\n+TWO\n three\n",
		},
		{
			"append",
			"one\n", "one\ntwo\n",
			"--- a\n+++ b\n@@ -1,1 +1,2 @@\n one\n+two\n",
		},
		{
			"delete last",
			"one\ntwo\n", "one\n",
			"--- a\n+++ b\n@@ -1,2 +1,1 @@\n one\n-two\n",
		},
		{
			"from empty",
			"", "new\n",
			"--- a\n+++ b\n@@ -0,0 +1,1 @@\n+new\n",
		},
		{
			"to empty",
			"old\n", "",
			"--- a\n+++ b\n@@ -1,1 +0,0 @@\n-old\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Unified("a", "b", c.a, c.b); got != c.want {
				t.Errorf("\n--- got\n%s--- want\n%s", got, c.want)
			}
		})
	}
}

func numbered(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("line %d", i+1)
	}
	return out
}

func TestUnifiedContextAndHunks(t *testing.T) {
	a := numbered(30)
	b := slices.Clone(a)
	b[2] = "changed early"
	b[27] = "changed late"
	got := Unified("a", "b", strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	if n := strings.Count(got, "@@ -"); n != 2 {
		t.Errorf("want 2 hunks, got %d:\n%s", n, got)
	}
	// Three lines of context around the first change, and no more.
	if !strings.Contains(got, " line 1\n line 2\n-line 3\n+changed early\n line 4\n line 5\n line 6\n") {
		t.Errorf("unexpected context:\n%s", got)
	}
	if strings.Contains(got, " line 7\n") || strings.Contains(got, " line 15\n") {
		t.Errorf("too much context:\n%s", got)
	}
}

func TestUnifiedNearbyChangesShareAHunk(t *testing.T) {
	a := numbered(12)
	b := slices.Clone(a)
	b[2] = "x"
	b[8] = "y"
	got := Unified("a", "b", strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	if n := strings.Count(got, "@@ -"); n != 1 {
		t.Errorf("want 1 hunk, got %d:\n%s", n, got)
	}
}

// apply replays a unified diff of the kind Unified produces, to check that it
// describes the change exactly.
func apply(t *testing.T, a, diff string) string {
	t.Helper()
	src := lines(a)
	var out []string
	pos := 0
	var cur []string
	for l := range strings.SplitSeq(strings.TrimSuffix(diff, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "---"), strings.HasPrefix(l, "+++"):
		case strings.HasPrefix(l, "@@"):
			var as, ac, bs, bc int
			if _, err := fmt.Sscanf(l, "@@ -%d,%d +%d,%d @@", &as, &ac, &bs, &bc); err != nil {
				t.Fatalf("bad hunk header %q", l)
			}
			start := as - 1
			if ac == 0 {
				start = as
			}
			out = append(out, src[pos:start]...)
			pos = start
			cur = nil
		case l == "":
			t.Fatalf("empty diff line")
		default:
			switch l[0] {
			case ' ':
				if src[pos] != l[1:] {
					t.Fatalf("context mismatch at %d: %q vs %q", pos, src[pos], l[1:])
				}
				out = append(out, l[1:])
				pos++
			case '-':
				if src[pos] != l[1:] {
					t.Fatalf("delete mismatch at %d: %q vs %q", pos, src[pos], l[1:])
				}
				pos++
			case '+':
				out = append(out, l[1:])
			}
		}
	}
	_ = cur
	out = append(out, src[pos:]...)
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

func TestUnifiedReplays(t *testing.T) {
	cases := [][2][]string{
		{numbered(10), {"line 1", "line 2", "inserted", "line 3", "line 4", "line 5", "line 6", "line 7", "line 8", "line 9", "line 10"}},
		{numbered(20), numbered(5)},
		{numbered(5), numbered(20)},
		{{"a", "b", "c", "d"}, {"d", "c", "b", "a"}},
		{{"a", "a", "a"}, {"a", "a"}},
		{{}, numbered(3)},
		{numbered(3), {}},
		{numbered(40), append(append(numbered(15), "mid"), numbered(40)[20:]...)},
	}
	for i, c := range cases {
		a, b := strings.Join(c[0], "\n"), strings.Join(c[1], "\n")
		if a != "" {
			a += "\n"
		}
		if b != "" {
			b += "\n"
		}
		d := Unified("a", "b", a, b)
		if a == b {
			if d != "" {
				t.Errorf("case %d: diff of equal text: %q", i, d)
			}
			continue
		}
		if got := apply(t, a, d); got != b {
			t.Errorf("case %d: replaying diff gave\n%q\nwant\n%q\ndiff:\n%s", i, got, b, d)
		}
	}
}

func TestUnifiedTrailingNewlineIgnored(t *testing.T) {
	// The diff is line based and does not mark a missing final newline; two
	// texts differing only in that are reported as different but with no hunks.
	got := Unified("a", "b", "x\n", "x")
	if strings.Contains(got, "@@") {
		t.Errorf("unexpected hunk:\n%s", got)
	}
}
