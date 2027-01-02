package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/perf"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// get_performance's cases (design G28), over get_value_history's stores:
// empty is a store that holds no account; full is every account of the
// full store, whose ...783 has a value on no day, so that the total has
// none, by the series' own ends, every row refused; one_account is ...135
// alone, from the first to the last day on which it has a value, both
// rates, as docs/store.md shows them; no_days ends on the first day that
// ...135's holdings reach, of ...135 asked, whose texts name its store
// ref; not_ended asks for a day that has not ended; not_found names an
// account that the store does not hold; benchmark is ...135 alone beside
// SPY on the bench store, whose period figure is the close of 2026-11-10
// over that of 2026-10-26, less 1, of the closes that the store recorded.
var perfCases = []toolCase{
	{
		tool: "get_performance", name: "empty", opts: []envOption{withValuesStore(emptyValues)}, args: `{}`,
		check: func(t *testing.T, _ *env, r result) {
			if r.isError || r.value["total"] != nil || len(listOf(r.value, "accounts")) != 0 || !slices.Contains(r.warnings(), "values_missing") {
				t.Errorf("an empty store: %.300s", r.text)
			}
		},
	},
	{
		tool: "get_performance", name: "full", opts: []envOption{withValuesStore(fullValues)}, args: `{}`,
		check: func(t *testing.T, _ *env, r result) {
			if r.value["from_is"] != perf.FirstReached || r.value["to_is"] != perf.LastEnded {
				t.Errorf("from_is %v and to_is %v, want first_reached and last_ended", r.value["from_is"], r.value["to_is"])
			}
			for _, row := range perfRows(r.value) {
				if tw, _ := row["time_weighted"].(map[string]any); len(listOf(row, "refused")) == 0 || whyCode(tw["none"]) != perf.Refused {
					t.Errorf("a row of the full store is not refused: %v", row)
				}
			}
			for _, code := range []string{"prices_missing", "prices_provisional", "history_not_established", "flows_unvalued", "flows_unknown"} {
				if slices.Contains(r.warnings(), code) {
					t.Errorf("get_performance warns %s: %v", code, r.warnings())
				}
			}
		},
	},
	{
		tool: "get_performance", name: "one_account", opts: []envOption{withValuesStore(fullValues)}, args: `{"accounts":["135"]}`,
		check: func(t *testing.T, _ *env, r result) {
			if r.value["from"] != "2026-10-26" || r.value["to"] != "2026-11-10" || r.value["from_is"] != perf.FirstValued ||
				r.value["to_is"] != perf.LastValued {
				t.Errorf("the period of ...135: %v to %v, %v and %v", r.value["from"], r.value["to"], r.value["from_is"], r.value["to_is"])
			}
			doc := perfDocReturns(t)
			for _, row := range perfRows(r.value) {
				for _, key := range []string{"time_weighted", "money_weighted"} {
					if !reflect.DeepEqual(row[key], doc[key]) {
						t.Errorf("%v's %s is\n%v\nwhere docs/store.md's perf -json shows\n%v", row["store_ref"], key, row[key], doc[key])
					}
				}
			}
		},
	},
	{
		tool: "get_performance", name: "no_days", opts: []envOption{withValuesStore(fullValues)}, args: `{"accounts":["135"],"to":"2026-10-26"}`,
		check: func(t *testing.T, _ *env, r result) {
			want := "no snapshot's holdings reach a day before 2026-10-26, so the series is that day alone, and a return runs from " +
				"the end of one day to the end of a later one; schwabtx values -account A1 -from 2026-10-25 -to 2026-10-26 -gaps " +
				"says what keeps the day before without a value"
			for _, row := range perfRows(r.value) {
				for _, key := range []string{"time_weighted", "money_weighted"} {
					m, _ := row[key].(map[string]any)
					if whyCode(m["none"]) != perf.NoDays || whyText(m["none"]) != want {
						t.Errorf("%v's %s: %v, want no_days: %s", row["store_ref"], key, m["none"], want)
					}
				}
			}
		},
	},
	{
		tool: "get_performance", name: "not_ended", opts: []envOption{withValuesStore(fullValues)}, args: `{"to":"2026-11-14"}`,
		check: func(t *testing.T, _ *env, r result) {
			if want := "[bad_argument] to 2026-11-14 has not ended yet: the last day that has is 2026-11-13, and an end that is " +
				"given is never moved; leave to out for the last day on which the total has a value, or else the last day that has " +
				"ended."; r.text != want {
				t.Errorf("a to that has not ended: %s\nwant %s", r.text, want)
			}
		},
	},
	{
		tool: "get_performance", name: "not_found", opts: []envOption{withValuesStore(fullValues)}, args: `{"accounts":["999"]}`,
		check: func(t *testing.T, _ *env, r result) {
			if r.code() != "account_not_found" || !strings.Contains(r.text, "(store_ref A1)") {
				t.Errorf("an account the store does not hold: %s", r.text)
			}
		},
	},
	{
		tool: "get_performance", name: "benchmark", opts: []envOption{withValuesStore(benchValues)}, args: `{"accounts":["135"],"benchmark":"SPY"}`,
		check: func(t *testing.T, _ *env, r result) {
			b, _ := numbered(t, r.raw)["benchmark"].(map[string]any)
			want, _ := perf.Pct(benchCloses[len(benchCloses)-1]/benchCloses[0] - 1)
			start, _ := b["start"].(map[string]any)
			end, _ := b["end"].(map[string]any)
			pr, _ := b["price_return"].(map[string]any)
			if b["symbol"] != "SPY" || b["read"] != "P4" || start["session"] != "2026-10-26" || start["close"] != json.Number("677.25") ||
				end["session"] != "2026-11-10" || end["close"] != json.Number("691.60") || pr["cumulative_pct"] != json.Number(want) {
				t.Errorf("SPY over 2026-10-26 to 2026-11-10 is %v, want %s%% from 677.25 to 691.60, read P4", b, want)
			}
			if notes := listOf(b, "end_notes"); len(notes) != 1 || notes[0].(map[string]any)["code"] != "close_provisional" ||
				len(listOf(b, "start_notes")) != 0 {
				t.Errorf("SPY's closes rest on %v and %v, want close_provisional of the end's alone", b["start_notes"], b["end_notes"])
			}
		},
	},
}

// benchValues is the bench store: a copy of the full store, and then a
// read of SPY's closes of the same sessions, benchCloses, P4, which no
// account holds, answered at 05:30 in New York on 2026-11-11, before
// Schwab settles the candle of 2026-11-10, so that its close is
// provisional.
var benchValues = sync.OnceValues(func() (string, error) {
	full, err := fullValues()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	path := filepath.Join(testDir, "values-bench", "history.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", err
	}
	ctx := context.Background()
	s, err := history.Open(ctx, history.Options{Path: path, Now: func() time.Time { return testNow }})
	if err != nil {
		return "", err
	}
	if err := recordCloses(ctx, s, "SPY", benchCloses, time.Date(2026, time.November, 11, 10, 30, 0, 0, time.UTC)); err != nil {
		s.Close()
		return "", err
	}
	return path, s.Close()
})

// benchCloses are SPY's closes of each session from 2026-10-26 to
// 2026-11-10 in the bench store.
var benchCloses = []float64{677.25, 680.10, 675.40, 682.95, 684.30, 686.00, 683.15, 688.40, 690.05, 689.20, 693.75, 691.60}

// perfRows returns the rows of an answer, the accounts' and the total's.
func perfRows(v map[string]any) []map[string]any {
	var rows []map[string]any
	for _, x := range listOf(v, "accounts") {
		row, _ := x.(map[string]any)
		rows = append(rows, row)
	}
	if total, ok := v["total"].(map[string]any); ok {
		rows = append(rows, total)
	}
	return rows
}

// whyCode and whyText return a none's code and text, "" for null.
func whyCode(v any) string { m, _ := v.(map[string]any); s, _ := m["code"].(string); return s }
func whyText(v any) string { m, _ := v.(map[string]any); s, _ := m["text"].(string); return s }

// perfDocReturns returns the two returns that docs/store.md's "perf -json"
// shows of ...135 alone.
func perfDocReturns(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "store.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, doc, _ := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "### `perf -json`")
	_, block, _ := strings.Cut(doc, "```json\n")
	block, _, _ = strings.Cut(block, "```")
	var v map[string]any
	if err := json.Unmarshal([]byte("{"+block+"}"), &v); err != nil {
		t.Fatalf("docs/store.md's first perf -json block: %v", err)
	}
	return v
}

// get_performance's leak calls (design G23): an account named by its whole
// number, over asked days; two accounts by their masked number and their
// last digits, over an asked day; every account; an account that the
// store does not hold, whose error lists those it holds; a whole number as
// the benchmark, refused without being quoted; and an account named by its
// whole number beside SPY, which the shared store never read. The calls
// over the first day that ...135's holdings reach, and beside VTI's real
// closes, are plantPerformance's, over the full store: ...135 has no value
// on its first day in the shared store, which holds no closes, and the
// refusal comes before no_days.
var perfLeakCalls = []leakCall{
	{"get_performance", `{"accounts":["29470135"],"from":"2025-12-01","to":"2026-01-31"}`},
	{"get_performance", `{"accounts":["...398","783"],"from":"2026-11-05","to":"2026-11-05"}`},
	{"get_performance", `{}`},
	{"get_performance", `{"accounts":["99887766"]}`},
	{"get_performance", `{"benchmark":"29470135"}`},
	{"get_performance", `{"accounts":["29470135"],"benchmark":"spy"}`},
}

// get_performance's size cases: every account of the many store, 26
// refused, which pass the cap together and are cut, with list_cut and the
// tool's hint; the period is whole and the total is there, each list cut,
// the accounts or a row's, is the start of what perf.Of gives, and an
// account cut is answered when it is asked alone. And the same beside SPY,
// which the many store never read: the benchmark over the period is whole,
// and each row shown, the total's too, has its own, as perf.Of gives it.
var perfSizeCases = []sizeCase{{
	name: "get_performance of 26 accounts", opts: []envOption{withValuesStore(manyValues)},
	run: func(t *testing.T, e *env) {
		e.plant(manyNumbers...)
		path, err := manyValues()
		if err != nil {
			t.Fatal(err)
		}
		rep, _, _ := perfOf(t, path, nil, "", "", "")
		r := e.call("get_performance", `{}`)
		if r.isError || !slices.Contains(r.warnings(), "list_cut") || r.value["total"] == nil ||
			r.value["from"] != string(rep.Period.From) || r.value["to"] != string(rep.Period.To) {
			t.Fatalf("26 accounts: %.300s", r.text)
		}
		hint := " Fewer accounts shows more of each; the total is of every account asked, and the user's schwabtx perf -json gives every list whole."
		for _, x := range listOf(r.value, "warnings") {
			if w, _ := x.(map[string]any); w["code"] == "list_cut" && !strings.HasSuffix(fmt.Sprint(w["message"]), hint) {
				t.Errorf("list_cut says %q, want it to end %q", w["message"], hint)
			}
		}
		codes := func(in valuation.ReturnsInput) []string {
			var out []string
			for _, x := range in.Refused {
				out = append(out, x.Code)
			}
			return out
		}
		var refs []string
		for _, x := range rep.Accounts {
			refs = append(refs, fmt.Sprintf("A%d", x.AccountID))
		}
		for _, x := range listOf(r.value, "cut") {
			cl, _ := x.(map[string]any)
			path := fmt.Sprint(cl["path"])
			got, ok := listAt(r.value, path)
			if !ok || float64(len(got)) != cl["shown"] {
				t.Errorf("cut names %s, %v shown, which the answer does not hold as such", path, cl["shown"])
				continue
			}
			var all []string
			key := "code"
			switch {
			case path == "accounts":
				all, key = refs, "store_ref"
			case path == "total.refused":
				all = codes(rep.Total.In)
			case strings.HasPrefix(path, "accounts.") && strings.HasSuffix(path, ".refused"):
				i, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(path, "accounts."), ".refused"))
				all = codes(rep.Accounts[i].In)
			default:
				t.Errorf("cut names %s, which no row of the many store holds", path)
				continue
			}
			var shown []string
			for _, y := range got {
				shown = append(shown, fmt.Sprint(y.(map[string]any)[key]))
			}
			if cl["total"] != float64(len(all)) || !slices.Equal(shown, all[:len(shown)]) {
				t.Errorf("%s shows %v of %v, want the start of %v", path, shown, cl["total"], all)
			}
		}
		last := refs[len(refs)-1]
		if again := e.call("get_performance", map[string]any{"accounts": []string{last}}); again.isError ||
			len(listOf(again.value, "accounts")) != 1 || listOf(again.value, "accounts")[0].(map[string]any)["store_ref"] != last {
			t.Errorf("%s alone: %.300s", last, again.text)
		}
	},
}, {
	name: "get_performance of 26 accounts beside a benchmark", opts: []envOption{withValuesStore(manyValues)},
	run: func(t *testing.T, e *env) {
		e.plant(manyNumbers...)
		path, err := manyValues()
		if err != nil {
			t.Fatal(err)
		}
		rep, _, _ := perfOf(t, path, nil, "", "", "SPY")
		r := e.call("get_performance", `{"benchmark":"spy"}`)
		m, num := testMasker(""), numbered(t, r.raw)
		total, _ := num["total"].(map[string]any)
		if r.isError || !slices.Contains(r.warnings(), "list_cut") || total == nil {
			t.Fatalf("26 accounts beside SPY: %.300s", r.text)
		}
		samePerfBenchmark(t, num["benchmark"], rep.Benchmark, m)
		for k, x := range listOf(num, "accounts") {
			a, _ := x.(map[string]any)
			sameRowBenchmark(t, fmt.Sprint(a["store_ref"]), a["benchmark"], rep.Accounts[k].Benchmark, m)
		}
		sameRowBenchmark(t, "the total", total["benchmark"], rep.Total.Benchmark, m)
	},
}}

// The performance tool's cases of the shared tests, added once the core's
// package-level vars have added theirs, as the value tool's are.
func init() {
	toolCases = append(toolCases, perfCases...)
	leakPlantings = append(leakPlantings, plantPerformance)
	leakCalls = append(leakCalls, perfLeakCalls...)
	sizeCases = append(sizeCases, perfSizeCases...)
}

// plantPerformance adds to TestNoAccountNumberLeaks' world the check that
// get_performance's calls answered, and a world beside it over the full
// store, whose call over the first day that ...135's holdings reach, the
// account named by its whole number, answers no_days of ...135 and of the
// total, each text naming it -account A1; and whose call of that account
// beside VTI over the days of its closes answers a figure over the period.
func plantPerformance(_ *testing.T, w *leakWorld) {
	w.checks = append(w.checks, perfCallsAnswered)
	w.sides = append(w.sides, leakSide{
		name: "get_performance of the first day that ...135 reaches",
		opts: func(string) []envOption { return []envOption{withValuesStore(fullValues)} },
		run: func(t *testing.T, e *env) []result {
			r := e.call("get_performance", `{"accounts":["29470135"],"to":"2026-10-26"}`)
			rows := perfRows(r.value)
			if len(rows) != 2 {
				t.Errorf("...135 alone, to 2026-10-26: %.300s", r.text)
			}
			for _, row := range rows {
				tw, _ := row["time_weighted"].(map[string]any)
				if whyCode(tw["none"]) != perf.NoDays || !strings.Contains(whyText(tw["none"]), "-account A1 ") {
					t.Errorf("%v: %v, want no_days naming -account A1", row["store_ref"], tw["none"])
				}
			}
			vti := e.call("get_performance", `{"accounts":["29470135"],"benchmark":"vti","from":"2026-10-26","to":"2026-11-10"}`)
			b, _ := vti.value["benchmark"].(map[string]any)
			if pr, _ := b["price_return"].(map[string]any); b["symbol"] != "VTI" || pr["cumulative_pct"] == nil {
				t.Errorf("...135 beside VTI: %.300s", vti.text)
			}
			return []result{r, vti}
		},
	})
}

// perfCallsAnswered fails unless get_performance's leak calls answered as
// they must for the scan to have read their rows and texts: the first,
// of ...135 over its asked days; that of ...398 and ...783 over an asked
// day; that of every account, naming the three; that of an account the
// store does not hold, whose error lists the store's by store ref; that of
// a whole number as the benchmark, refused in the words that quote none;
// and that of ...135 beside SPY, which the store never read, over its
// days. A call that answered timed_out, internal or bad_argument instead
// would leave the scan nothing of the tool's to read.
func perfCallsAnswered(t *testing.T, e *env) {
	answers := perfAnswers(e)
	for what, want := range map[string][]string{
		"of ...135 from 2025-12-01 to 2026-01-31": {`"return_rules"`, `"from":"2025-12-01"`, `"to":"2026-01-31"`, `"account":"...135"`, `"store_ref":"A1"`},
		"of ...398 and ...783 on 2026-11-05":      {`"return_rules"`, `"from":"2026-11-05"`, `"to":"2026-11-05"`, `"account":"...398"`, `"account":"...783"`},
		"of every account":                        {`"return_rules"`, `"account":"...135"`, `"account":"...398"`, `"account":"...783"`},
		"account_not_found":                       {"[account_not_found]", "(store_ref A1)", "...766"},
		"the benchmark refused":                   {`"text":"[bad_argument] benchmark takes one ticker, such as SPY, or an index with its $, such as $SPX."`},
		"of ...135 beside SPY":                    {`"benchmark":{"symbol":"SPY","read":null`, `"from":"2026-01-05"`, `"to":"2026-11-13"`, `"account":"...135"`},
	} {
		if !slices.ContainsFunc(answers, func(line string) bool {
			return !slices.ContainsFunc(want, func(s string) bool { return !strings.Contains(line, s) })
		}) {
			t.Errorf("no answer of get_performance's leak calls is %s", what)
		}
	}
}

// perfAnswers returns the messages that answered e's calls of
// get_performance, as the wire carried them. The wire may record an
// answer before the call it answers, which is logged once it is sent.
func perfAnswers(e *env) []string {
	type message struct {
		way, body string
		ID        json.RawMessage `json:"id"`
		Method    string          `json:"method"`
		Params    struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	var messages []message
	var calls []string
	for _, line := range e.wire.lines() {
		var m message
		m.way, m.body, _ = strings.Cut(line, ": ")
		if json.Unmarshal([]byte(m.body), &m) != nil || m.ID == nil {
			continue
		}
		messages = append(messages, m)
		if m.way == "write" && m.Method == "tools/call" && m.Params.Name == "get_performance" {
			calls = append(calls, string(m.ID))
		}
	}
	var out []string
	for _, m := range messages {
		if m.way == "read" && m.Method == "" && slices.Contains(calls, string(m.ID)) {
			out = append(out, m.body)
		}
	}
	return out
}

// perfOf returns the report of the store at path, of the accounts of refs,
// every account when there are none, over the period that from and to ask
// for, beside benchmark, "" for none, as schwabtx perf works it out: one
// read of the store, valuation.ComputeContext as of the tests' clock,
// perf.PeriodOf, narrowed when refs names accounts, and perf.Of when the
// series has an account; with the series, and the accounts' numbers as
// Schwab masks them, by id.
func perfOf(t *testing.T, path string, refs []string, from, to nytime.Date, benchmark string) (perf.Report, *valuation.Series, map[int64]string) {
	t.Helper()
	r, err := history.OpenReader(t.Context(), history.ReaderOptions{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	in, err := r.ValuationInput(t.Context(), history.ValuationQuery{Accounts: refs, Benchmark: benchmark})
	if err != nil {
		t.Fatal(err)
	}
	s, err := valuation.ComputeContext(t.Context(), in, valuation.Options{From: from, To: to, Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	rep := perf.Report{Period: perf.PeriodOf(s, perf.Ask{From: from, To: to, Narrowed: len(refs) > 0})}
	if len(s.Accounts) > 0 {
		if rep, err = perf.Of(t.Context(), s, rep.Period); err != nil {
			t.Fatal(err)
		}
	}
	masked := map[int64]string{}
	for _, a := range in.Accounts {
		masked[a.ID] = a.Masked
	}
	return rep, s, masked
}

// A perfCase is a call of get_performance over a store, and the store refs,
// days and benchmark that schwabtx perf is asked for to give the same.
type perfCase struct {
	name      string
	store     func() (string, error) // nil for the shared store
	args      string
	refs      []string
	from, to  nytime.Date
	benchmark string
}

// path returns the path of c's store.
func (c perfCase) path(t *testing.T) string {
	t.Helper()
	if c.store == nil {
		return sharedStore(t)
	}
	path, err := c.store()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// perfEqualityCases are TestPerformanceIsSchwabtxPerf's cases (design
// G29), on the full store unless named: every account, and ...135 alone,
// with each end given or left out; asked one-day periods, of ...135 alone
// and of every account, on a day that only ...135 has a value; periods of
// the first day that a snapshot's holdings reach, of every account left
// out and asked, and of ...135 alone and ...398 alone, whose no_days texts
// are the only ones that naming accounts changes; from the last day that
// has ended; ...398 and ...135, refused; the full_zero, shared and empty
// stores; on the bench store, ...135 beside SPY, which it read and no
// account holds, whose last close is provisional, beside VTI, which ...135
// holds, beside QQQ and $SPX, never read, the latter's texts quoting it in
// their command, beside SPY over an asked day, and beside SPY from a
// Saturday to a Sunday, whose closes are of the Friday before each; every
// account beside SPY over the days of its closes, ...398 and ...783
// refused, and over days past them, each refused; and the empty store
// beside SPY. The tool is given some benchmarks in lower or mixed case,
// one padded with spaces, and perf each in upper case.
var perfEqualityCases = []perfCase{
	{"all", fullValues, `{}`, nil, "", "", ""},
	{"one", fullValues, `{"accounts":["135"]}`, []string{"A1"}, "", "", ""},
	{"one_from", fullValues, `{"accounts":["135"],"from":"2026-10-29"}`, []string{"A1"}, "2026-10-29", "", ""},
	{"one_to", fullValues, `{"accounts":["135"],"to":"2026-11-06"}`, []string{"A1"}, "", "2026-11-06", ""},
	{"one_both", fullValues, `{"accounts":["135"],"from":"2026-10-29","to":"2026-11-06"}`, []string{"A1"}, "2026-10-29", "2026-11-06", ""},
	{"asked_day_one", fullValues, `{"accounts":["A1"],"from":"2026-11-03","to":"2026-11-03"}`, []string{"A1"}, "2026-11-03", "2026-11-03", ""},
	{"asked_day_all", fullValues, `{"from":"2026-11-05","to":"2026-11-05"}`, nil, "2026-11-05", "2026-11-05", ""},
	{"reached_all", fullValues, `{"to":"2026-10-26"}`, nil, "", "2026-10-26", ""},
	{"reached_one", fullValues, `{"accounts":["135"],"to":"2026-10-26"}`, []string{"A1"}, "", "2026-10-26", ""},
	{"reached_each", fullValues, `{"accounts":["A1","A2","A3"],"to":"2026-10-26"}`, []string{"A1", "A2", "A3"}, "", "2026-10-26", ""},
	{"reached_398", fullValues, `{"accounts":["A2"],"to":"2026-11-06"}`, []string{"A2"}, "", "2026-11-06", ""},
	{"last_ended", fullValues, `{"from":"2026-11-13"}`, nil, "2026-11-13", "", ""},
	{"two_refused", fullValues, `{"accounts":["398","A1"]}`, []string{"A1", "A2"}, "", "", ""},
	{"full_zero", fullZeroValues, `{}`, nil, "", "", ""},
	{"shared", nil, `{"from":"2025-01-01","to":"2026-02-28"}`, nil, "2025-01-01", "2026-02-28", ""},
	{"empty", emptyValues, `{}`, nil, "", "", ""},
	{"bench_spy", benchValues, `{"accounts":["135"],"benchmark":"spy"}`, []string{"A1"}, "", "", "SPY"},
	{"bench_vti", benchValues, `{"accounts":["135"],"benchmark":" Vti "}`, []string{"A1"}, "", "", "VTI"},
	{"bench_never", benchValues, `{"accounts":["135"],"benchmark":"QQQ"}`, []string{"A1"}, "", "", "QQQ"},
	{"bench_index", benchValues, `{"accounts":["135"],"benchmark":"$spx"}`, []string{"A1"}, "", "", "$SPX"},
	{"bench_day", benchValues, `{"accounts":["135"],"benchmark":"SPY","from":"2026-11-03","to":"2026-11-03"}`, []string{"A1"}, "2026-11-03", "2026-11-03", "SPY"},
	{"bench_weekend", benchValues, `{"accounts":["135"],"benchmark":"SPY","from":"2026-10-31","to":"2026-11-08"}`, []string{"A1"}, "2026-10-31", "2026-11-08", "SPY"},
	{"bench_refused", benchValues, `{"benchmark":"SPY","from":"2026-10-26","to":"2026-11-10"}`, nil, "2026-10-26", "2026-11-10", "SPY"},
	{"bench_past", benchValues, `{"benchmark":"SPY"}`, nil, "", "", "SPY"},
	{"bench_empty", emptyValues, `{"benchmark":"SPY"}`, nil, "", "", "SPY"},
}

// get_performance answers what schwabtx perf -json gives of the same store,
// arguments and clock (design G29): the rules of each, the period and the
// rules that chose its ends, the last day that has ended; each account,
// in the series' order, by its masked number and store ref; and each row,
// each account's and the total's, its summary as Series.Returns gives it,
// the codes and texts of its start and end notes, and each measure's rates
// as perf.Pct writes them, digit for digit, each null with its none's code
// and text, its days, the days it counts and is approximate over, the runs
// it bridges, and the rates that fit the cash, under perf -json's rules
// of null; and the benchmark beside each row and over the period, its
// closes and their notes, null when none is asked. A store that holds no
// account has no row, not even the total, and no benchmark. And each
// answer holds no 0 where it has no figure (perfNullNeverZero), some of
// them null rates and rows of unknown flows; and some benchmark figures
// have a number, some a provisional close at the period's end, and some
// ends a close of a session before their day.
func TestPerformanceIsSchwabtxPerf(t *testing.T) {
	t.Parallel()
	m := testMasker("")
	var nulls, unknown, figures, provisional, earlier atomic.Int64
	t.Run("cases", func(t *testing.T) {
		for _, c := range perfEqualityCases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				path := c.path(t)
				rep, s, masked := perfOf(t, path, c.refs, c.from, c.to, c.benchmark)
				r := newEnv(t, withStore(path)).call("get_performance", c.args)
				if r.isError {
					t.Fatal(r.text)
				}
				n, u := perfNullNeverZero(t, r.value)
				nulls.Add(int64(n))
				unknown.Add(int64(u))
				num := numbered(t, r.raw)
				p := rep.Period
				for key, want := range map[string]any{
					"rules": float64(s.Version), "return_rules": float64(perf.Version), "from": string(p.From), "to": string(p.To),
					"days": float64(p.Days), "from_is": p.FromIs, "to_is": p.ToIs, "last_ended": string(valuation.LastEnded(testNow)),
				} {
					if r.value[key] != want {
						t.Errorf("%s is %v, want %v", key, r.value[key], want)
					}
				}
				accounts, numAccounts := listOf(r.value, "accounts"), listOf(num, "accounts")
				if len(accounts) != len(rep.Accounts) {
					t.Fatalf("%d accounts, want %d", len(accounts), len(rep.Accounts))
				}
				for k, want := range rep.Accounts {
					a, _ := accounts[k].(map[string]any)
					ref := fmt.Sprintf("A%d", want.AccountID)
					if a["account"] != masked[want.AccountID] || a["store_ref"] != ref {
						t.Errorf("account %d is %v %v, want %s", k, a["account"], a["store_ref"], ref)
					}
					samePerfRow(t, ref, a, numAccounts[k].(map[string]any), want, m)
				}
				if len(s.Accounts) == 0 {
					if r.value["total"] != nil || r.value["benchmark"] != nil || !slices.Contains(r.warnings(), "values_missing") {
						t.Errorf("a store of no account: the total %v, the benchmark %v, the warnings %v", r.value["total"],
							r.value["benchmark"], r.warnings())
					}
					return
				}
				total, _ := r.value["total"].(map[string]any)
				numTotal, _ := num["total"].(map[string]any)
				samePerfRow(t, "the total", total, numTotal, rep.Total, m)
				samePerfBenchmark(t, num["benchmark"], rep.Benchmark, m)
				if b := rep.Benchmark; b != nil {
					for _, r := range append(slices.Clone(rep.Accounts), rep.Total) {
						if r.Benchmark.Price.Cumulative != nil {
							figures.Add(1)
						}
					}
					if b.Price.Cumulative != nil {
						figures.Add(1)
					}
					if b.End != nil && slices.ContainsFunc(b.End.Notes, func(x valuation.Reason) bool { return x.Code == "close_provisional" }) {
						provisional.Add(1)
					}
					for _, x := range []*valuation.BenchmarkClose{b.Start, b.End} {
						if x != nil && x.Price != nil && x.Session < x.Day {
							earlier.Add(1)
						}
					}
				}
			})
		}
	})
	if nulls.Load() == 0 || unknown.Load() == 0 || figures.Load() == 0 || provisional.Load() == 0 || earlier.Load() == 0 {
		t.Errorf("%d null rates, %d rows of unknown flows, %d benchmark figures, %d provisional ends and %d ends of an earlier session; "+
			"want some of each", nulls.Load(), unknown.Load(), figures.Load(), provisional.Load(), earlier.Load())
	}
}

// samePerfBenchmark checks got, the answer's benchmark decoded with its
// numbers as written, against want, perf's, whose texts m masks as the
// server does: null exactly when want is nil; else perf -json's keys
// alone, its symbol and read, each end's session and close as
// get_value_history writes a price, null when the end has none, each
// end's notes, and its price return.
func samePerfBenchmark(t *testing.T, got any, want *perf.Benchmark, m *masker) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Errorf("the benchmark is %v, want null", got)
		}
		return
	}
	g, _ := got.(map[string]any)
	if keys := slices.Sorted(maps.Keys(g)); !slices.Equal(keys, []string{"end", "end_notes", "price_return", "read", "start", "start_notes", "symbol"}) {
		t.Errorf("the benchmark has the keys %v", keys)
	}
	var read any
	if want.Read != "" {
		read = want.Read
	}
	if g["symbol"] != want.Symbol || g["read"] != read {
		t.Errorf("the benchmark is %v of %v, want %s of %q", g["symbol"], g["read"], want.Symbol, want.Read)
	}
	for _, end := range []struct {
		key string
		c   *valuation.BenchmarkClose
	}{{"start", want.Start}, {"end", want.End}} {
		var at any
		var notes []valuation.Reason
		if end.c != nil {
			notes = end.c.Notes
			if end.c.Price != nil {
				at = map[string]any{"session": string(end.c.Session), "close": json.Number(lookup.PriceOf(end.c.Price.PerUnit).String())}
			}
		}
		if !reflect.DeepEqual(g[end.key], at) {
			t.Errorf("the benchmark's %s is %v, want %v", end.key, g[end.key], at)
		}
		sameNotes(t, "the benchmark's "+end.key+"_notes", listOf(g, end.key+"_notes"), notes, m)
	}
	pr, _ := g["price_return"].(map[string]any)
	samePriceReturn(t, "the benchmark", pr, want.Price, m)
}

// sameRowBenchmark checks got, a row's benchmark decoded with its numbers
// as written, against want, perf's: null exactly when want is nil; else
// its price return and its notes, and no other key.
func sameRowBenchmark(t *testing.T, what string, got any, want *perf.RowBenchmark, m *masker) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Errorf("%s's benchmark is %v, want null", what, got)
		}
		return
	}
	g, _ := got.(map[string]any)
	if keys := slices.Sorted(maps.Keys(g)); !slices.Equal(keys, []string{"notes", "price_return"}) {
		t.Errorf("%s's benchmark has the keys %v", what, keys)
	}
	pr, _ := g["price_return"].(map[string]any)
	samePriceReturn(t, what+"'s benchmark", pr, want.Price, m)
	sameNotes(t, what+"'s benchmark's notes", listOf(g, "notes"), want.Notes, m)
}

// samePriceReturn checks got, a benchmark's price_return, against want:
// its four keys alone, as samePerfMeasure checks a measure's.
func samePriceReturn(t *testing.T, what string, got map[string]any, want perf.BenchmarkReturn, m *masker) {
	t.Helper()
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{"annual_none", "annual_pct", "cumulative_pct", "none"}) {
		t.Errorf("%s's price_return has the keys %v", what, keys)
	}
	samePerfMeasure(t, what+"'s price_return", got, want.Cumulative, want.Annual, want.None, want.AnnualNone, m)
}

// sameNotes checks got, a list of notes, against want, each code,
// instrument, ref and text as the server writes them.
func sameNotes(t *testing.T, what string, got []any, want []valuation.Reason, m *masker) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s are %v, want %d", what, got, len(want))
		return
	}
	for i, x := range got {
		n, _ := x.(map[string]any)
		ids, refs := []any{}, []any{}
		for _, id := range want[i].IDs {
			ids = append(ids, id)
		}
		for _, r := range want[i].Refs {
			refs = append(refs, string(m.ref(r)))
		}
		if n["code"] != want[i].Code || !reflect.DeepEqual(n["instruments"], ids) || !reflect.DeepEqual(n["refs"], refs) ||
			n["text"] != string(m.stored(want[i].Text)) {
			t.Errorf("%s' %d is %v, want %+v", what, i, n, want[i])
		}
	}
}

// numbered returns raw, an answer, decoded with its numbers as written.
func numbered(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v map[string]any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// samePerfRow checks got, a row of an answer, and num, the same decoded
// with its numbers as written, against want, perf's row, whose texts m
// masks as the server does.
func samePerfRow(t *testing.T, what string, got, num map[string]any, want perf.Result, m *masker) {
	t.Helper()
	sameReturn(t, what, got, want.In)
	for key, notes := range map[string][]valuation.Reason{"start_notes": want.StartNotes, "end_notes": want.EndNotes} {
		list := listOf(got, key)
		if len(list) != len(notes) {
			t.Errorf("%s has %d %s, want %d", what, len(list), key, len(notes))
			continue
		}
		for i, x := range list {
			n, _ := x.(map[string]any)
			if n["code"] != notes[i].Code || n["text"] != string(m.stored(notes[i].Text)) {
				t.Errorf("%s's %s %d is %v, want %s: %s", what, key, i, n, notes[i].Code, notes[i].Text)
			}
		}
	}
	dates := func(from, to nytime.Date, days ...int) []any {
		if from == "" {
			return []any{nil, nil, nil, nil}[:2+len(days)]
		}
		out := []any{string(from), string(to)}
		for _, d := range days {
			out = append(out, json.Number(strconv.Itoa(d)))
		}
		return out
	}
	tw, _ := num["time_weighted"].(map[string]any)
	twWant := want.TWR
	samePerfMeasure(t, what+"'s time_weighted", tw, twWant.Cumulative, twWant.Annual, twWant.None, twWant.AnnualNone, m)
	if g := []any{tw["from"], tw["to"], tw["days"], tw["held_days"]}; !slices.Equal(g, dates(twWant.From, twWant.To, twWant.Days, twWant.Held)) {
		t.Errorf("%s's time_weighted is over %v, want %s to %s, %d days, %d held", what, g, twWant.From, twWant.To, twWant.Days, twWant.Held)
	}
	gaps := listOf(tw, "gaps")
	if tw["approximate"] != twWant.Approximate() || len(gaps) != len(twWant.Gaps) {
		t.Errorf("%s's time_weighted is approximate %v over %d gaps, want %v over %v", what, tw["approximate"], len(gaps),
			twWant.Approximate(), twWant.Gaps)
	} else {
		for i, x := range gaps {
			g, _ := x.(map[string]any)
			if w := twWant.Gaps[i]; g["from"] != string(w.From) || g["to"] != string(w.To) || g["large"] != w.Large {
				t.Errorf("%s's gap %d is %v, want %+v", what, i, g, w)
			}
		}
	}
	sameRowBenchmark(t, what, num["benchmark"], want.Benchmark, m)
	mw, _ := num["money_weighted"].(map[string]any)
	mwWant := want.MWR
	samePerfMeasure(t, what+"'s money_weighted", mw, mwWant.Cumulative, mwWant.Annual, mwWant.None, mwWant.AnnualNone, m)
	if g := []any{mw["from"], mw["to"], mw["days"]}; !slices.Equal(g, dates(mwWant.From, mwWant.To, mwWant.Days)) {
		t.Errorf("%s's money_weighted is over %v, want %s to %s, %d days", what, g, mwWant.From, mwWant.To, mwWant.Days)
	}
	for key, roots := range map[string][]float64{"roots_cumulative_pct": mwWant.RootsCumulative, "roots_annual_pct": mwWant.RootsAnnual} {
		var wantRoots []any
		for _, x := range roots {
			s, _ := perf.Pct(x)
			wantRoots = append(wantRoots, json.Number(s))
		}
		if g := listOf(mw, key); len(g) != len(wantRoots) || !slices.Equal(g, wantRoots) {
			t.Errorf("%s's %s are %v, want %v", what, key, g, wantRoots)
		}
	}
}

// samePerfMeasure checks a measure's rates, each as perf.Pct writes it or
// null, and its nones, each null or a code and a text as m masks them.
func samePerfMeasure(t *testing.T, what string, got map[string]any, cumulative, annual *float64, none, annualNone *perf.Why, m *masker) {
	t.Helper()
	for key, x := range map[string]*float64{"cumulative_pct": cumulative, "annual_pct": annual} {
		var want any
		if x != nil {
			s, ok := perf.Pct(*x)
			if !ok {
				t.Errorf("%s's %s: perf gave %v, which it writes no percent of", what, key, *x)
			}
			want = json.Number(s)
		}
		if got[key] != want {
			t.Errorf("%s's %s is %v, want %v", what, key, got[key], want)
		}
	}
	for key, w := range map[string]*perf.Why{"none": none, "annual_none": annualNone} {
		g, _ := got[key].(map[string]any)
		switch {
		case w == nil && got[key] != nil:
			t.Errorf("%s's %s is %v, want null", what, key, got[key])
		case w != nil && (g["code"] != w.Code || g["text"] != string(m.stored(w.Text))):
			t.Errorf("%s's %s is %v, want %s: %s", what, key, got[key], w.Code, w.Text)
		}
	}
}

// perfNullNeverZero checks that a return that the answer v cannot give is
// null, never 0, and says why: each rate is null exactly when the none
// beside it is set; a measure with no figure has no days, but a
// money-weighted one of no_root or multiple_roots, and is approximate over
// no gap; a value at an end is null exactly when it is missing; the gain
// is null exactly when the row is refused; a row whose flows are not all
// known has a null inflow and outflow, never 0; and a benchmark's price
// return, beside a row or over the period, follows the measures' rule of
// null, over the period beside both closes when it has a figure, each
// close a session and a price when it is not null. It returns how many
// rates are null and how many rows have flows that are not known.
func perfNullNeverZero(t *testing.T, v map[string]any) (nulls, unknown int) {
	t.Helper()
	priced := func(what string, b any) map[string]any {
		m, _ := b.(map[string]any)
		pr, _ := m["price_return"].(map[string]any)
		for _, pair := range [][2]string{{"cumulative_pct", "none"}, {"annual_pct", "annual_none"}} {
			if (pr[pair[0]] == nil) != (pr[pair[1]] != nil) {
				t.Errorf("%s's price_return: %s %v beside %s %v", what, pair[0], pr[pair[0]], pair[1], pr[pair[1]])
			}
			if pr[pair[0]] == nil {
				nulls++
			}
		}
		return pr
	}
	if b, ok := v["benchmark"].(map[string]any); ok {
		pr := priced("the benchmark", b)
		for _, end := range []string{"start", "end"} {
			c, _ := b[end].(map[string]any)
			if b[end] != nil && (c["session"] == nil || c["close"] == nil) || b[end] == nil && pr["cumulative_pct"] != nil {
				t.Errorf("the benchmark's %s is %v beside the figure %v", end, b[end], pr["cumulative_pct"])
			}
		}
	}
	for _, row := range perfRows(v) {
		what := "the total"
		if ref, ok := row["store_ref"]; ok {
			what = fmt.Sprint(ref)
		}
		for _, key := range []string{"time_weighted", "money_weighted"} {
			m, _ := row[key].(map[string]any)
			for _, pair := range [][2]string{{"cumulative_pct", "none"}, {"annual_pct", "annual_none"}} {
				if (m[pair[0]] == nil) != (m[pair[1]] != nil) {
					t.Errorf("%s's %s: %s %v beside %s %v", what, key, pair[0], m[pair[0]], pair[1], m[pair[1]])
				}
				if m[pair[0]] == nil {
					nulls++
				}
			}
			spanned := key == "money_weighted" && slices.Contains([]string{returns.NoRoot, returns.MultipleRoots}, whyCode(m["none"]))
			if m["none"] != nil && !spanned && (m["from"] != nil || m["to"] != nil || m["days"] != nil || m["held_days"] != nil ||
				m["approximate"] == true) {
				t.Errorf("%s's %s has no figure, and is over %v to %v, %v days, approximate %v", what, key, m["from"], m["to"],
					m["days"], m["approximate"])
			}
		}
		for _, end := range []string{"start", "end"} {
			d, _ := row[end].(map[string]any)
			if (d["value"] == nil) != (d["mark"] == "missing") {
				t.Errorf("%s's %s is %v", what, end, d)
			}
		}
		if row["benchmark"] != nil {
			priced(what+"'s benchmark", row["benchmark"])
		}
		refused := listOf(row, "refused")
		if (row["gain"] == nil) != (len(refused) > 0) {
			t.Errorf("%s: a gain of %v beside %d refusals", what, row["gain"], len(refused))
		}
		if slices.ContainsFunc(refused, func(x any) bool { return x.(map[string]any)["code"] == "flows_unknown" }) {
			unknown++
			if row["inflow"] != nil || row["outflow"] != nil {
				t.Errorf("%s's flows are not known, and its inflow is %v and outflow %v", what, row["inflow"], row["outflow"])
			}
		}
	}
	return nulls, unknown
}

// perfRowOf gives each figure of a row as perf -json does, for what no test
// store reaches: a time-weighted return approximate over its gaps, one of
// large_gap with its gaps and no figure beside a money-weighted one that
// has one, one with its rate a year, one over days some of which held
// nothing, one whose rate a year is too large, and one of -0, which is 0;
// a money-weighted return of multiple_roots with its days and rates, of
// multiple_roots whose rates are out of range, and of no_root with its
// days; and the start and end notes. Beside them, a benchmark: of a row,
// with notes of its own, its rate a year over an inception's 400 days, or
// none; and over the period, its end's close provisional, its rate a year
// from a holiday to a Sunday, each close of the session before its day,
// none with the close of an end null, or with both, and over no days; its
// texts and notes masked as the store's.
// And pctOf writes what perf.Pct writes, byte for byte, of every rate
// that it writes, and refuses one that it does not.
func TestPerformanceRowOf(t *testing.T) {
	t.Parallel()
	c := &call{mask: testMasker("")}
	f := func(x float64) *float64 { return &x }
	why := func(code, text string) *perf.Why { return &perf.Why{Code: code, Text: text} }
	under := why(perf.UnderAYear, "over 30 days: a rate a year needs 365 days or more")
	large := why(perf.LargeGap, "the days between 2026-03-01 and 2026-03-10 have no value")
	roots := why(returns.MultipleRoots, "rates of -50.00% and 25.00% fit the cash")
	unconfirmed := valuation.Reason{Code: "unconfirmed", Refs: []string{"S1"}, Text: "S1 was fetched before the end of 2026-03-01"}
	for _, tc := range []struct {
		name     string
		r        perf.Result
		tw, mw   string
		startEnd string
	}{
		{
			name: "approximate",
			r: perf.Result{
				StartNotes: []valuation.Reason{unconfirmed},
				TWR: perf.TimeWeighted{
					Cumulative: f(0.0524), AnnualNone: under, From: "2026-03-01", To: "2026-03-31", Days: 30, Held: 30,
					Gaps: []returns.Gap{{From: "2026-03-01", To: "2026-03-10"}},
				},
				MWR: perf.MoneyWeighted{Cumulative: f(0.05), AnnualNone: under, From: "2026-03-01", To: "2026-03-31", Days: 30},
			},
			tw: `{"cumulative_pct":5.24,"annual_pct":null,"none":null,"annual_none":{"code":"under_a_year","text":"over 30 days: a rate a year needs 365 days or more"},` +
				`"from":"2026-03-01","to":"2026-03-31","days":30,"held_days":30,"approximate":true,"gaps":[{"from":"2026-03-01","to":"2026-03-10","large":false}]}`,
			mw: `{"cumulative_pct":5,"annual_pct":null,"none":null,"annual_none":{"code":"under_a_year","text":"over 30 days: a rate a year needs 365 days or more"},` +
				`"from":"2026-03-01","to":"2026-03-31","days":30,"roots_cumulative_pct":[],"roots_annual_pct":[]}`,
			startEnd: `[{"code":"unconfirmed","instruments":[],"refs":["S1"],"text":"S1 was fetched before the end of 2026-03-01"}] []`,
		},
		{
			name: "large_gap",
			r: perf.Result{
				TWR: perf.TimeWeighted{
					None: large, AnnualNone: large,
					Gaps: []returns.Gap{{From: "2026-03-01", To: "2026-03-10", Large: true}, {From: "2026-03-12", To: "2026-03-14"}},
				},
				MWR: perf.MoneyWeighted{Cumulative: f(0.05), AnnualNone: under, From: "2026-03-01", To: "2026-03-31", Days: 30},
			},
			tw: `{"cumulative_pct":null,"annual_pct":null,"none":{"code":"large_gap","text":"the days between 2026-03-01 and 2026-03-10 have no value"},` +
				`"annual_none":{"code":"large_gap","text":"the days between 2026-03-01 and 2026-03-10 have no value"},"from":null,"to":null,"days":null,` +
				`"held_days":null,"approximate":false,"gaps":[{"from":"2026-03-01","to":"2026-03-10","large":true},{"from":"2026-03-12","to":"2026-03-14","large":false}]}`,
			mw: `{"cumulative_pct":5,"annual_pct":null,"none":null,"annual_none":{"code":"under_a_year","text":"over 30 days: a rate a year needs 365 days or more"},` +
				`"from":"2026-03-01","to":"2026-03-31","days":30,"roots_cumulative_pct":[],"roots_annual_pct":[]}`,
			startEnd: `[] []`,
		},
		{
			name: "a rate a year and multiple_roots",
			r: perf.Result{
				TWR: perf.TimeWeighted{Cumulative: f(0.2), Annual: f(0.181), From: "2025-01-01", To: "2026-02-05", Days: 400, Held: 400},
				MWR: perf.MoneyWeighted{
					None: roots, AnnualNone: roots, From: "2025-01-01", To: "2026-02-05", Days: 400,
					RootsCumulative: []float64{-0.5, 0.25}, RootsAnnual: []float64{-0.4691, 0.2257},
				},
			},
			tw: `{"cumulative_pct":20,"annual_pct":18.1,"none":null,"annual_none":null,` +
				`"from":"2025-01-01","to":"2026-02-05","days":400,"held_days":400,"approximate":false,"gaps":[]}`,
			mw: `{"cumulative_pct":null,"annual_pct":null,"none":{"code":"multiple_roots","text":"rates of -50.00% and 25.00% fit the cash"},` +
				`"annual_none":{"code":"multiple_roots","text":"rates of -50.00% and 25.00% fit the cash"},"from":"2025-01-01","to":"2026-02-05","days":400,` +
				`"roots_cumulative_pct":[-50,25],"roots_annual_pct":[-46.91,22.57]}`,
			startEnd: `[] []`,
		},
		{
			name: "too_large a year and roots out of range",
			r: perf.Result{
				EndNotes: []valuation.Reason{unconfirmed},
				TWR: perf.TimeWeighted{
					Cumulative: f(5000), AnnualNone: why(perf.TooLarge, "too large"), From: "2025-01-01", To: "2026-02-05", Days: 400, Held: 400,
				},
				MWR: perf.MoneyWeighted{None: roots, AnnualNone: roots, From: "2025-01-01", To: "2026-02-05", Days: 400},
			},
			tw: `{"cumulative_pct":500000,"annual_pct":null,"none":null,"annual_none":{"code":"too_large","text":"too large"},` +
				`"from":"2025-01-01","to":"2026-02-05","days":400,"held_days":400,"approximate":false,"gaps":[]}`,
			mw: `{"cumulative_pct":null,"annual_pct":null,"none":{"code":"multiple_roots","text":"rates of -50.00% and 25.00% fit the cash"},` +
				`"annual_none":{"code":"multiple_roots","text":"rates of -50.00% and 25.00% fit the cash"},"from":"2025-01-01","to":"2026-02-05","days":400,` +
				`"roots_cumulative_pct":[],"roots_annual_pct":[]}`,
			startEnd: `[] [{"code":"unconfirmed","instruments":[],"refs":["S1"],"text":"S1 was fetched before the end of 2026-03-01"}]`,
		},
		{
			name: "held_nothing and no_root",
			r: perf.Result{
				TWR: perf.TimeWeighted{
					Cumulative: f(0.1), AnnualNone: why(perf.HeldNothing, "nothing was held"), From: "2025-01-01", To: "2026-02-05", Days: 400, Held: 300,
				},
				MWR: perf.MoneyWeighted{
					None: why(returns.NoRoot, "no rate fits"), AnnualNone: why(returns.NoRoot, "no rate fits"), From: "2025-01-01", To: "2026-02-05", Days: 400,
				},
			},
			tw: `{"cumulative_pct":10,"annual_pct":null,"none":null,"annual_none":{"code":"held_nothing","text":"nothing was held"},` +
				`"from":"2025-01-01","to":"2026-02-05","days":400,"held_days":300,"approximate":false,"gaps":[]}`,
			mw: `{"cumulative_pct":null,"annual_pct":null,"none":{"code":"no_root","text":"no rate fits"},"annual_none":{"code":"no_root","text":"no rate fits"},` +
				`"from":"2025-01-01","to":"2026-02-05","days":400,"roots_cumulative_pct":[],"roots_annual_pct":[]}`,
			startEnd: `[] []`,
		},
		{
			name: "-0",
			r: perf.Result{
				TWR: perf.TimeWeighted{Cumulative: f(math.Copysign(0, -1)), AnnualNone: under, From: "2026-03-01", To: "2026-03-31", Days: 30, Held: 30},
				MWR: perf.MoneyWeighted{Cumulative: f(-1e-12), AnnualNone: under, From: "2026-03-01", To: "2026-03-31", Days: 30},
			},
			tw: `{"cumulative_pct":0,"annual_pct":null,"none":null,"annual_none":{"code":"under_a_year","text":"over 30 days: a rate a year needs 365 days or more"},` +
				`"from":"2026-03-01","to":"2026-03-31","days":30,"held_days":30,"approximate":false,"gaps":[]}`,
			mw: `{"cumulative_pct":0,"annual_pct":null,"none":null,"annual_none":{"code":"under_a_year","text":"over 30 days: a rate a year needs 365 days or more"},` +
				`"from":"2026-03-01","to":"2026-03-31","days":30,"roots_cumulative_pct":[],"roots_annual_pct":[]}`,
			startEnd: `[] []`,
		},
	} {
		row, err := c.perfRowOf(tc.r)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		tw, err1 := encode(row.TimeWeighted)
		mw, err2 := encode(row.MoneyWeighted)
		start, err3 := encode(row.StartNotes)
		end, err4 := encode(row.EndNotes)
		if err := cmpErrors(err1, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
		if string(tw) != tc.tw || string(mw) != tc.mw || string(start)+" "+string(end) != tc.startEnd || row.Benchmark != nil {
			t.Errorf("%s:\ntime_weighted  %s\nwant           %s\nmoney_weighted %s\nwant           %s\nnotes %s %s, want %s\nbenchmark %v",
				tc.name, tw, tc.tw, mw, tc.mw, start, end, tc.startEnd, row.Benchmark)
		}
	}

	whyOf := func(r valuation.Reason) *perf.Why { return &perf.Why{Code: r.Code, Text: r.Text} }
	closeOf := func(session nytime.Date, x float64, notes ...valuation.Reason) *valuation.BenchmarkClose {
		return &valuation.BenchmarkClose{Day: session, Session: session, Price: &valuation.Price{Source: "close", Session: session, PerUnit: x}, Notes: notes}
	}
	// asked gives x as the close of day, a later day than its session.
	asked := func(day nytime.Date, x *valuation.BenchmarkClose) *valuation.BenchmarkClose { x.Day = day; return x }
	// Some texts hold what the answer masks in the store's texts: a T~ ref,
	// whose digest it permutes, and a known number in groups.
	const stored, storedMasked = ", as T~20261103T120000.0123456789ab says, 2947 0135", ", as T~20261103T120000.1e61ce150dc3 says, ...135"
	withStored := func(r valuation.Reason) valuation.Reason { r.Text += stored; return r }
	unmasked := func(b []byte) bool {
		return strings.Contains(string(b), "0123456789ab") || strings.Contains(string(b), "2947")
	}
	provisional := valuation.Reason{Code: "close_provisional", IDs: []string{"SPY"}, Refs: []string{"P4"}, Text: "P4 served it before 06:00"}
	noCandle := valuation.Reason{Code: "no_candle", IDs: []string{"SPY"}, Refs: []string{"P4"}, Text: "P4 served no candle of 2026-11-10"}
	beforeCalendar := valuation.Reason{Code: "before_calendar", Text: "no session's closes price a day before 2000-01-03"}
	jump := valuation.Reason{Code: "close_jump", IDs: []string{"SPY"}, Refs: []string{"P4"}, Text: "SPY's close of 2026-11-03 is 2 times its close of 2026-11-02"}
	adjustment := valuation.Reason{Code: "adjustment_unknown", IDs: []string{"SPY"}, Refs: []string{"P3", "P4"}, Text: "P4's closes are 0.9 times P3's"}
	const (
		provisionalJSON       = `{"code":"close_provisional","instruments":["SPY"],"refs":["P4"],"text":"P4 served it before 06:00"}`
		provisionalStoredJSON = `{"code":"close_provisional","instruments":["SPY"],"refs":["P4"],"text":"P4 served it before 06:00` + storedMasked + `"}`
		underJSON             = `"annual_none":{"code":"under_a_year","text":"over 30 days: a rate a year needs 365 days or more"}`
	)
	for _, tc := range []struct {
		name  string
		r     perf.Result
		bench string
	}{
		{
			name: "a row's benchmark and its notes, masked as the store's",
			r: perf.Result{
				StartNotes: []valuation.Reason{unconfirmed},
				TWR:        perf.TimeWeighted{Cumulative: f(0.0524), AnnualNone: under, From: "2026-03-01", To: "2026-03-31", Days: 30, Held: 30},
				Benchmark: &perf.RowBenchmark{
					Price: perf.BenchmarkReturn{Cumulative: f(0.0212), AnnualNone: under}, Notes: []valuation.Reason{withStored(provisional)},
				},
			},
			bench: `{"price_return":{"cumulative_pct":2.12,"annual_pct":null,"none":null,` + underJSON + `},"notes":[` + provisionalStoredJSON + `]}`,
		},
		{
			name: "an inception's rate a year",
			r: perf.Result{
				TWR:       perf.TimeWeighted{Cumulative: f(0.2), Annual: f(0.181), From: "2025-01-01", To: "2026-02-05", Days: 400, Held: 400},
				Benchmark: &perf.RowBenchmark{Price: perf.BenchmarkReturn{Cumulative: f(0.15), Annual: f(0.1361)}},
			},
			bench: `{"price_return":{"cumulative_pct":15,"annual_pct":13.61,"none":null,"annual_none":null},"notes":[]}`,
		},
		{
			name: "a row's benchmark of none, its text masked as the store's",
			r: perf.Result{
				TWR:       perf.TimeWeighted{Cumulative: f(0.0524), AnnualNone: under, From: "2026-03-01", To: "2026-03-31", Days: 30, Held: 30},
				Benchmark: &perf.RowBenchmark{Price: perf.BenchmarkReturn{None: whyOf(withStored(jump)), AnnualNone: whyOf(withStored(jump))}},
			},
			bench: `{"price_return":{"cumulative_pct":null,"annual_pct":null,"none":{"code":"close_jump","text":"SPY's close of 2026-11-03 is 2 times ` +
				`its close of 2026-11-02` + storedMasked + `"},"annual_none":{"code":"close_jump","text":"SPY's close of 2026-11-03 is 2 times its close of ` +
				`2026-11-02` + storedMasked + `"}},"notes":[]}`,
		},
	} {
		row, err := c.perfRowOf(tc.r)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		bench, err1 := encode(row.Benchmark)
		start, err2 := encode(row.StartNotes)
		if err := cmpErrors(err1, err2); err != nil {
			t.Fatal(err)
		}
		wantStart, _ := encode(c.perfNotesOf(tc.r.StartNotes))
		if string(bench) != tc.bench || string(start) != string(wantStart) || unmasked(bench) {
			t.Errorf("%s:\nbenchmark %s\nwant      %s\nstart_notes %s, want %s", tc.name, bench, tc.bench, start, wantStart)
		}
	}
	for _, tc := range []struct {
		name string
		b    perf.Benchmark
		want string
	}{
		{
			name: "the end's close provisional",
			b: perf.Benchmark{
				Symbol: "SPY", Read: "P4", Start: closeOf("2026-10-26", 677.25), End: closeOf("2026-11-10", 691.6, provisional),
				Price: perf.BenchmarkReturn{Cumulative: f(691.6/677.25 - 1), AnnualNone: under},
			},
			want: `{"symbol":"SPY","read":"P4","start":{"session":"2026-10-26","close":677.25},"end":{"session":"2026-11-10","close":691.60},` +
				`"start_notes":[],"end_notes":[` + provisionalJSON + `],"price_return":{"cumulative_pct":2.118863,"annual_pct":null,"none":null,` + underJSON + `}}`,
		},
		{
			name: "a rate a year, from a holiday to a Sunday",
			b: perf.Benchmark{
				Symbol: "$SPX", Read: "P2", Start: asked("2025-01-01", closeOf("2024-12-31", 5868.554321)),
				End:   asked("2026-02-08", closeOf("2026-02-06", 6750)),
				Price: perf.BenchmarkReturn{Cumulative: f(0.15), Annual: f(0.1361)},
			},
			want: `{"symbol":"$SPX","read":"P2","start":{"session":"2024-12-31","close":5868.554321},"end":{"session":"2026-02-06","close":6750.00},` +
				`"start_notes":[],"end_notes":[],"price_return":{"cumulative_pct":15,"annual_pct":13.61,"none":null,"annual_none":null}}`,
		},
		{
			name: "no_candle, the end null",
			b: perf.Benchmark{
				Symbol: "SPY", Read: "P4", Start: closeOf("2026-10-26", 677.25),
				End:   &valuation.BenchmarkClose{Day: "2026-11-10", Session: "2026-11-10", None: &noCandle},
				Price: perf.BenchmarkReturn{None: whyOf(noCandle), AnnualNone: whyOf(noCandle)},
			},
			want: `{"symbol":"SPY","read":"P4","start":{"session":"2026-10-26","close":677.25},"end":null,"start_notes":[],"end_notes":[],` +
				`"price_return":{"cumulative_pct":null,"annual_pct":null,"none":{"code":"no_candle","text":"P4 served no candle of 2026-11-10"},` +
				`"annual_none":{"code":"no_candle","text":"P4 served no candle of 2026-11-10"}}}`,
		},
		{
			name: "before_calendar, the start null",
			b: perf.Benchmark{
				Symbol: "QQQ", Read: "P2", Start: &valuation.BenchmarkClose{Day: "1999-12-31", None: &beforeCalendar}, End: closeOf("2000-01-04", 91.75),
				Price: perf.BenchmarkReturn{None: whyOf(beforeCalendar), AnnualNone: whyOf(beforeCalendar)},
			},
			want: `{"symbol":"QQQ","read":"P2","start":null,"end":{"session":"2000-01-04","close":91.75},"start_notes":[],"end_notes":[],` +
				`"price_return":{"cumulative_pct":null,"annual_pct":null,"none":{"code":"before_calendar","text":"no session's closes price a day before ` +
				`2000-01-03"},"annual_none":{"code":"before_calendar","text":"no session's closes price a day before 2000-01-03"}}}`,
		},
		{
			name: "close_jump, both closes",
			b: perf.Benchmark{
				Symbol: "SPY", Read: "P4", Start: closeOf("2026-10-26", 677.25), End: closeOf("2026-11-10", 1383.2),
				Price: perf.BenchmarkReturn{None: whyOf(jump), AnnualNone: whyOf(jump)},
			},
			want: `{"symbol":"SPY","read":"P4","start":{"session":"2026-10-26","close":677.25},"end":{"session":"2026-11-10","close":1383.20},` +
				`"start_notes":[],"end_notes":[],"price_return":{"cumulative_pct":null,"annual_pct":null,"none":{"code":"close_jump","text":"SPY's close ` +
				`of 2026-11-03 is 2 times its close of 2026-11-02"},"annual_none":{"code":"close_jump","text":"SPY's close of 2026-11-03 is 2 times its ` +
				`close of 2026-11-02"}}}`,
		},
		{
			name: "adjustment_unknown, both closes, the end's provisional, its texts masked as the store's",
			b: perf.Benchmark{
				Symbol: "SPY", Read: "P4", Start: closeOf("2026-10-26", 677.25), End: closeOf("2026-11-10", 691.6, withStored(provisional)),
				Price: perf.BenchmarkReturn{None: whyOf(withStored(adjustment)), AnnualNone: whyOf(withStored(adjustment))},
			},
			want: `{"symbol":"SPY","read":"P4","start":{"session":"2026-10-26","close":677.25},"end":{"session":"2026-11-10","close":691.60},` +
				`"start_notes":[],"end_notes":[` + provisionalStoredJSON + `],"price_return":{"cumulative_pct":null,"annual_pct":null,"none":{"code":` +
				`"adjustment_unknown","text":"P4's closes are 0.9 times P3's` + storedMasked + `"},"annual_none":{"code":"adjustment_unknown","text":` +
				`"P4's closes are 0.9 times P3's` + storedMasked + `"}}}`,
		},
		{
			name: "no days, of no read",
			b: perf.Benchmark{
				Symbol: "QQQ",
				Price:  perf.BenchmarkReturn{None: why(perf.NoDays, "no days"), AnnualNone: why(perf.NoDays, "no days")},
			},
			want: `{"symbol":"QQQ","read":null,"start":null,"end":null,"start_notes":[],"end_notes":[],"price_return":{"cumulative_pct":null,` +
				`"annual_pct":null,"none":{"code":"no_days","text":"no days"},"annual_none":{"code":"no_days","text":"no days"}}}`,
		},
	} {
		b, err := c.perfBenchmarkOf(&tc.b)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got, err := encode(b)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want || unmasked(got) {
			t.Errorf("%s:\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}
	if b, err := c.perfBenchmarkOf(nil); b != nil || err != nil {
		t.Errorf("no benchmark: %v, %v", b, err)
	}

	// Rates drawn as perf's TestPct draws them, of every size under 1e7
	// and either side of half of a millionth of a percent, and the edges.
	xs := []float64{0, math.Copysign(0, -1), 1e-8, -1e-8, 5e-9, -5e-9, math.Nextafter(1e7, 0), math.Nextafter(-1e7, 0)}
	rnd := rand.New(rand.NewPCG(3, 5))
	for i := range 10_000 {
		x := math.Pow(10, -10+17*rnd.Float64())
		if i%3 == 0 {
			n := rnd.Int64N(1_000_000_000)*10_000 + 5_000
			x = (float64(n) + []float64{0, 0.49, -0.49, 0.5}[rnd.IntN(4)]) / 1e8
		}
		if rnd.IntN(2) == 0 {
			x = -x
		}
		if x > -1e7 && x < 1e7 {
			xs = append(xs, x)
		}
	}
	for _, x := range xs {
		n, err := pctOf(x)
		if err != nil {
			t.Fatalf("pctOf(%v): %v", x, err)
		}
		b, err := encode(n)
		if s, _ := perf.Pct(x); err != nil || string(b) != s {
			t.Fatalf("pctOf(%v) writes %s, %v; perf.Pct writes %s", x, b, err, s)
		}
	}
	for _, x := range []float64{1e7, -1e7, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := pctOf(x); err == nil {
			t.Errorf("pctOf(%v) gives a rate", x)
		}
	}
}

// cmpErrors returns the first of errs that is not nil.
func cmpErrors(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// get_performance refuses, as bad_argument with what it takes, a day that
// is not a New York date, from after to, an end that has not ended, a day
// before 2000-01-01, an empty account, more than 50 accounts, a benchmark
// that is no ticker or $ index, never quoting it, and an argument it does
// not take; of days that break two of its rules, it names the first it
// checks, in schwabtx perf's order and then its own bound of 2000-01-01,
// and then the benchmark, and it checks them before it reads the store.
// It answers each end on its bound, an asked one-day period, whose rows
// are no_days where the account has a value on the day and refused where
// it has none, and a benchmark in any case, trimmed. Its ask is narrowed
// exactly when accounts names any. The subtests run side by side, each
// that calls the tool with a server of its own.
func TestPerformanceArguments(t *testing.T) {
	t.Parallel()
	const notEnded = "[bad_argument] to 2026-11-14 has not ended yet: the last day that has is 2026-11-13, and an end that is given " +
		"is never moved; leave to out for the last day on which the total has a value, or else the last day that has ended."
	const notSymbol = "[bad_argument] benchmark takes one ticker, such as SPY, or an index with its $, such as $SPX."
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, withValuesStore(fullValues))
		var many []string
		for i := range 51 {
			many = append(many, strconv.Itoa(i+1))
		}
		tooMany, err := json.Marshal(map[string]any{"accounts": many})
		if err != nil {
			t.Fatal(err)
		}
		for args, want := range map[string]string{
			`{"from":"2026-2-01"}`:                              "[bad_argument] from takes a New York date, YYYY-MM-DD.",
			`{"from":"2026-02-30"}`:                             "[bad_argument] from takes a New York date, YYYY-MM-DD.",
			`{"to":"2026-13-01"}`:                               "[bad_argument] to takes a New York date, YYYY-MM-DD.",
			`{"from":"2026-11-10","to":"2026-11-01"}`:           "[bad_argument] from 2026-11-10 comes after to 2026-11-01: from is the base day, and the return runs from the end of it to the end of to.",
			`{"from":"2026-11-14"}`:                             "[bad_argument] from 2026-11-14 has not ended yet: the last day that has is 2026-11-13.",
			`{"from":"1999-12-31"}`:                             "[bad_argument] from takes a day from 2000-01-01 on, where the NYSE's calendar starts.",
			`{"to":"1999-12-31"}`:                               "[bad_argument] to takes a day from 2000-01-01 on, where the NYSE's calendar starts.",
			`{"accounts":[" "]}`:                                "[bad_argument] accounts takes accounts, none of them empty.",
			`{"benchmark":"S P Y"}`:                             notSymbol,
			`{"benchmark":"29470135"}`:                          notSymbol,
			`{"benchmark":"^SPX"}`:                              notSymbol,
			`{"benchmark":"SPY,VTI"}`:                           notSymbol,
			`{"benchmark":" "}`:                                 notSymbol,
			`{"benchmark":"$"}`:                                 notSymbol,
			`{"benchmark":""}`:                                  "[bad_argument] benchmark takes a string of 1 to 32 characters.",
			`{"benchmark":"SPYSPYSPYSPYSPYSPYSPYSPYSPYSPYSPY"}`: "[bad_argument] benchmark takes a string of 1 to 32 characters.",
			`{"cursor":"abc"}`:                                  "[bad_argument] There is no argument cursor. This tool takes accounts, benchmark, from, to.",
			string(tooMany):                                     "[bad_argument] accounts",
			// Two rules broken, the first checked named.
			`{"from":"2026-02-30","to":"2026-02-31"}`: "[bad_argument] from takes a New York date, YYYY-MM-DD.",
			`{"from":"2026-11-10","to":"2026-02-30"}`: "[bad_argument] to takes a New York date, YYYY-MM-DD.",
			`{"from":"2026-11-15","to":"2026-11-14"}`: "[bad_argument] from 2026-11-15 comes after to 2026-11-14: from is the base day, and the return runs from the end of it to the end of to.",
			`{"from":"1999-12-31","to":"1999-12-30"}`: "[bad_argument] from 1999-12-31 comes after to 1999-12-30: from is the base day, and the return runs from the end of it to the end of to.",
			`{"from":"2026-11-14","to":"2026-11-15"}`: "[bad_argument] from 2026-11-14 has not ended yet: the last day that has is 2026-11-13.",
			`{"from":"1999-12-31","to":"2026-11-14"}`: notEnded,
			`{"from":"1999-12-30","to":"1999-12-31"}`: "[bad_argument] from takes a day from 2000-01-01 on, where the NYSE's calendar starts.",
			`{"accounts":["999"],"to":"2026-11-14"}`:  notEnded,
			`{"benchmark":"^SPX","to":"2026-11-14"}`:  notEnded,
			`{"accounts":["999"],"benchmark":"^SPX"}`: notSymbol,
		} {
			r := e.call("get_performance", args)
			if r.code() != "bad_argument" || !strings.HasPrefix(r.text, want) || strings.HasSuffix(want, ".") && r.text != want {
				t.Errorf("%s: %s\nwant %s", args, r.text, want)
			}
		}
	})
	t.Run("no store", func(t *testing.T) {
		t.Parallel()
		none := newEnv(t, withoutStore())
		for args, want := range map[string]string{
			`{"from":"2026-02-30"}`:    "[bad_argument] from takes a New York date, YYYY-MM-DD.",
			`{"to":"2026-11-14"}`:      notEnded,
			`{"benchmark":"29470135"}`: notSymbol,
		} {
			if r := none.call("get_performance", args); r.text != want {
				t.Errorf("no store, %s: %s\nwant %s", args, r.text, want)
			}
		}
	})
	t.Run("answered", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, withValuesStore(fullValues))
		for args, want := range map[string][]string{
			`{"to":"2026-11-13"}`:                     {"2026-10-26", "2026-11-13", perf.FirstReached, perf.Asked},
			`{"from":"2000-01-01","to":"2000-01-03"}`: {"2000-01-01", "2000-01-03", perf.Asked, perf.Asked},
			`{"to":"2000-01-01"}`:                     {"2000-01-01", "2000-01-01", perf.FirstReached, perf.Asked},
		} {
			r := e.call("get_performance", args)
			got := []string{fmt.Sprint(r.value["from"]), fmt.Sprint(r.value["to"]), fmt.Sprint(r.value["from_is"]), fmt.Sprint(r.value["to_is"])}
			if r.isError || !slices.Equal(got, want) {
				t.Errorf("%s: %.300s, want %v", args, r.text, want)
			}
			if want[0] == "2000-01-01" {
				for _, row := range perfRows(r.value) {
					if len(listOf(row, "refused")) == 0 {
						t.Errorf("%s: %v is not refused", args, row["store_ref"])
					}
				}
			}
		}
		for args, want := range map[string]string{
			`{"to":"2026-11-13","benchmark":"spy"}`:   "SPY",
			`{"to":"2026-11-13","benchmark":" Vti "}`: "VTI",
			`{"to":"2026-11-13","benchmark":"$spx"}`:  "$SPX",
		} {
			r := e.call("get_performance", args)
			if b, _ := r.value["benchmark"].(map[string]any); r.isError || b["symbol"] != want {
				t.Errorf("%s: %.300s, want the benchmark %s", args, r.text, want)
			}
		}
	})
	// An asked day: of ...135, which has a value on it, every row no_days;
	// of every account, ...135's no_days and the rest refused.
	t.Run("one day", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, withValuesStore(fullValues))
		for args, want := range map[string][]string{
			`{"accounts":["A1"],"from":"2026-11-03","to":"2026-11-03"}`: {perf.NoDays, perf.NoDays},
			`{"from":"2026-11-05","to":"2026-11-05"}`:                   {perf.NoDays, perf.Refused, perf.Refused, perf.Refused},
		} {
			r := e.call("get_performance", args)
			var got []string
			for _, row := range perfRows(r.value) {
				tw, _ := row["time_weighted"].(map[string]any)
				mw, _ := row["money_weighted"].(map[string]any)
				if whyCode(tw["none"]) != whyCode(mw["none"]) {
					t.Errorf("%s: %v has %v and %v", args, row["store_ref"], tw["none"], mw["none"])
				}
				got = append(got, whyCode(tw["none"]))
			}
			if r.isError || r.value["days"] != 0.0 || !slices.Equal(got, want) {
				t.Errorf("%s: the rows are %v, want %v: %.300s", args, got, want, r.text)
			}
		}
	})
	// At 10:00 New York on Thursday 2026-11-12, before its session's
	// close, the last day that has ended is 2026-11-11.
	t.Run("before the close", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{now: time.Date(2026, time.November, 12, 15, 0, 0, 0, time.UTC)}
		e := newEnv(t, withValuesStore(fullValues), withOptions(func(o *Options) { o.Now = clock.Now }))
		if r := e.call("get_performance", `{"to":"2026-11-11"}`); r.isError || r.value["to"] != "2026-11-11" || r.value["last_ended"] != "2026-11-11" {
			t.Errorf("to 2026-11-11 at 10:00 on 2026-11-12: %.300s", r.text)
		}
		for args, want := range map[string]string{
			`{"to":"2026-11-12"}`: "[bad_argument] to 2026-11-12 has not ended yet: the last day that has is 2026-11-11, and an end that is given " +
				"is never moved; leave to out for the last day on which the total has a value, or else the last day that has ended.",
			`{"from":"2026-11-12"}`: "[bad_argument] from 2026-11-12 has not ended yet: the last day that has is 2026-11-11.",
		} {
			if r := e.call("get_performance", args); r.text != want {
				t.Errorf("%s at 10:00 on 2026-11-12: %s\nwant %s", args, r.text, want)
			}
		}
	})
	t.Run("narrowed", func(t *testing.T) {
		t.Parallel()
		c := &call{mask: testMasker(""), now: testNow}
		for _, in := range []getPerformanceIn{{}, {Accounts: []string{}}, {Accounts: []string{"A1"}}} {
			ask, _, err := c.perfAskOf(in)
			if err != nil || ask.Narrowed != (len(in.Accounts) > 0) {
				t.Errorf("perfAskOf of %d accounts: narrowed %v, %v", len(in.Accounts), ask.Narrowed, err)
			}
		}
	})
}

// get_performance takes an account as get_value_history does, by its store
// ref, its last digits, its nickname, its account_hash or its whole
// number, and names it as get_value_history does, with its masked number,
// its hash, its nickname and its store ref; the same accounts argument
// picks the same store refs in both; accounts that one argument matches
// are account_ambiguous, each named by its store ref. And a period of the
// first day that a snapshot's holdings reach names the accounts asked in
// its no_days text, as -account and their store refs, and none when no
// account was asked. The subtests run side by side, each with a server of
// its own.
func TestPerformanceAccounts(t *testing.T) {
	t.Parallel()
	nicknames := withFake(func(f *schwabtest.Server) {
		f.SetUserPreference(`{"accounts":[{"accountNumber":"29470135","nickName":"Joint","primaryAccount":true},` +
			`{"accountNumber":"61803398","nickName":"Margin"},{"accountNumber":"40221783","nickName":"Kids"}]}`)
	})
	t.Run("named", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, withValuesStore(fullValues), nicknames)
		var args, refs []string
		for _, c := range []struct{ arg, account, hash, nickname, ref string }{
			{"A2", "...398", schwabtest.HashFor(options), "Margin", "A2"},
			{"783", "...783", schwabtest.HashFor(empty), "Kids", "A3"},
			{"Joint", "...135", schwabtest.HashFor(individual), "Joint", "A1"},
			{schwabtest.HashFor(options), "...398", schwabtest.HashFor(options), "Margin", "A2"},
			{individual, "...135", schwabtest.HashFor(individual), "Joint", "A1"},
		} {
			r := e.call("get_performance", map[string]any{"accounts": []string{c.arg}, "from": "2026-11-01", "to": "2026-11-10"})
			accounts := listOf(r.value, "accounts")
			if r.isError || len(accounts) != 1 {
				t.Errorf("%s: %.300s", c.arg, r.text)
				continue
			}
			a, _ := accounts[0].(map[string]any)
			if a["account"] != c.account || a["account_hash"] != c.hash || a["nickname"] != c.nickname || a["store_ref"] != c.ref {
				t.Errorf("%s names %v, want %s with its hash, its nickname and %s", c.arg, a, c.account, c.ref)
			}
			args = append(args, c.arg)
			refs = append(refs, c.ref)
		}
		slices.Sort(refs)
		refs = slices.Compact(refs)
		perfRefs := func(tool string) []string {
			r := e.call(tool, map[string]any{"accounts": args, "from": "2026-11-01", "to": "2026-11-10"})
			var out []string
			for _, x := range listOf(r.value, "accounts") {
				out = append(out, fmt.Sprint(x.(map[string]any)["store_ref"]))
			}
			return out
		}
		if got, values := perfRefs("get_performance"), perfRefs("get_value_history"); !slices.Equal(got, refs) || !slices.Equal(values, refs) {
			t.Errorf("the five arguments pick %v in get_performance and %v in get_value_history, want %v", got, values, refs)
		}
	})
	t.Run("narrowed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, withValuesStore(fullValues), nicknames)
		for args, want := range map[string]struct{ has, hasNot string }{
			`{"to":"2026-10-26"}`:                             {"schwabtx values -from 2026-10-25 -to 2026-10-26 -gaps", "-account"},
			`{"accounts":["29470135"],"to":"2026-10-26"}`:     {"schwabtx values -account A1 -from 2026-10-25 -to 2026-10-26 -gaps", individual},
			`{"accounts":["A1","A2","A3"],"to":"2026-10-26"}`: {"schwabtx values -account A1,A2,A3 -from 2026-10-25 -to 2026-10-26 -gaps", "\x00"},
		} {
			r := e.call("get_performance", args)
			row, _ := listOf(r.value, "accounts")[0].(map[string]any)
			tw, _ := row["time_weighted"].(map[string]any)
			if text := whyText(tw["none"]); whyCode(tw["none"]) != perf.NoDays || !strings.Contains(text, want.has) || strings.Contains(text, want.hasNot) {
				t.Errorf("%s: ...135's text is %q, want one holding %q and not %q", args, text, want.has, want.hasNot)
			}
		}
	})
	t.Run("ambiguous", func(t *testing.T) {
		t.Parallel()
		many := newEnv(t, withValuesStore(manyValues))
		many.plant(manyNumbers...)
		if r := many.call("get_performance", `{"accounts":["000"]}`); !strings.HasPrefix(r.text,
			`[account_ambiguous] "000" matches 2 accounts, ...000 (store_ref A1) and ...000 (store_ref A26)`) {
			t.Errorf("digits of two accounts: %.300s", r.text)
		}
	})
}

// An import that adds an account while a call of every account reads the
// store, after the call learned that the store holds none, is store_busy:
// the read of every account would value the new one, unpicked, and the
// call answers neither an internal error nor rows of an account that it
// did not pick.
func TestPerformanceStoreGrows(t *testing.T) {
	t.Parallel()
	storeGrows(t, "get_performance")
}

// storeGrows checks of tool what TestPerformanceStoreGrows says of
// get_performance.
func storeGrows(t *testing.T, tool string) {
	t.Helper()
	empty, err := emptyValues()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "history.db")
	copyFile(t, empty, path)
	var hookErr error
	e := newEnv(t, withStore(path), withOptions(func(o *Options) {
		o.CallTimeout = 30 * time.Second // for the import too, on a slow machine
		o.onValueStep = func(step string) {
			if step != "read" {
				return
			}
			hookErr = importOne(t.Context(), path)
		}
	}))
	r := e.call(tool, `{}`)
	if hookErr != nil {
		t.Fatal(hookErr)
	}
	if want := "[store_busy] Another schwabtx added an account to the local history while this call read it. Try again shortly."; r.text != want {
		t.Errorf("a store that grew during the call: %.300s\nwant %s", r.text, want)
	}
}

// importOne adds ...135's snapshot of Friday 2026-11-06 to the store at
// path, as an import by another schwabtx would.
func importOne(ctx context.Context, path string) error {
	s, err := history.Open(ctx, history.Options{Path: path, Now: func() time.Time { return testNow }})
	if err != nil {
		return err
	}
	defer s.Close()
	a, err := snapshotOf(individual, individual, nil)
	if err != nil {
		return err
	}
	file, err := snapshotFile([]string{"2026-11-06T21:05:00Z"}, []json.RawMessage{a})
	if err != nil {
		return err
	}
	_, err = s.Import(ctx, []history.FileInput{{Name: "snapshots.jsonl", Content: file}}, history.ImportOptions{})
	return err
}

// A call of get_performance whose budget ends while its work is stuck
// answers timed_out, and its work keeps the call's slot until it stops, as
// TestValueHistoryOutlastsItsBudget checks of get_value_history.
func TestPerformanceOutlastsItsBudget(t *testing.T) {
	t.Parallel()
	outlastsItsBudget(t, "get_performance", `{"accounts":["A1"],"from":"2026-10-26","to":"2026-11-10"}`)
}

// Each step of get_performance's work, the read, the series, the returns
// and the rows, stops once the call's context ends, as
// TestValueHistoryStopsAtEachStep checks of get_value_history's.
func TestPerformanceStopsAtEachStep(t *testing.T) {
	t.Parallel()
	stopsAtEachStep(t, "get_performance", `{"accounts":["A1"],"from":"2026-10-26","to":"2026-11-10"}`,
		[]string{"read", "series", "returns", "rows"})
}

// perfCutsIn is perf_cuts' arguments.
type perfCutsIn struct {
	Shape string `json:"shape"`
}

// withPerfCuts registers perf_cuts, a tool of the tests' that answers
// get_performance's answer of the shape that its argument names, over
// valueCutsCap: an account whose time-weighted return bridges 200 gaps;
// two accounts, the second's of 200 gaps; an account of 100 refusals, or
// of two, the second of 1,000 refs; of 200 notes, start notes or end
// notes; a total of 200 gaps; or 20 accounts with no lists.
func withPerfCuts() envOption {
	return withTools(func(s *Server) {
		rules := map[string]argRule{"shape": {
			desc: "The answer's shape: gaps, second_gaps, refusals, refusal_refs, notes, start_notes, end_notes, total_gaps or accounts.",
		}}
		testTool(s, "perf_cuts", rules, func(_ context.Context, _ *call, in perfCutsIn) (getPerformanceOut, error) {
			end := valueEnd{Day: "2026-01-01", Mark: "missing"}
			row := func() perfRow {
				return perfRow{
					valueReturn: valueReturn{Start: end, End: end, Refused: []valueRefusal{}, Notes: []valueNote{}},
					StartNotes:  []valueNote{}, EndNotes: []valueNote{},
					TimeWeighted:  perfTimeWeighted{Gaps: []perfGap{}},
					MoneyWeighted: perfMoneyWeighted{RootsCumulativePct: []Num{}, RootsAnnualPct: []Num{}},
				}
			}
			account := func(i int) perfAccount {
				return perfAccount{accountRef: accountRef{Account: "...135"}, StoreRef: Ident(fmt.Sprintf("A%d", i+1)), perfRow: row()}
			}
			gaps := func(n int) []perfGap {
				out := make([]perfGap, n)
				for i := range out {
					out[i] = perfGap{From: Date(addDays("2000-01-03", 2*i)), To: Date(addDays("2000-01-03", 2*i+2))}
				}
				return out
			}
			notes := func(n int) []valueNote {
				out := make([]valueNote, n)
				for i := range out {
					out[i] = valueNote{Code: Ident(fmt.Sprintf("n%04d", i)), Instruments: []Ident{}, Refs: []Ident{}}
				}
				return out
			}
			refusal := func(refs int) valueRefusal {
				r := valueRefusal{Code: "flow_unvalued", Instruments: []Ident{}, Refs: []Ident{}, Text: "A1: a flow has no value", Fix: "none yet"}
				for i := range refs {
					r.Refs = append(r.Refs, Ident(fmt.Sprintf("T%d", i)))
				}
				return r
			}
			total := row()
			out := getPerformanceOut{
				envelope: envelope{Source: sourceStore}, Rules: valuation.Version, ReturnRules: perf.Version, From: "2026-01-01",
				To: "2026-01-01", FromIs: perf.Asked, ToIs: perf.Asked, LastEnded: "2026-11-13", Accounts: []perfAccount{account(0)},
				Total: &total,
			}
			a := &out.Accounts[0]
			switch in.Shape {
			case "gaps":
				a.TimeWeighted.Gaps = gaps(200)
			case "second_gaps":
				a.TimeWeighted.Gaps = gaps(2)
				out.Accounts = append(out.Accounts, account(1))
				out.Accounts[1].TimeWeighted.Gaps = gaps(200)
			case "refusals":
				for range 100 {
					a.Refused = append(a.Refused, refusal(1))
				}
			case "refusal_refs":
				a.Refused = []valueRefusal{refusal(2), refusal(1000)}
			case "notes":
				a.Notes = notes(200)
			case "start_notes":
				a.StartNotes = notes(200)
			case "end_notes":
				a.EndNotes = notes(200)
			case "total_gaps":
				total.TimeWeighted.Gaps = gaps(200)
			case "accounts":
				for i := 1; i < 20; i++ {
					out.Accounts = append(out.Accounts, account(i))
				}
			}
			return out, nil
		})
	})
}

// get_performance's answer over the cap is cut where its bytes are (design
// G36): the accounts are measured without their lists, so that a row's
// time-weighted gaps, refusals, a refusal's refs, notes, and start and end
// notes are cut before the accounts that hold them, the total's gaps too,
// and an account or a refusal of few items beside one of many keeps all
// of its own; the accounts are cut when they alone are long. Each list
// that cut names is one that the answer holds, of the items it shows; the
// period is whole and the total is there. The shapes are called in two
// groups side by side, each on a server of its own.
func TestPerformanceCuts(t *testing.T) {
	t.Parallel()
	for i, group := range []map[string]string{{
		"gaps":         "accounts.0.time_weighted.gaps",
		"second_gaps":  "accounts.1.time_weighted.gaps",
		"refusals":     "accounts.0.refused",
		"refusal_refs": "accounts.0.refused.1.refs",
	}, {
		"notes":       "accounts.0.notes",
		"start_notes": "accounts.0.start_notes",
		"end_notes":   "accounts.0.end_notes",
		"total_gaps":  "total.time_weighted.gaps",
		"accounts":    "accounts",
	}} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, withoutStore(), withPerfCuts(), withOptions(func(o *Options) { o.PageBytes, o.MaxBytes = valueCutsCap-1000, valueCutsCap }))
			for shape, want := range group {
				perfCutsOf(t, e, shape, want)
			}
		})
	}
}

// perfCutsOf checks perf_cuts' answer of shape, whose one cut must be want.
func perfCutsOf(t *testing.T, e *env, shape, want string) {
	t.Helper()
	r := e.call("perf_cuts", map[string]string{"shape": shape})
	if r.isError {
		t.Fatalf("%s: %.300s", shape, r.text)
	}
	var paths []string
	for _, x := range listOf(r.value, "cut") {
		cl, _ := x.(map[string]any)
		path := fmt.Sprint(cl["path"])
		paths = append(paths, path)
		if got, ok := listAt(r.value, path); !ok || float64(len(got)) != cl["shown"] {
			t.Errorf("%s: cut names %s, %v shown, which the answer does not hold as such", shape, path, cl["shown"])
		}
	}
	if !slices.Equal(paths, []string{want}) {
		t.Errorf("%s: cut %v, want %s", shape, paths, want)
	}
	if r.value["from"] != "2026-01-01" || r.value["to"] != "2026-01-01" || r.value["total"] == nil {
		t.Errorf("%s: the period is cut or the total is gone: %v to %v, total %v", shape, r.value["from"], r.value["to"], r.value["total"])
	}
	switch shape {
	case "second_gaps":
		if gaps, _ := listAt(r.value, "accounts.0.time_weighted.gaps"); len(gaps) != 2 {
			t.Errorf("the account of two gaps shows %d", len(gaps))
		}
	case "refusal_refs":
		if refs, _ := listAt(r.value, "accounts.0.refused.0.refs"); len(refs) != 2 {
			t.Errorf("the refusal of two refs shows %d", len(refs))
		}
	}
}
