package item

import (
	"fmt"
	"slices"
	"strings"
)

// Layouts are the supported values of "layout:" in config.yml.
var Layouts = []string{"status", "priority", "due-date"}

// Dir is the directory an item belongs in: a function of its contents only.
func Dir(layout string, it *Item) (string, error) {
	switch layout {
	case "status":
		return dirName(it.State, "no-state"), nil
	case "priority":
		return dirName(it.Priority, "none"), nil
	case "due-date":
		return dirName(it.TargetDate, "no-due-date"), nil
	}
	return "", fmt.Errorf("unknown layout %q (want one of %s)", layout, strings.Join(Layouts, ", "))
}

// ValidLayout reports whether layout is supported.
func ValidLayout(layout string) bool { return slices.Contains(Layouts, layout) }

func dirName(v, unset string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.NewReplacer(" ", "-", "/", "-", "\\", "-", "\n", "-", "\x00", "").Replace(v)
	v = strings.TrimLeft(v, ".") // never hidden, never ".."
	if v == "" {
		return unset
	}
	return v
}
