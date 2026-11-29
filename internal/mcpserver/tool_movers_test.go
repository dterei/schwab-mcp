package mcpserver

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// get_movers' tests join the shared ones.
var _ = addToolCases(moverCases...) && addLeaks(moverPlantings, moverLeakCalls...) && addSizeCases(moverSizeCases...)

// moversOf returns the movers of r, get_movers' answer, by symbol, "-" for
// null, and their symbols in order.
func moversOf(r result) (map[string]map[string]any, []string) {
	out := map[string]map[string]any{}
	var order []string
	ms, _ := r.value["movers"].([]any)
	for _, m := range ms {
		row, _ := m.(map[string]any)
		symbol := "-"
		if s, ok := row["symbol"].(string); ok {
			symbol = s
		}
		out[symbol] = row
		order = append(order, symbol)
	}
	return out, order
}

// moverJSON returns a mover as Schwab sends one.
func moverJSON(symbol, description string, volume, last, change, share, total, trades, pct float64) string {
	return fmt.Sprintf(`{"description":%q,"volume":%v,"lastPrice":%v,"netChange":%v,"marketShare":%v,"totalVolume":%v,`+
		`"trades":%v,"netPercentChange":%v,"symbol":%q}`, description, volume, last, change, share, total, trades, pct, symbol)
}

// moversAnswer returns a handler that answers movers with rows, whatever
// the index asked.
func moversAnswer(rows ...string) http.HandlerFunc {
	return schwabtest.Answer(http.StatusOK, `{"screeners":[`+strings.Join(rows, ",")+`]}`, "Content-Type", "application/json")
}

// The fixtures' $DJI movers, by volume.
var djiOrder = []string{"NVDA", "AAPL", "AMZN", "CSCO", "MSFT", "WMT", "VZ", "KO", "MRK", "JPM"}

// moverCases are get_movers' cases of TestToolsEmptyAndFull.
var moverCases = []toolCase{
	{tool: "get_movers", name: "empty", args: `{"index":"NASDAQ"}`, check: func(t *testing.T, e *env, r result) {
		if _, order := moversOf(r); len(order) != 0 || r.value["total_volume"] != nil || !slices.Equal(r.warnings(), []string{"no_movers"}) {
			t.Errorf("an index without movers: %s", r.text)
		}
		reqs := e.fake.Requests()
		if last := reqs[len(reqs)-1]; last.Route != schwabtest.MoversRoute || last.Path != "/marketdata/v1/movers/NASDAQ" || last.Query != "sort=VOLUME" {
			t.Errorf("asked %s?%s", last.Path, last.Query)
		}
	}},
	{tool: "get_movers", name: "full", args: `{"index":"$DJI","detail":"full"}`, check: func(t *testing.T, e *env, r result) {
		movers, order := moversOf(r)
		if !slices.Equal(order, djiOrder) || len(r.warnings()) != 0 || r.value["total_volume"] != 497724649.0 || r.value["sort"] != "VOLUME" {
			t.Fatalf("$DJI: %s", r.text)
		}
		// AAPL's figures are its quote's, its change in percent.
		a := movers["AAPL"]
		if a["description"] != "Apple Inc" || a["last"] != 234.7 || a["change"] != 1.89 || a["change_pct"] != 0.81 ||
			a["volume"] != 47201345.0 || a["trades"] != 612907.0 || a["share_pct"] != 9.48 || a["option"] != nil {
			t.Errorf("AAPL: %v", a)
		}
		if d, _ := a["detail"].(map[string]any); d == nil || len(d["problems"].([]any)) != 0 {
			t.Errorf("AAPL's detail: %v", a["detail"])
		}
		reqs := e.fake.Requests()
		if last := reqs[len(reqs)-1]; last.Path != "/marketdata/v1/movers/$DJI" {
			t.Errorf("asked %s", last.Path)
		}
	}},
	{tool: "get_movers", name: "sort", args: `{"index":"$DJI","sort":"PERCENT_CHANGE_DOWN"}`, check: func(t *testing.T, e *env, r result) {
		_, order := moversOf(r)
		if want := []string{"NVDA", "MRK", "VZ", "CSCO", "KO", "JPM", "AAPL", "WMT", "MSFT", "AMZN"}; !slices.Equal(order, want) {
			t.Errorf("by change down: %q, want %q", order, want)
		}
		if !slices.Equal(r.warnings(), []string{"sort_ignored"}) || lastQuery(t, e, schwabtest.MoversRoute).Get("sort") != "PERCENT_CHANGE_DOWN" {
			t.Errorf("warnings %v, asked %v", r.warnings(), lastQuery(t, e, schwabtest.MoversRoute))
		}
	}},
	{
		tool: "get_movers", name: "after_close", args: `{"index":"$DJI","sort":"TRADES"}`,
		opts: []envOption{withFake(func(f *schwabtest.Server) {
			// Rows as Schwab sent them after the close in 2024: each change its
			// last price, and a percent of 1; one share not of the volume.
			f.Override(schwabtest.MoversRoute, moversAnswer(
				moverJSON("INTC", "INTEL CORP", 41449777, 31.83, 31.83, 13.47, 307750168, 179640, 1.0),
				moverJSON("AAPL", "Apple Inc", 41282925, 189.87, 189.87, 13.41, 307750168, 478211, 1),
				moverJSON("MSFT", "Microsoft Corp", 15352239, 420.21, 2.5, 9.99, 307750168, 291506, 0.006),
			))
		})},
		check: func(t *testing.T, _ *env, r result) {
			movers, order := moversOf(r)
			if !slices.Equal(order, []string{"AAPL", "MSFT", "INTC"}) {
				t.Errorf("by trades: %q", order)
			}
			if i := movers["INTC"]; i["change"] != nil || i["change_pct"] != nil || i["last"] != 31.83 || i["share_pct"] != 13.47 {
				t.Errorf("INTC: %v", i)
			}
			if m := movers["MSFT"]; m["change"] != 2.5 || m["change_pct"] != 0.6 || m["share_pct"] != nil {
				t.Errorf("MSFT: %v", m)
			}
			if w := r.warnings(); !slices.Equal(w, []string{"sort_ignored", "figures_missing", "figures_missing"}) ||
				!strings.Contains(r.text, "last price of INTC, AAPL") || !strings.Contains(r.text, "market share of MSFT") {
				t.Errorf("warnings %v: %s", w, r.text)
			}
		},
	},
	{
		tool: "get_movers", name: "options", args: `{"index":"OPTION_CALL"}`,
		opts: []envOption{withFake(func(f *schwabtest.Server) {
			// The streamer's screener of options, as Schwabdev's frames of 2025
			// hold it, which REST's option indexes are taken to send.
			f.Override(schwabtest.MoversRoute, moversAnswer(
				moverJSON("SPY   251209C00684000", "SPY    Dec 9 2025 684.0 Call", 75572, 1.12, 0.31, 4.29, 1761266, 6706, 0.3827),
				moverJSON("SPXW  251209C06855000", "SPXW   Dec 9 2025 6855.0 Call", 21020, 3.4, -1.2, 1.19, 1761266, 7820, -0.2609),
			))
		})},
		check: func(t *testing.T, _ *env, r result) {
			movers, order := moversOf(r)
			if !slices.Equal(order, []string{"SPY   251209C00684000", "SPXW  251209C06855000"}) {
				t.Fatalf("options: %s", r.text)
			}
			o, _ := movers["SPXW  251209C06855000"]["option"].(map[string]any)
			if o == nil || o["root"] != "SPXW" || o["underlying"] != nil || o["put_call"] != "CALL" || o["strike"] != 6855.0 || o["expiration"] != "2025-12-09" {
				t.Errorf("the option: %v", o)
			}
		},
	},
}

// get_movers takes only the indexes and sorts of Schwab's spec, and asks
// Schwab nothing otherwise; Schwab's 401 is market_data_not_enabled.
func TestMoversRefuses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, args := range []string{
		`{}`, `{"index":"DJI"}`, `{"index":"$dji"}`, `{"index":"$SPX.X"}`, `{"index":"$DJI","sort":"volume"}`,
		`{"index":"$DJI","sort":"AVERAGE_PERCENT_VOLUME"}`, `{"index":"$DJI","frequency":5}`,
	} {
		if r := e.call("get_movers", args); r.code() != "bad_argument" {
			t.Errorf("%s: %s", args, r.text)
		}
	}
	if n := asked(e, schwabtest.MoversRoute); n != 0 {
		t.Errorf("asked Schwab %d times", n)
	}
	e2 := newEnv(t, withFake(func(f *schwabtest.Server) { f.Override(schwabtest.MoversRoute, schwabtest.NotAuthorized) }))
	if r := e2.call("get_movers", `{"index":"$SPX"}`); r.code() != "market_data_not_enabled" {
		t.Errorf("a 401: %s", r.text)
	}
}

// A mover whose figures could not be read shows them null, and says so;
// a null in the list is no mover; and rows that disagree on the total have
// none.
func TestMoverFigures(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.MoversRoute, moversAnswer(
			`{"description":"X CORP","volume":"many","lastPrice":0,"netChange":0.5,"marketShare":2.0,"totalVolume":1000,`+
				`"trades":10,"netPercentChange":0.01,"symbol":"XYZ"}`,
			"null",
			moverJSON("ABC", "ABC INC", 20, 5, 0.5, 2.22, 900, 3, 0.1111),
		))
	}))
	r := e.call("get_movers", `{"index":"$SPX","detail":"full"}`)
	movers, order := moversOf(r)
	if !slices.Equal(order, []string{"ABC", "XYZ"}) || r.value["total_volume"] != nil {
		t.Fatalf("movers %q: %s", order, r.text)
	}
	// XYZ's share cannot be checked without its volume, and stays.
	if x := movers["XYZ"]; x["volume"] != nil || x["last"] != nil || x["share_pct"] != 2.0 || x["change"] != 0.5 {
		t.Errorf("XYZ: %v", x)
	}
	if a := movers["ABC"]; a["share_pct"] != 2.22 || a["change_pct"] != 11.11 {
		t.Errorf("ABC: %v", a)
	}
	if w := r.warnings(); !slices.Equal(w, []string{"problems"}) {
		t.Errorf("warnings %v", w)
	}

	// An index's movers have no volume: a total of 0 is none, and no
	// share is checked against it.
	e2 := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.MoversRoute, moversAnswer(
			moverJSON("$SPX", "S&P 500 INDEX", 0, 7305.41, 31.55, 0, 0, 0, 0.0043),
			moverJSON("$DJI", "DOW JONES INDUSTRIAL AVERAGE", 0, 48210.5, -120.2, 0, 0, 0, -0.0025),
		))
	}))
	r = e2.call("get_movers", `{"index":"INDEX_ALL"}`)
	movers, _ = moversOf(r)
	if r.value["total_volume"] != nil || movers["$SPX"]["share_pct"] != 0.0 || movers["$SPX"]["volume"] != 0.0 || len(r.warnings()) != 0 {
		t.Errorf("indexes: %s", r.text)
	}
}

// leakMovers are movers that hold account numbers where Schwab's text
// could: in a description; in a symbol, which is null, as is one that no
// account the server knows has, which only the pattern nulls; and in an
// OCC symbol's strike, which only the numbers the server knows can tell.
func leakMovers() []string {
	return []string{
		moverJSON("LEAK", "LEAK HOLDINGS "+options, 100, 5, 0.5, 50, 200, 10, 0.1111),
		moverJSON("LEAK"+individual, "LEAK NOTE", 60, 5, 0.5, 30, 200, 10, 0.1111),
		moverJSON("LEAK"+unknownShort, "LEAK BILL", 50, 5, 0.5, 25, 200, 10, 0.1111),
		moverJSON("LEAK  261218C"+options, "LEAK   Dec 18 2026 61803.398 Call", 40, 5, 0.5, 20, 200, 10, 0.1111),
	}
}

// moverPlantings plant account numbers where movers hold text from
// outside.
var moverPlantings = []func(t *testing.T, w *leakWorld){func(_ *testing.T, w *leakWorld) {
	w.opts = append(w.opts, withFake(func(f *schwabtest.Server) {
		f.SetMovers("OPTION_ALL", `{"screeners":[`+strings.Join(leakMovers(), ",")+`]}`)
	}))
	w.masked = append(w.masked, "LEAK HOLDINGS ...398")
}}

// moverLeakCalls are get_movers' calls of TestNoAccountNumberLeaks.
var moverLeakCalls = []leakCall{
	{tool: "get_movers", args: `{"index":"OPTION_ALL","detail":"full"}`},
}

// The planted movers show no account number, as a session's first call,
// before the server has read the numbers: the symbols that could hold one
// are null, while the option of the one whose strike is one names its
// contract, the strike a price, as get_option_chain lists its strike.
func TestMoversHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.SetMovers("OPTION_ALL", `{"screeners":[`+strings.Join(leakMovers(), ",")+`]}`)
	}))
	r := e.call("get_movers", `{"index":"OPTION_ALL"}`)
	if r.isError || strings.Contains(r.text, individual) || strings.Contains(r.text, options) || strings.Contains(r.text, unknownShort) {
		t.Fatalf("an account number in %s", r.text)
	}
	movers, order := moversOf(r)
	if !slices.Equal(order, []string{"LEAK", "-", "-", "-"}) || movers["LEAK"]["description"] != "LEAK HOLDINGS ...398" {
		t.Errorf("movers %q: %s", order, r.text)
	}
	// The last null symbol is the OCC symbol's, the least volume.
	if got := fmt.Sprint(movers["-"]["option"]); got != "map[expiration:2026-12-18 put_call:CALL root:LEAK strike:61803.398]" {
		t.Errorf("the option whose strike is an account number's digits: %s", got)
	}
}

// moverSizeCases are get_movers' cases of TestSizeCap: an option index of
// far more movers than Schwab's ten, of long descriptions, is cut to fit
// the cap and says so.
var moverSizeCases = []sizeCase{{name: "get_movers cut", opts: []envOption{withFake(func(f *schwabtest.Server) {
	var rows []string
	for i := range 400 {
		rows = append(rows, moverJSON(fmt.Sprintf("Z%03d", i), "Z NOTE "+strings.Repeat("LONG NAME ", 5), float64(1000-i), 5, 0.5,
			float64(1000-i)/10000, 1000000, 10, 0.1111))
	}
	f.SetMovers("OPTION_ALL", `{"screeners":[`+strings.Join(rows, ",")+`]}`)
})}, run: func(t *testing.T, e *env) {
	r := e.call("get_movers", `{"index":"OPTION_ALL"}`)
	if r.isError {
		t.Fatal(r.text)
	}
	_, order := moversOf(r)
	cut, _ := r.value["cut"].([]any)
	if len(order) == 0 || len(order) == 400 || len(cut) != 1 || !slices.Contains(r.warnings(), "list_cut") || order[0] != "Z000" {
		t.Errorf("%d movers, cut %v, warnings %v", len(order), cut, r.warnings())
	}
}}}
