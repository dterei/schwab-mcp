package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// reportLines returns what a report's -json printed as lines, null as - and a
// field left out as ?: the days; the table's lines, of these figures, with one
// space between their cells, an account's after its id and number; and each
// warning's.
func reportLines(t *testing.T, js string, figures ...string) []string {
	t.Helper()
	line := func(v any, keys ...string) string {
		var words []string
		for _, k := range keys {
			word := "?"
			if x, ok := v.(map[string]any)[k]; ok && x == nil {
				word = "-"
			} else if ok {
				word = fmt.Sprint(x)
			}
			words = append(words, word)
		}
		return strings.Join(words, " ")
	}
	r := decodeJSON(t, js).(map[string]any)
	lines := []string{line(r, "from", "to")}
	for _, list := range [][]string{{"accounts", "account_id", "account", "label"}, {"months", "month"}, {"terms", "term"}, {"symbols", "symbol"}} {
		rows, ok := r[list[0]]
		if !ok {
			continue
		}
		for _, x := range rows.([]any) { // [] when empty, not null
			lines = append(lines, line(x, slices.Concat(list[1:], figures)...))
		}
	}
	lines = append(lines, "total "+line(r["total"], figures...))
	for _, x := range r["warnings"].([]any) {
		lines = append(lines, line(x, "account_id", "code", "from", "to", "refs", "text"))
	}
	return lines
}
