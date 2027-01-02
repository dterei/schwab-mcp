package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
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

// agreesWithMCP checks, over the store that fill makes with files in dir,
// that the MCP server's tool gives the days, the figures and the warnings of
// command -json, but for how the server names accounts and codes. codes has
// the server's code of each of the command's, and each must come.
func agreesWithMCP(t *testing.T, command, tool string, codes map[any]any, fill func(dir string)) {
	t.Helper()
	f, tokenFile := setup(t)
	f.addAccount("29470135", 1000, 0, testNow, time.Hour)
	f.addAccount("61803398", 2000, 0, testNow, time.Hour)
	doLogin(t)
	store := newStoreFile(t)
	fill(t.TempDir())
	js, _ := mustRun(t, command, "-json")
	want, got := decodeJSON(t, js).(map[string]any), callTool(t, mcpClient(t, f, tokenFile, store), tool, nil)

	labels := map[any]any{}
	for _, x := range want["accounts"].([]any) {
		a := x.(map[string]any)
		labels[a["account_id"]] = a["label"]
		a["store_ref"] = "A" + text(a["account_id"])
		delete(a, "account_id")
		delete(a, "label")
	}
	for _, x := range got["accounts"].([]any) {
		delete(x.(map[string]any), "account_hash")
		delete(x.(map[string]any), "nickname")
	}
	warnings, came := want["warnings"].([]any), map[any]bool{}
	for i, x := range warnings {
		w := x.(map[string]any)
		came[w["code"]] = true
		warnings[i] = map[string]any{"code": codes[w["code"]], "message": text(labels[w["account_id"]]) + ": " + text(w["text"])}
	}
	if len(came) != len(codes) {
		t.Errorf("%s -json warns of %v, want a warning of each code of %v", command, came, codes)
	}
	for k := range want {
		if !reflect.DeepEqual(got[k], want[k]) {
			t.Errorf("%s:\n%s gives %v\n%s -json gives %v", k, tool, got[k], command, want[k])
		}
	}
}
