package mcpserver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dterei/schwab-mcp/internal/history"
)

// lotsStore holds two exports of ...135's lots. One is schwabfile's of 2026,
// which writes a wash sale's own gain either way, and has an option, two
// lots without a cost and one whose own gain is another than its columns
// give; the other has 20 of 2025, each a gain of 50.00 on a symbol of its
// own.
var lotsStore = sync.OnceValues(func() (string, error) {
	return makeValuesStore("lots", func(ctx context.Context, s *history.Store) error {
		b, err := os.ReadFile(filepath.Join("..", "history", "schwabfile", "testdata", "realized-2026.csv"))
		if err != nil {
			return err
		}
		lots := strings.Replace(string(b), "XXXX-1234", "XXXX-0135", 1)
		lines := strings.SplitAfter(strings.ReplaceAll(lots, "2026", "2025"), "\n")
		many := lines[:2:2]
		for n := range 20 {
			many = append(many, strings.ReplaceAll(lines[3], "ABCD", fmt.Sprintf("S%02d", n)))
		}
		_, err = s.Import(ctx, []history.FileInput{
			{Name: "lots-2026.csv", Content: []byte(lots)},
			{Name: "lots-2025.csv", Content: []byte(strings.Join(many, ""))},
		}, history.ImportOptions{Account: individual})
		return err
	})
})

// get_realized_gains' cases: empty is a store that holds no account, whose
// sums are null, never 0; full is the year to yesterday of lotsStore, whose
// export ends in July.
var gainsCases = []toolCase{
	{tool: "get_realized_gains", name: "empty", opts: []envOption{withValuesStore(emptyValues)}, args: `{}`},
	{tool: "get_realized_gains", name: "full", opts: []envOption{withValuesStore(lotsStore)}, args: `{"accounts":["135"]}`},
}

// The leak world's calls: of every account, and with a number for a day.
var gainsLeakCalls = []leakCall{
	{"get_realized_gains", `{"from":"2023-01-01"}`},
	{"get_realized_gains", `{"to":"29470135"}`},
}

// Over the cap the symbols with the smallest gain or loss go, and the rest
// stays whole: the total still counts them.
var gainsSizeCases = []sizeCase{{
	name: "get_realized_gains",
	opts: []envOption{withValuesStore(lotsStore), withOptions(func(o *Options) { o.PageBytes, o.MaxBytes = 3800, 3920 })},
	run: func(t *testing.T, e *env) {
		r := e.call("get_realized_gains", `{"from":"2025-01-01","to":"2026-07-05"}`)
		symbols := listOf(r.value, "symbols")
		total, _ := r.value["total"].(map[string]any)
		if len(symbols) != 12 || symbols[0].(map[string]any)["symbol"] != "XYZ" || total["gain"] != 941.34 || len(listOf(r.value, "terms")) != 2 ||
			!slices.Contains(r.warnings(), "list_cut") || !strings.Contains(r.text, "have the smallest gain or loss, or one that is not known") {
			t.Errorf("%d bytes: %s", len(r.text), r.text)
		}
	},
}}

var _ = addToolCases(gainsCases...) && addLeaks(nil, gainsLeakCalls...) && addSizeCases(gainsSizeCases...)

// An import that adds an account while a call reads the store is
// store_busy, as TestPerformanceStoreGrows checks of get_performance.
func TestRealizedGainsStoreGrows(t *testing.T) {
	t.Parallel()
	storeGrows(t, "get_realized_gains")
}
