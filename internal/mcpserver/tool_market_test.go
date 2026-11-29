package mcpserver

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// The market data tools' tests join the shared ones.
var _ = addToolCases(marketCases...) && addLeaks(marketPlantings, marketLeakCalls...) && addSizeCases(marketSizeCases...)

// The fixtures' quotes (schwabtest's quotes.json).
const (
	fixtureOption = "AAPL  261218C00200000"
)

// quotesOf returns the quotes of r, get_quotes' answer, by symbol, and
// their symbols in order.
func quotesOf(r result) (map[string]map[string]any, []string) {
	out := map[string]map[string]any{}
	var order []string
	qs, _ := r.value["quotes"].([]any)
	for _, q := range qs {
		m, _ := q.(map[string]any)
		out[fmt.Sprint(m["symbol"])] = m
		order = append(order, fmt.Sprint(m["symbol"]))
	}
	return out, order
}

// invalidOf returns the invalid symbols of r, get_quotes' answer.
func invalidOf(r result) []string {
	var out []string
	vs, _ := r.value["invalid"].([]any)
	for _, v := range vs {
		out = append(out, fmt.Sprint(v))
	}
	return out
}

// barsOf returns the bars of r, get_price_history's answer.
func barsOf(r result) []map[string]any {
	var out []map[string]any
	bs, _ := r.value["bars"].([]any)
	for _, b := range bs {
		m, _ := b.(map[string]any)
		out = append(out, m)
	}
	return out
}

// marketCases are the market data tools' cases of TestToolsEmptyAndFull.
var marketCases = []toolCase{
	{tool: "get_quotes", name: "empty", args: `{"symbols":["zqzqz"]}`, check: func(t *testing.T, e *env, r result) {
		if qs, _ := quotesOf(r); len(qs) != 0 || !slices.Equal(invalidOf(r), []string{"ZQZQZ"}) || len(r.warnings()) != 0 ||
			r.value["next_cursor"] != nil {
			t.Errorf("a symbol that Schwab does not know: %s", r.text)
		}
		reqs := e.fake.Requests()
		if last := reqs[len(reqs)-1]; last.Route != schwabtest.QuotesRoute || last.Query != "symbols=ZQZQZ" {
			t.Errorf("asked %s?%s", last.Route, last.Query)
		}
	}},
	{
		tool: "get_quotes", name: "full", args: `{"symbols":["aapl","SPY","` + fixtureOption + `","$SPX","SWPPX","/ES","EUR/USD","ZQZQZ","spy"],"detail":"full"}`,
		check: func(t *testing.T, _ *env, r result) {
			qs, order := quotesOf(r)
			if want := []string{"AAPL", "SPY", fixtureOption, "$SPX", "SWPPX", "/ESZ26", "EUR/USD"}; !slices.Equal(order, want) {
				t.Fatalf("quotes %v, want %v in the order asked, each once", order, want)
			}
			if !slices.Equal(invalidOf(r), []string{"ZQZQZ"}) {
				t.Errorf("invalid %v", invalidOf(r))
			}
			if qs["/ESZ26"]["asked"] != "/ES" || qs["AAPL"]["asked"] != nil {
				t.Errorf("a future asked by its root: %v; a stock: %v", qs["/ESZ26"]["asked"], qs["AAPL"]["asked"])
			}
			o, _ := qs[fixtureOption]["option"].(map[string]any)
			if o == nil || o["put_call"] != "CALL" || o["strike"] != 200.0 || o["expiration"] != "2026-12-18" || o["underlying"] != "AAPL" {
				t.Errorf("the option: %v", o)
			}
			if qs["AAPL"]["option"] != nil {
				t.Errorf("a stock's option: %v", qs["AAPL"]["option"])
			}
			d, _ := qs["AAPL"]["detail"].(map[string]any)
			if d == nil || d["fundamentals"] == nil || d["regular"] == nil || d["reference"] == nil {
				t.Errorf("AAPL's detail: %v", d)
			}
			if d, _ := qs["$SPX"]["detail"].(map[string]any); d == nil || d["fundamentals"] != nil {
				t.Errorf("an index's fundamentals, all zeros, are left out: %v", d)
			}
			if d, _ := qs["/ESZ26"]["detail"].(map[string]any); d == nil || d["future"] == nil {
				t.Errorf("a future's detail: %v", d)
			}
		},
	},
	{tool: "get_quotes", name: "bad_symbol", args: `{"symbols":["29470135"]}`, check: func(t *testing.T, e *env, r result) {
		if !r.isError || !strings.Contains(r.text, "[bad_argument]") || strings.Contains(r.text, "29470135") {
			t.Errorf("an account number as a symbol: %s", r.text)
		}
		for _, req := range e.fake.Requests() {
			if req.Route == schwabtest.QuotesRoute {
				t.Errorf("asked Schwab for %s", req.Query)
			}
		}
	}},
	{tool: "get_quotes", name: "pages", args: `{"symbols":["AAPL","SPY","$SPX"],"limit":2}`, check: func(t *testing.T, e *env, r result) {
		if _, order := quotesOf(r); !slices.Equal(order, []string{"AAPL", "SPY"}) || r.value["next_cursor"] == nil {
			t.Fatalf("the first page: %s", r.text)
		}
		next := e.call("get_quotes", map[string]any{"symbols": []string{"AAPL", "SPY", "$SPX"}, "limit": 2, "cursor": r.value["next_cursor"]})
		if _, order := quotesOf(next); !slices.Equal(order, []string{"$SPX"}) || next.value["next_cursor"] != nil {
			t.Errorf("the second page: %s", next.text)
		}
		var asked []string
		for _, req := range e.fake.Requests() {
			if req.Route == schwabtest.QuotesRoute {
				asked = append(asked, req.Query)
			}
		}
		if want := []string{"symbols=AAPL%2CSPY", "symbols=%24SPX"}; !slices.Equal(asked, want) {
			t.Errorf("asked %v, want each page's own symbols, %v", asked, want)
		}
		other := e.call("get_quotes", map[string]any{"symbols": []string{"AAPL", "SPY"}, "limit": 2, "cursor": r.value["next_cursor"]})
		if !other.isError || !strings.Contains(other.text, "[bad_cursor]") {
			t.Errorf("a cursor of other symbols: %s", other.text)
		}
	}},
	{tool: "get_price_history", name: "empty", args: `{"symbol":"ZQZQZ"}`, check: func(t *testing.T, e *env, r result) {
		s, _ := r.value["summary"].(map[string]any)
		if len(barsOf(r)) != 0 || s["bars"] != 0.0 || !slices.Equal(r.warnings(), []string{"no_bars"}) {
			t.Errorf("a symbol without history: %s", r.text)
		}
		if r.value["from"] != "2026-08-14" || r.value["to"] != "2026-11-13" || r.value["interval"] != "day" {
			t.Errorf("the defaults: %v to %v, %v", r.value["from"], r.value["to"], r.value["interval"])
		}
		reqs := e.fake.Requests()
		q := reqs[len(reqs)-1].Query
		for _, want := range []string{"frequencyType=daily", "needPreviousClose=true", "symbol=ZQZQZ"} {
			if !strings.Contains(q, want) {
				t.Errorf("asked %s, without %s", q, want)
			}
		}
	}},
	{tool: "get_price_history", name: "full", args: `{"symbol":"aapl","from":"2026-11-02","to":"2026-11-13"}`, check: func(t *testing.T, _ *env, r result) {
		bars := barsOf(r)
		s, _ := r.value["summary"].(map[string]any)
		if len(bars) != 10 || s["bars"] != 10.0 || s["first"] != "2026-11-02" || s["last"] != "2026-11-13" {
			t.Fatalf("ten sessions: %d bars, summary %v", len(bars), s)
		}
		if bars[0]["date"] != "2026-11-02" || bars[0]["time"] != nil || bars[0]["volume"] == nil {
			t.Errorf("a day's bar: %v", bars[0])
		}
		if s["prev_close"] == nil || s["prev_close_date"] != "2026-10-30" || s["change_from"] != "prev_close" {
			t.Errorf("the close before: %v", s)
		}
	}},
	{tool: "get_price_history", name: "minutes", args: `{"symbol":"SPY","interval":"30m","from":"2026-11-13"}`, check: func(t *testing.T, _ *env, r result) {
		bars := barsOf(r)
		if len(bars) != 13 || bars[0]["time"] != "2026-11-13T09:30:00-05:00" || bars[0]["date"] != nil {
			t.Errorf("a session's 30-minute bars: %d, %v", len(bars), bars)
		}
	}},
	{
		tool: "get_price_history", name: "index", args: `{"symbol":"$SPX","interval":"week","from":"2026-10-01","to":"2026-10-31"}`,
		check: func(t *testing.T, _ *env, r result) {
			bars := barsOf(r)
			// A week is kept when its Monday is on or after the first day.
			if len(bars) != 4 || bars[0]["date"] != "2026-10-05" || bars[0]["volume"] != nil {
				t.Errorf("an index's weeks, on their Mondays, without volume: %v", bars)
			}
			if s := r.value["summary"].(map[string]any); s["volume"] != nil {
				t.Errorf("an index's volume: %v", s["volume"])
			}
		},
	},
	{tool: "get_price_history", name: "too_long", args: `{"symbol":"SPY","interval":"1m","from":"2026-11-01"}`, check: func(t *testing.T, _ *env, r result) {
		if !r.isError || !strings.Contains(r.text, "[bad_argument]") {
			t.Errorf("13 days of 1-minute bars: %s", r.text)
		}
	}},
	{
		tool: "get_price_history", name: "too_long_extended", args: `{"symbol":"SPY","interval":"1m","from":"2026-11-12","extended_hours":true}`,
		check: func(t *testing.T, _ *env, r result) {
			if !r.isError || !strings.Contains(r.text, "[bad_argument]") || !strings.Contains(r.text, "extended hours") {
				t.Errorf("2 days of 1-minute bars round the clock: %s", r.text)
			}
		},
	},
	{tool: "get_price_history", name: "weekend", args: `{"symbol":"SPY","from":"2026-11-07","to":"2026-11-08"}`, check: func(t *testing.T, _ *env, r result) {
		if len(barsOf(r)) != 0 || !slices.Equal(r.warnings(), []string{"no_bars"}) || !strings.Contains(r.text, "hold no NYSE session") {
			t.Errorf("a weekend: %s", r.text)
		}
	}},
	{
		tool: "get_price_history", name: "retention", args: `{"symbol":"SPY","interval":"5m","from":"2026-02-10","to":"2026-03-11"}`,
		check: func(t *testing.T, _ *env, r result) {
			if r.value["complete"] != false || !slices.Contains(r.warnings(), "partial") {
				t.Errorf("a window that starts before Schwab's 5-minute bars: complete %v, warnings %v", r.value["complete"], r.warnings())
			}
		},
	},
	{tool: "get_price_history", name: "forming", args: `{"symbol":"SPY","from":"2026-11-09"}`, check: func(t *testing.T, _ *env, r result) {
		if bars := barsOf(r); len(bars) != 5 || bars[4]["date"] != "2026-11-13" || !slices.Equal(r.warnings(), []string{"forming_bar"}) {
			t.Errorf("today's day bar may still change: %s", r.text)
		}
	}},
	{tool: "get_quotes", name: "future_root", opts: []envOption{withFake(func(f *schwabtest.Server) {
		f.SetQuotes(`{"assetMainType":"FUTURE","symbol":"/ESH27","realtime":true,"ssid":73281844,"quote":{"closePrice":7350.0,` +
			`"netChange":10.0,"securityStatus":"Normal","tradeTime":1763066399000,"lastPrice":7360.0},"reference":{"description":` +
			`"E-mini S&P 500 Index Futures,Mar-2027,ETH","exchange":"@","exchangeName":"XCME","product":"/ES","futureIsActive":false}}`)
	})}, args: `{"symbols":["/ESH27","/ES"]}`, check: func(t *testing.T, _ *env, r result) {
		qs, order := quotesOf(r)
		if !slices.Equal(order, []string{"/ESH27", "/ESZ26"}) || qs["/ESZ26"]["asked"] != "/ES" || qs["/ESH27"]["asked"] != nil {
			t.Errorf("a root beside another contract of it: %s", r.text)
		}
	}},
}

// A symbol that could hold an account number is refused before anything
// is sent to Schwab, and never echoed: digits in a run or in groups, and an
// OCC strike that is an account number, even as a session's first call.
func TestQuoteSymbolsHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ tool, args string }{
		{"get_quotes", `{"symbols":["AAPL","ACCT29470135"]}`},
		{"get_quotes", `{"symbols":["ACCT 2947 0135"]}`},
		{"get_quotes", `{"symbols":["ACCT 2947-0135"]}`},
		{"get_quotes", `{"symbols":["AAPL  261218C29470135"]}`},
		{"get_quotes", `{"symbols":["AAPL12345678 261218C00200000"]}`},
		{"get_price_history", `{"symbol":"ACCT29470135"}`},
		{"get_price_history", `{"symbol":"AAPL  261218C29470135"}`},
	} {
		e := newEnv(t)
		r := e.call(tc.tool, tc.args)
		if !r.isError || !strings.HasPrefix(r.text, "[bad_argument]") || strings.Contains(r.text, "2947") || strings.Contains(r.text, "0135") {
			t.Errorf("%s %s: %s", tc.tool, tc.args, r.text)
		}
		for _, req := range e.fake.Requests() {
			if req.Route == schwabtest.QuotesRoute || req.Route == schwabtest.PriceHistoryRoute {
				t.Errorf("%s %s asked Schwab %s", tc.tool, tc.args, req.Query)
			}
		}
	}
	// An OCC symbol whose strike is no account number is quoted.
	e := newEnv(t)
	if r := e.call("get_quotes", `{"symbols":["`+fixtureOption+`"]}`); r.isError {
		t.Errorf("an OCC symbol: %s", r.text)
	}
}

// What Schwab sends in a quote is checked as the other market data tools
// check it, as a session's first call, before the server has read the
// numbers: Schwab's symbol that could hold an account number gives way to
// the one asked, which the warning delayed names; a root or a code that
// could hold one is null, while a code of a sign stays; and a CUSIP of a
// known number and its check digit is null, as search_instruments shows it.
func TestQuotesHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	body := `{"AAPL":{"assetMainType":"OPTION","assetSubType":"X` + unknownShort + `","symbol":"ACCT ` + individual + `",` +
		`"realtime":false,"quote":{"closePrice":10.0,"netChange":1.0,"securityStatus":"S` + individual + `",` +
		`"tradeTime":1763066399000,"lastPrice":11.0,"bidMICId":"V` + individual + `"},"reference":{"description":"APPLE",` +
		`"exchange":"E` + individual + `","exchangeName":"NASDAQ","cusip":"` + individual + `4","underlying":"U` + individual + `",` +
		`"contractType":"C","exerciseType":"X` + unknownShort + `"}},` +
		`"/ES":{"assetMainType":"FUTURE","symbol":"/ES` + unknownShort + `","realtime":true,"quote":{"closePrice":7350.0,` +
		`"securityStatus":"Normal","tradeTime":1763066399000,"lastPrice":7360.0},"reference":{"description":"E-MINI",` +
		`"exchange":"@","exchangeName":"XCME","product":"/E` + individual + `","futurePriceFormat":"D` + unknownShort + `"}}}`
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.QuotesRoute, schwabtest.Answer(http.StatusOK, body, "Content-Type", "application/json"))
	}))
	r := e.call("get_quotes", `{"symbols":["AAPL","/ES"],"detail":"full"}`)
	if r.isError || strings.Contains(r.text, individual) || strings.Contains(r.text, unknownShort) {
		t.Fatalf("an account number in %s", r.text)
	}
	e.assertClean()
	qs, order := quotesOf(r)
	if !slices.Equal(order, []string{"AAPL", "/ES"}) || qs["AAPL"]["asked"] != nil || qs["/ES"]["asked"] != nil {
		t.Fatalf("Schwab's symbols give way to those asked: %s", r.text)
	}
	if !strings.Contains(r.text, "not real-time ones, of AAPL.") {
		t.Errorf("the warning delayed: %v", r.value["warnings"])
	}
	d, _ := qs["AAPL"]["detail"].(map[string]any)
	ref, _ := d["reference"].(map[string]any)
	o, _ := qs["AAPL"]["option"].(map[string]any)
	do, _ := d["option"].(map[string]any)
	if qs["AAPL"]["sub_type"] != nil || qs["AAPL"]["status"] != nil || o["underlying"] != nil || d["bid_venue"] != nil ||
		ref["cusip"] != nil || ref["exchange"] != nil || do["exercise_type"] != nil {
		t.Errorf("the option's codes, root and CUSIP: %s", r.text)
	}
	fd, _ := qs["/ES"]["detail"].(map[string]any)
	fu, _ := fd["future"].(map[string]any)
	fref, _ := fd["reference"].(map[string]any)
	if fu["product"] != nil || fu["price_format"] != nil || fref["exchange"] != "@" || qs["/ES"]["status"] != "Normal" {
		t.Errorf("the future's root and codes: %s", r.text)
	}
}

// A key of Schwab's answer of quotes that a problem names is written as a
// question mark when it could hold an account number, as a session's
// first call, which reads no directory, and whether the server knows the
// number or not; an asked symbol, the errors entry and a future's
// contract are named.
func TestQuoteAnswerKeysHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	aapl := `"AAPL":{"assetMainType":"EQUITY","symbol":"AAPL","realtime":true,"quote":{"closePrice":10,"netChange":1,` +
		`"securityStatus":"Normal","tradeTime":1763066399000,"lastPrice":11}}`
	for _, tc := range []struct{ body, want string }{
		{`{` + aapl + `,"` + individual + `":1}`, "(?: Schwab sent a number"},
		{`{` + aapl + `,"ACCT ` + unknownShort + `":1}`, "(?: Schwab sent a number"},
		{`{` + aapl + `,"2947 0135":1}`, "(?: Schwab sent a number"},
		{`{` + aapl + `,"AAPL  261218C` + individual + `":1}`, "(?: Schwab sent a number"},
		{`{` + aapl + `,"` + individual + `":{},"` + individual + `":{}}`, "(?: Schwab sent it more than once"},
		{`{` + aapl + `,"aapl":1}`, "(AAPL: Schwab sent a number"},
		{`{` + aapl + `,"/ESZ26":1}`, "(/ESZ26: Schwab sent a number"},
		{`{` + aapl + `,"errors":{"invalidSymbols":1}}`, "(errors.invalidSymbols: Schwab sent a number"},
	} {
		e := newEnv(t, withFake(func(f *schwabtest.Server) {
			f.Override(schwabtest.QuotesRoute, schwabtest.Answer(http.StatusOK, tc.body, "Content-Type", "application/json"))
		}))
		r := e.call("get_quotes", `{"symbols":["AAPL"]}`)
		if r.isError || !strings.Contains(r.text, tc.want) {
			t.Errorf("%s: want %q in %s", tc.body, tc.want, r.text)
		}
		for _, n := range []string{"2947", "0135", unknownShort} {
			if strings.Contains(r.text, n) {
				t.Errorf("%s: the answer shows %s: %s", tc.body, n, r.text)
			}
		}
		e.assertClean()
	}
}

// The warnings of a page of get_quotes name only the page's symbols: a
// delayed quote that the page's bytes left for the next page is warned of
// there.
func TestQuoteWarningsArePerPage(t *testing.T) {
	t.Parallel()
	var qs, symbols []string
	for i := range 12 {
		realtime := i != 11
		qs = append(qs, fmt.Sprintf(`{"assetMainType":"EQUITY","symbol":"W%02d","realtime":%t,"quote":{"closePrice":10.0,`+
			`"netChange":0.5,"securityStatus":"Normal","tradeTime":1763066399000,"lastPrice":10.5},"reference":{"description":`+
			`"%s","exchange":"N","exchangeName":"NYSE"},"fundamental":{"avg10DaysVolume":1.0,"avg1YearVolume":1.0,`+
			`"divAmount":0.0,"divFreq":0,"divPayAmount":0.0,"divYield":0.0,"eps":1.0,"fundLeverageFactor":0.0,"peRatio":10.0}}`,
			i, realtime, strings.Repeat("A LONG NAME ", 150)))
		symbols = append(symbols, fmt.Sprintf("W%02d", i))
	}
	e := newEnv(t, withFake(func(f *schwabtest.Server) { f.SetQuotes(qs...) }))
	args := map[string]any{"symbols": symbols, "detail": "full"}
	for page := 0; ; page++ {
		r := e.call("get_quotes", args)
		if r.isError {
			t.Fatal(r.text)
		}
		_, order := quotesOf(r)
		if delayed := slices.Contains(r.warnings(), "delayed"); delayed != slices.Contains(order, "W11") {
			t.Errorf("page %d holds %v and warns %v", page, order, r.warnings())
		}
		if r.value["next_cursor"] == nil {
			if page == 0 {
				t.Fatal("one page held every row, so nothing was left for the next")
			}
			break
		}
		args["cursor"] = r.value["next_cursor"]
	}
}

// A fund's fundamentals in a quote are the fund's, as search_instruments
// warns: SPY's, as reported for 2026-04-02, have a P/E of 6.576 on EPS
// "aggregated for ETFs", and a leverage factor of 100 for 1x, shown as 1.
func TestQuoteFundFigures(t *testing.T) {
	t.Parallel()
	funds := `"fundamental":{"avg10DaysVolume":114659923,"avg1YearVolume":71517269,"divAmount":7.188,"divFreq":4,` +
		`"divPayAmount":1.797,"divYield":1.097,"eps":99.73,"fundLeverageFactor":100.0,"peRatio":6.576,"sharesOutstanding":997132116}`
	quote := `"quote":{"closePrice":655.24,"netChange":0.68,"securityStatus":"Normal","tradeTime":1775174398360,"lastPrice":655.92}`
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.SetQuotes(
			`{"assetMainType":"EQUITY","assetSubType":"ETF","symbol":"SPY","realtime":true,`+quote+`,`+funds+`}`,
			`{"assetMainType":"EQUITY","assetSubType":"COE","symbol":"KMI","realtime":true,`+quote+`,`+
				strings.NewReplacer(`"fundLeverageFactor":100.0`, `"fundLeverageFactor":0.0`).Replace(funds)+`}`)
	}))
	r := e.call("get_quotes", `{"symbols":["SPY","KMI"],"detail":"full"}`)
	if r.isError {
		t.Fatal(r.text)
	}
	if !slices.Equal(r.warnings(), []string{"fund_figures"}) || !strings.Contains(r.text, "The fundamentals of SPY are a fund's") ||
		strings.Contains(r.text, "KMI are a fund's") {
		t.Errorf("warnings %v: %s", r.warnings(), r.text)
	}
	qs, _ := quotesOf(r)
	d, _ := qs["SPY"]["detail"].(map[string]any)
	if f, _ := d["fundamentals"].(map[string]any); f == nil || hasKey(f, "fund_leverage_factor") || f["pe_ratio"] != 6.576 {
		t.Errorf("SPY's fundamentals: %v", d["fundamentals"])
	}
	// Compact shows no fundamentals, so it warns of none.
	if r := e.call("get_quotes", `{"symbols":["SPY"]}`); r.isError || len(r.warnings()) != 0 {
		t.Errorf("compact: %s", r.text)
	}
}

// marketPlantings plant account numbers where a quote holds text from
// outside: a security's name, an option's deliverables and an exchange's
// name.
var marketPlantings = []func(t *testing.T, w *leakWorld){func(_ *testing.T, w *leakWorld) {
	w.opts = append(w.opts, withFake(func(f *schwabtest.Server) {
		f.SetQuotes(`{"assetMainType":"OPTION","symbol":"LEAK  261218C00050000","realtime":true,"ssid":` + individual + `,` +
			`"quote":{"closePrice":1.5,"netChange":0.1,"securityStatus":"Normal","tradeTime":0,"lastPrice":1.6},` +
			`"reference":{"description":"LEAK FUND ` + options + `","exchange":"O","exchangeName":"OPR ` + individual + `",` +
			`"contractType":"C","strikePrice":50.0,"expirationYear":2026,"expirationMonth":12,"expirationDay":18,` +
			`"multiplier":100.0,"underlying":"LEAK","deliverables":"100 LEAK for ` + individual + `"}}`)
	}))
	w.masked = append(w.masked, "LEAK FUND ...398", "100 LEAK for ...135")
	w.sides = append(w.sides, leakSide{
		// An app without the Market Data product: every market data request
		// answers 401, with a working login.
		name: "Schwab refuses market data",
		opts: func(string) []envOption {
			return []envOption{withFake(func(f *schwabtest.Server) {
				f.Override(schwabtest.QuotesRoute, schwabtest.NotAuthorized)
				f.Override(schwabtest.PriceHistoryRoute, schwabtest.NotAuthorized)
			})}
		},
		calls: []leakCall{
			{tool: "get_quotes", args: `{"symbols":["AAPL"]}`},
			{tool: "get_price_history", args: `{"symbol":"AAPL"}`},
		},
	})
}}

// marketLeakCalls are the market data tools' calls of
// TestNoAccountNumberLeaks.
var marketLeakCalls = []leakCall{
	{tool: "get_quotes", args: `{"symbols":["AAPL  261218C61803398"]}`},
	{tool: "get_quotes", args: `{"symbols":["LEAK  261218C00050000","61803398","AAPL"],"detail":"full"}`},
	{tool: "get_quotes", args: `{"symbols":["LEAK  261218C00050000","AAPL"],"detail":"full"}`},
	{tool: "get_price_history", args: `{"symbol":"29470135"}`},
}

// marketSizeCases are the market data tools' cases of TestSizeCap: 500
// quotes in full detail, and a day of 1-minute bars with extended hours,
// page within the budget and lose nothing.
var marketSizeCases = []sizeCase{{name: "get_quotes of 500 symbols", opts: []envOption{withFake(func(f *schwabtest.Server) {
	var qs []string
	for i := range 500 {
		qs = append(qs, fmt.Sprintf(`{"assetMainType":"EQUITY","assetSubType":"COE","quoteType":"NBBO","realtime":true,`+
			`"ssid":%d,"symbol":"S%03d","quote":{"closePrice":10.5,"netChange":0.25,"securityStatus":"Normal",`+
			`"tradeTime":1763066399000,"lastPrice":10.75,"bidPrice":10.74,"askPrice":10.76,"mark":10.75,"openPrice":10.5,`+
			`"highPrice":10.9,"lowPrice":10.4,"totalVolume":1234567,"quoteTime":1763066399000,"bidSize":100,"askSize":200,`+
			`"lastSize":50,"52WeekHigh":12.5,"52WeekLow":8.25,"netPercentChange":2.38},"reference":{"description":`+
			`"STOCK NUMBER %03d INCORPORATED","exchange":"N","exchangeName":"NYSE","cusip":"S%08d"},"fundamental":{`+
			`"avg10DaysVolume":1.5E6,"avg1YearVolume":1.25E6,"divAmount":0.5,"divFreq":4,"divPayAmount":0.125,`+
			`"divYield":1.2,"eps":1.5,"fundLeverageFactor":0.0,"peRatio":7.1,"divExDate":"2026-11-05T00:00:00Z"}}`,
			1000+i, i, i, i))
	}
	f.SetQuotes(qs...)
})}, run: func(t *testing.T, e *env) {
	var symbols []string
	for i := range 500 {
		symbols = append(symbols, fmt.Sprintf("S%03d", i))
	}
	args := map[string]any{"symbols": symbols, "detail": "full"}
	var seen []string
	for page := 0; ; page++ {
		r := e.call("get_quotes", args)
		if r.isError {
			t.Fatal(r.text)
		}
		_, order := quotesOf(r)
		if len(order) == 0 {
			t.Fatalf("page %d holds no quote", page)
		}
		seen = append(seen, order...)
		if r.value["next_cursor"] == nil {
			break
		}
		args["cursor"] = r.value["next_cursor"]
	}
	if !slices.Equal(seen, symbols) {
		t.Errorf("the pages hold %d quotes, want the 500 in order", len(seen))
	}
}}, {name: "get_price_history pages", run: func(t *testing.T, e *env) {
	args := map[string]any{"symbol": "SPY", "interval": "1m", "from": "2026-11-12", "to": "2026-11-12", "extended_hours": true}
	n, total := 0, -1.0
	var last string
	for page := 0; ; page++ {
		r := e.call("get_price_history", args)
		if r.isError {
			t.Fatal(r.text)
		}
		bars := barsOf(r)
		if len(bars) == 0 {
			t.Fatalf("page %d holds no bar", page)
		}
		if s := r.value["summary"].(map[string]any); total < 0 {
			total = s["bars"].(float64)
		} else if s["bars"] != total {
			t.Errorf("page %d's summary counts %v bars, the first's %v", page, s["bars"], total)
		}
		for _, b := range bars {
			if tm := fmt.Sprint(b["time"]); tm <= last {
				t.Fatalf("bar %s after %s", tm, last)
			} else {
				last = tm
			}
		}
		n += len(bars)
		if r.value["next_cursor"] == nil {
			break
		}
		args["cursor"] = r.value["next_cursor"]
	}
	// Round the clock: from 20:00 the evening before.
	if float64(n) != total || n != 24*60 {
		t.Errorf("the pages hold %d bars, the summary %v, want %d", n, total, 24*60)
	}
}}}

// A quote whose figures could not be read shows them null, and says so;
// 0 where Schwab has no price is null, and so is the change of a quote
// without a trade; and a delayed quote says so.
func TestQuoteFigures(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.SetQuotes(`{"assetMainType":"EQUITY","symbol":"XYZ","realtime":false,"quoteType":"NFL",`+
			`"quote":{"closePrice":10.0,"netChange":0.0,"securityStatus":"Normal","tradeTime":0,"lastPrice":"x",`+
			`"bidPrice":0.0,"askPrice":10.5,"totalVolume":0}}`,
			`{"assetMainType":"OPTION","symbol":"XYZ   261218P00010000","realtime":true,`+
				`"quote":{"closePrice":0.5,"netChange":-0.1,"securityStatus":"Normal","tradeTime":1763066399000,`+
				`"delta":-999.0,"volatility":42.5,"openInterest":12}}`)
	}))
	r := e.call("get_quotes", `{"symbols":["XYZ","XYZ   261218P00010000"]}`)
	qs, _ := quotesOf(r)
	x := qs["XYZ"]
	if x["last"] != nil || x["bid"] != nil || x["ask"] != 10.5 || x["change"] != nil || x["volume"] != 0.0 ||
		x["trade_time"] != nil || x["delayed"] != true {
		t.Errorf("XYZ: %v", x)
	}
	if w := r.warnings(); !slices.Contains(w, "delayed") || !slices.Contains(w, "problems") {
		t.Errorf("warnings %v", w)
	}
	o, _ := qs["XYZ   261218P00010000"]["option"].(map[string]any)
	if o == nil || o["delta"] != nil || o["iv"] != 42.5 || o["put_call"] != "PUT" || o["strike"] != 10.0 ||
		o["expiration"] != "2026-12-18" || o["underlying"] != "XYZ" {
		t.Errorf("an option without its reference block: %v", o)
	}
}

// An option without a previous close, as a new strike, whose mark change
// Schwab sends as the whole mark, has no change; and Schwab's -999 for a
// model value it has none of, beside its -999 volatility, is null, as
// get_option_chain shows them.
func TestQuoteOptionPlaceholders(t *testing.T) {
	t.Parallel()
	const fresh, unmodeled = "XYZ   261218C00100000", "XYZ   261218C00050000"
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.SetQuotes(`{"assetMainType":"OPTION","symbol":"`+fresh+`","realtime":true,`+
			`"quote":{"closePrice":0.0,"netChange":0.0,"netPercentChange":0.0,"securityStatus":"Normal","tradeTime":0,`+
			`"bidPrice":71.6,"askPrice":72.5,"mark":72.05,"markChange":72.05,"markPercentChange":0.0,"lastPrice":0.0,`+
			`"quoteTime":1763066399000,"volatility":99.899,"delta":1.0,"theoreticalOptionValue":73.167,"timeValue":0.26}}`,
			`{"assetMainType":"OPTION","symbol":"`+unmodeled+`","realtime":true,`+
				`"quote":{"closePrice":9.06,"netChange":0.68,"securityStatus":"Normal","tradeTime":1763066399000,`+
				`"bidPrice":9.62,"askPrice":9.81,"mark":9.715,"markChange":0.655,"markPercentChange":7.23,"lastPrice":9.74,`+
				`"quoteTime":1763066399000,"volatility":-999.0,"delta":1.0,"theoreticalOptionValue":-999.0,"timeValue":0.04}}`)
	}))
	r := e.call("get_quotes", `{"symbols":["`+fresh+`","`+unmodeled+`"],"detail":"full"}`)
	qs, _ := quotesOf(r)
	x := qs[fresh]
	d, _ := x["detail"].(map[string]any)
	if x["change"] != nil || x["change_pct"] != nil || x["prev_close"] != nil || x["mark"] != 72.05 || d == nil ||
		d["mark_change"] != nil || d["mark_change_pct"] != nil {
		t.Errorf("an option without a previous close: %v", x)
	}
	if o, _ := d["option"].(map[string]any); o == nil || o["theoretical_value"] != 73.167 {
		t.Errorf("%s's option detail: %v", fresh, d["option"])
	}
	y := qs[unmodeled]
	d, _ = y["detail"].(map[string]any)
	o, _ := y["option"].(map[string]any)
	if y["change"] != 0.655 || y["change_pct"] != 7.23 || y["prev_close"] != 9.06 || o == nil || o["iv"] != nil ||
		d == nil || d["mark_change"] != 0.655 {
		t.Errorf("an option without a volatility: %v", y)
	}
	if od, _ := d["option"].(map[string]any); od == nil || od["theoretical_value"] != nil || od["time_value"] != 0.04 {
		t.Errorf("%s's option detail: %v", unmodeled, d["option"])
	}
}

// A stock whose last trade came after its regular block's, as NVDA's at
// 19:59 on 2025-01-30 in a capture, shows a last price and change at an
// extended-hours price, here of the opposite sign to the session's, and
// is warned of, extended_hours; one whose last trade is the session's is
// not.
func TestQuoteExtendedHours(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.SetQuotes(`{"assetMainType":"EQUITY","symbol":"NVDA","realtime":true,"quote":{"closePrice":123.7,`+
			`"lastPrice":123.2291,"netChange":-0.4709,"netPercentChange":-0.38067906,"securityStatus":"Normal",`+
			`"tradeTime":1738285199788},"regular":{"regularMarketLastPrice":124.65,"regularMarketLastSize":100,`+
			`"regularMarketNetChange":0.95,"regularMarketPercentChange":0.76798707,"regularMarketTradeTime":1738270801089}}`,
			`{"assetMainType":"EQUITY","symbol":"XYZ","realtime":true,"quote":{"closePrice":10.0,"lastPrice":10.5,`+
				`"netChange":0.5,"netPercentChange":5.0,"securityStatus":"Normal","tradeTime":1738270800000},`+
				`"regular":{"regularMarketLastPrice":10.5,"regularMarketLastSize":100,"regularMarketNetChange":0.5,`+
				`"regularMarketPercentChange":5.0,"regularMarketTradeTime":1738270800000}}`)
	}))
	r := e.call("get_quotes", `{"symbols":["NVDA","XYZ"]}`)
	qs, _ := quotesOf(r)
	if qs["NVDA"]["last"] != 123.2291 || qs["NVDA"]["change"] != -0.4709 {
		t.Errorf("NVDA: %v", qs["NVDA"])
	}
	var messages []string
	ws, _ := r.value["warnings"].([]any)
	for _, w := range ws {
		if m, _ := w.(map[string]any); m["code"] == "extended_hours" {
			messages = append(messages, fmt.Sprint(m["message"]))
		}
	}
	if len(messages) != 1 || !strings.Contains(messages[0], "of NVDA are") || strings.Contains(messages[0], "XYZ") {
		t.Errorf("extended_hours %q: %s", messages, r.text)
	}
	if r := e.call("get_quotes", `{"symbols":["XYZ"]}`); slices.Contains(r.warnings(), "extended_hours") {
		t.Errorf("a last trade of the session: %s", r.text)
	}
}

// A 401 to market data, with a login that works, is market_data_not_enabled,
// and an account tool still answers.
func TestMarketDataNotEnabled(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.QuotesRoute, schwabtest.NotAuthorized)
	}))
	if r := e.call("get_quotes", `{"symbols":["AAPL"]}`); !r.isError || !strings.HasPrefix(r.text, "[market_data_not_enabled]") ||
		!strings.Contains(r.text, "Market Data") {
		t.Errorf("a 401 to quotes: %s", r.text)
	}
	if r := e.call("list_accounts", `{}`); r.isError {
		t.Errorf("list_accounts: %s", r.text)
	}
	e2 := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.QuotesRoute, schwabtest.Answer(http.StatusInternalServerError, "\n  \n"))
	}))
	if r := e2.call("get_quotes", `{"symbols":["AAPL"]}`); !r.isError || !strings.HasPrefix(r.text, "[schwab_unavailable]") {
		t.Errorf("a 500 of white space: %s", r.text)
	}
}

// hasKey reports whether m has the key k, null or not.
func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}
