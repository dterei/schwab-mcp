package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// get_income's cases: empty is a store that holds no account, whose figures
// are null, never 0; full is fifteen months of the shared store, which holds
// ...135 as far as 2024 and ...398 in 2025, with a dividend that waits, and
// a trade after the last day, whose fee does not count.
var incomeCases = []toolCase{
	{
		tool: "get_income", name: "empty", opts: []envOption{withValuesStore(emptyValues)}, args: `{}`,
		check: func(t *testing.T, e *env, r result) {
			total, _ := r.value["total"].(map[string]any)
			if net, ok := total["net"]; !ok || net != nil || !slices.Equal(r.warnings(), []string{"values_missing"}) {
				t.Errorf("an empty store: %s", r.text)
			}
			if r := e.call("get_income", `{"from":"2025-02-30"}`); r.code() != "bad_argument" {
				t.Errorf("a day that is none: %s", r.text)
			}
		},
	},
	{tool: "get_income", name: "full", args: `{"from":"2024-04-01","to":"2025-06-30"}`},
}

// The leak world's calls: of every account, of one by its whole number, and
// with a number for a day.
var incomeLeakCalls = []leakCall{
	{"get_income", `{"from":"2023-01-01"}`},
	{"get_income", `{"accounts":["29470135"],"from":"2023-01-01"}`},
	{"get_income", `{"from":"29470135"}`},
}

// Over the cap the symbols with the smallest net go, and the rest stays
// whole: the total still counts them, and every month is there.
var incomeSizeCases = []sizeCase{{
	name: "get_income", opts: []envOption{withOptions(func(o *Options) { o.PageBytes, o.MaxBytes = 6800, 6920 })},
	run: func(t *testing.T, e *env) {
		r := e.call("get_income", `{"from":"2024-01-01","to":"2025-12-31"}`)
		symbols := listOf(r.value, "symbols")
		total, _ := r.value["total"].(map[string]any)
		if len(symbols) != 1 || symbols[0].(map[string]any)["symbol"] != "AAPL" || total["net"] != 102.18 || len(listOf(r.value, "months")) != 24 ||
			!slices.Contains(r.warnings(), "list_cut") || !strings.Contains(r.text, "have the smallest net, or one that is not known; every other figure") {
			t.Errorf("%d bytes: %s", len(r.text), r.text)
		}
	},
}}

var _ = addToolCases(incomeCases...) && addLeaks(nil, incomeLeakCalls...) && addSizeCases(incomeSizeCases...)

// An import that adds an account while a call reads the store is
// store_busy, as TestPerformanceStoreGrows checks of get_performance.
func TestIncomeStoreGrows(t *testing.T) {
	t.Parallel()
	storeGrows(t, "get_income")
}

// The figures of a store that a newer schwabtx derived are given with a
// warning, since its rules may be others. A ref that is a digest of its
// row's bytes, account number and all, stays on the server.
func TestIncomeNewerRules(t *testing.T) {
	t.Parallel()
	path := storeCopy(t)
	db := rawStore(t, path)
	exec(t, db, "UPDATE store SET derived_with = 2")
	exec(t, db, "UPDATE entry SET ref = 'T~20250305T150000.c023c07bca8e' WHERE ref = 'C2cdf9679.4'") // which waits
	if r := newEnv(t, withStore(path)).call("get_income", `{"from":"2025-01-01"}`); r.isError || !slices.Contains(r.warnings(), "store_newer_rules") ||
		strings.Contains(r.text, "c023c07bca8e") || !strings.Contains(r.text, "(T~20250305T150000.") {
		t.Errorf("a store of newer rules: %.300s", r.text)
	}
}

// A call whose time runs out as it reads the store says that the local
// history, not Schwab, took it.
func TestIncomeTimedOut(t *testing.T) {
	t.Parallel()
	var end func()
	e := newEnv(t, withOptions(func(o *Options) { o.onValueStep = func(string) { end() } }))
	var te *toolErr
	read := false
	// A call that does not get to its read in time, on a slow machine, is
	// made again with twice the time.
	for budget := 200 * time.Millisecond; !read && budget < time.Minute; budget *= 2 {
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		end = func() {
			read = true
			<-ctx.Done()
			cancel() // returns once the call's context, made of ctx, has ended too
		}
		_, te = e.srv.runners["get_income"](ctx, json.RawMessage(`{}`))
		cancel()
	}
	if te == nil || te.code != codeTimedOut || !strings.HasPrefix(string(te.msg), "Working out these days' values from the local history took longer") {
		t.Errorf("a call whose read outlasts its time answers %v", te)
	}
}
