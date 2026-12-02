package item

import (
	"strings"
	"testing"
)

func TestDir(t *testing.T) {
	cases := []struct {
		layout string
		it     Item
		want   string
	}{
		{"status", Item{State: "In Progress"}, "in-progress"},
		{"status", Item{State: "Todo"}, "todo"},
		{"status", Item{State: "  Won't Do  "}, "won't-do"},
		{"status", Item{}, "no-state"},
		{"status", Item{State: "a/b\\c"}, "a-b-c"},
		{"status", Item{State: "..hidden"}, "hidden"},
		{"status", Item{State: ".."}, "no-state"},
		{"status", Item{State: "x\x00y"}, "xy"},
		{"status", Item{State: "two\nlines"}, "two-lines"},
		{"priority", Item{Priority: "urgent"}, "urgent"},
		{"priority", Item{Priority: "High"}, "high"},
		{"priority", Item{}, "none"},
		{"due-date", Item{TargetDate: "2026-12-05"}, "2026-12-05"},
		{"due-date", Item{}, "no-due-date"},
	}
	for _, c := range cases {
		got, err := Dir(c.layout, &c.it)
		if err != nil {
			t.Errorf("Dir(%s, %+v): %v", c.layout, c.it, err)
			continue
		}
		if got != c.want {
			t.Errorf("Dir(%s, %+v) = %q, want %q", c.layout, c.it, got, c.want)
		}
	}
}

func TestDirNeverEscapes(t *testing.T) {
	for _, state := range []string{"../../etc", "/abs", "a/../b", "..", ".", "\\..\\x", "...", "x/", ""} {
		got, err := Dir("status", &Item{State: state})
		if err != nil {
			t.Fatal(err)
		}
		if got == "" || strings.ContainsAny(got, "/\\") || strings.HasPrefix(got, ".") {
			t.Errorf("state %q gave unsafe directory %q", state, got)
		}
	}
}

func TestDirUnknownLayout(t *testing.T) {
	_, err := Dir("by-colour", &Item{})
	if err == nil || !strings.Contains(err.Error(), "by-colour") {
		t.Errorf("err = %v", err)
	}
}

func TestValidLayout(t *testing.T) {
	for _, l := range Layouts {
		if !ValidLayout(l) {
			t.Errorf("%q should be valid", l)
		}
	}
	for _, l := range []string{"", "Status", "flat", " status"} {
		if ValidLayout(l) {
			t.Errorf("%q should be invalid", l)
		}
	}
}
