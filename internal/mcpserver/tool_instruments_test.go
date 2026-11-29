package mcpserver

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// search_instruments' tests join the shared ones.
var _ = addToolCases(instrumentCases...) && addLeaks(instrumentPlantings, instrumentLeakCalls...) &&
	addSizeCases(instrumentSizeCases...)

// rowsOf returns the instruments of r, search_instruments' answer, by
// symbol, "-" for null, and their symbols in order.
func rowsOf(r result) (map[string]map[string]any, []string) {
	out := map[string]map[string]any{}
	var order []string
	rs, _ := r.value["instruments"].([]any)
	for _, row := range rs {
		m, _ := row.(map[string]any)
		symbol := "-"
		if s, ok := m["symbol"].(string); ok {
			symbol = s
		}
		out[symbol] = m
		order = append(order, symbol)
	}
	return out, order
}

// fundsOf returns the fundamentals of a row, or nil.
func fundsOf(row map[string]any) map[string]any {
	f, _ := row["fundamentals"].(map[string]any)
	return f
}

// instrumentCases are search_instruments' cases of TestToolsEmptyAndFull.
var instrumentCases = []toolCase{
	{tool: "search_instruments", name: "empty", args: `{"query":"zqzqz"}`, check: func(t *testing.T, e *env, r result) {
		if _, order := rowsOf(r); len(order) != 0 || fmt.Sprint(r.value["invalid"]) != "[ZQZQZ]" || r.value["total"] != nil ||
			len(r.warnings()) != 0 || r.value["next_cursor"] != nil || r.value["by"] != "symbol" {
			t.Errorf("a symbol that Schwab does not know: %s", r.text)
		}
		if q := lastQuery(t, e, schwabtest.InstrumentsRoute); q.Encode() != "projection=symbol-search&symbol=ZQZQZ" {
			t.Errorf("asked %s", q.Encode())
		}
	}},
	{
		tool: "search_instruments", name: "full",
		args: `{"query":"aapl,SPY,AAPL  261218C00200000,$SPX,swppx,/ES,EUR/USD,ZQZQZ,spy","fundamentals":true,"detail":"full"}`,
		check: func(t *testing.T, e *env, r result) {
			rows, order := rowsOf(r)
			if want := []string{"AAPL", "SPY", "AAPL  261218C00200000", "$SPX", "SWPPX", "/ESZ26:XCME", "EUR/USD"}; !slices.Equal(order, want) {
				t.Fatalf("rows %q, want %q in the order asked, each once", order, want)
			}
			if fmt.Sprint(r.value["invalid"]) != "[ZQZQZ]" || !slices.Equal(r.warnings(), []string{"fund_figures"}) ||
				!strings.Contains(r.text, "The fundamentals of SPY are a fund's") {
				t.Errorf("invalid %v, warnings %v", r.value["invalid"], r.warnings())
			}
			if rows["/ESZ26:XCME"]["asked"] != "/ES" || rows["AAPL"]["asked"] != nil || rows["$SPX"]["cusip"] != nil {
				t.Errorf("a future asked by its root, a stock, an index: %v, %v, %v", rows["/ESZ26:XCME"], rows["AAPL"], rows["$SPX"])
			}
			aapl := fundsOf(rows["AAPL"])
			if aapl == nil || aapl["pe_ratio"] != 31.44234 || aapl["div_freq"] != 4.0 || aapl["div_ex_date"] != "2026-11-10" ||
				aapl["next_div_pay_date"] != "2027-02-12" || aapl["market_cap"] != 3440082741930.0 || aapl["shares_outstanding"] != 14776353000.0 {
				t.Errorf("AAPL's fundamentals: %v", aapl)
			}
			if d, _ := aapl["detail"].(map[string]any); d == nil || d["ps_ratio"] != 8.92417 || d["avg_volume_1_year"] != 53266917.0 ||
				d["book_value"] != 4.46133 || hasKey(d, "fund_leverage_factor") {
				t.Errorf("AAPL's full fundamentals: %v", d)
			}
			// A fund's zeros are none; an index's fundamentals Schwab does
			// not send.
			if spy := fundsOf(rows["SPY"]); spy == nil || spy["eps_ttm"] != 26.13716 || spy["beta"] != 1.0 ||
				spy["detail"].(map[string]any)["pcf_ratio"] != nil || rows["$SPX"]["fundamentals"] != nil {
				t.Errorf("SPY's fundamentals: %v; $SPX's: %v", spy, rows["$SPX"]["fundamentals"])
			}
			if q := lastQuery(t, e, schwabtest.InstrumentsRoute); q.Get("projection") != "fundamental" ||
				q.Get("symbol") != "AAPL,SPY,AAPL  261218C00200000,$SPX,SWPPX,/ES,EUR/USD,ZQZQZ" {
				t.Errorf("asked %s", q.Encode())
			}
		},
	},
	{
		tool: "search_instruments", name: "pattern", args: `{"query":".*S&P 500.*","by":"description_regex"}`,
		check: func(t *testing.T, e *env, r result) {
			if _, order := rowsOf(r); !slices.Equal(order, []string{"$SPX", "/ESZ26:XCME", "SPY", "SWPPX"}) || r.value["total"] != 4.0 ||
				r.value["next_cursor"] != nil || len(r.warnings()) != 0 {
				t.Errorf("descriptions that hold S&P 500, sorted by symbol: %s", r.text)
			}
			if q := lastQuery(t, e, schwabtest.InstrumentsRoute); q.Get("projection") != "desc-regex" || q.Get("symbol") != ".*S&P 500.*" {
				t.Errorf("asked %s", q.Encode())
			}
		},
	},
	{
		tool: "search_instruments", name: "asset_types", args: `{"query":"index","by":"description","asset_types":["mutual_fund","INDEX"]}`,
		check: func(t *testing.T, _ *env, r result) {
			if _, order := rowsOf(r); !slices.Equal(order, []string{"$SPX", "SWPPX"}) || r.value["total"] != 2.0 {
				t.Errorf("an index and a fund of the word index: %s", r.text)
			}
		},
	},
	{
		tool: "search_instruments", name: "no_match", args: `{"query":"Apple Inc","by":"description"}`,
		check: func(t *testing.T, _ *env, r result) {
			if _, order := rowsOf(r); len(order) != 0 || r.value["total"] != 0.0 || !slices.Equal(r.warnings(), []string{"no_instruments"}) ||
				!strings.Contains(r.text, "description takes one word") {
				t.Errorf("two words, which Schwab finds nothing for: %s", r.text)
			}
		},
	},
	{tool: "search_instruments", name: "cusip", args: `{"query":"037833100","by":"cusip"}`, check: func(t *testing.T, e *env, r result) {
		if rows, order := rowsOf(r); !slices.Equal(order, []string{"AAPL"}) || rows["AAPL"]["cusip"] != "037833100" || r.value["total"] != 1.0 {
			t.Errorf("AAPL by its CUSIP: %s", r.text)
		}
		if reqs := e.fake.Requests(); reqs[len(reqs)-1].Path != "/marketdata/v1/instruments/037833100" {
			t.Errorf("asked %s", reqs[len(reqs)-1].Path)
		}
	}},
	{tool: "search_instruments", name: "cusip_unknown", args: `{"query":"037833cu2","by":"cusip"}`, check: func(t *testing.T, _ *env, r result) {
		if _, order := rowsOf(r); r.isError || len(order) != 0 || !slices.Equal(r.warnings(), []string{"no_instruments"}) ||
			strings.Contains(r.text, "037833") {
			t.Errorf("a bond's CUSIP, which Schwab does not serve: %s", r.text)
		}
	}},
	{tool: "search_instruments", name: "bad_cusip", args: `{"query":"294701354","by":"cusip"}`, check: func(t *testing.T, e *env, r result) {
		if !r.isError || !strings.HasPrefix(r.text, "[bad_argument]") || strings.Contains(r.text, "2947") || asked(e, schwabtest.InstrumentRoute) != 0 {
			t.Errorf("an account number and its check digit as a CUSIP: %s", r.text)
		}
	}},
	{tool: "search_instruments", name: "too_short", args: `{"query":"AA.","by":"symbol_regex"}`, check: func(t *testing.T, e *env, r result) {
		if !r.isError || !strings.HasPrefix(r.text, "[bad_argument]") || asked(e, schwabtest.InstrumentsRoute) != 0 {
			t.Errorf("a pattern under Schwab's floor: %s", r.text)
		}
	}},
	{tool: "search_instruments", name: "refused", args: `{"query":"AAPL(","by":"symbol_or_description"}`, check: func(t *testing.T, _ *env, r result) {
		if !r.isError || !strings.HasPrefix(r.text, "[bad_argument] Schwab refused the search") || !strings.Contains(r.text, "Detail: HTTP 400") {
			t.Errorf("a pattern Schwab cannot read: %s", r.text)
		}
	}},
}

// search_instruments refuses, before it asks Schwab, what could carry an
// account number, in a symbol, a pattern or a CUSIP, even as a session's
// first call, and what it does not take; no error quotes it.
func TestInstrumentSearchRefuses(t *testing.T) {
	t.Parallel()
	for _, args := range []string{
		`{"query":"AAPL,ACCT29470135"}`, `{"query":"ACCT 2947 0135"}`, `{"query":"AAPL  261218C29470135"}`,
		`{"query":"29470135","by":"description"}`, `{"query":"ACCT 2947-0135","by":"description_regex"}`,
		`{"query":"X2947013.*","by":"symbol_regex"}`, `{"query":"2947013","by":"symbol_or_description"}`,
		`{"query":"ACCT 294-7013","by":"description_regex"}`, `{"query":"X2947 013","by":"symbol_or_description"}`,
		`{"query":"294701354","by":"cusip"}`, `{"query":"029470135","by":"cusip"}`, `{"query":"037833101","by":"cusip"}`,
		`{"query":"03783310","by":"cusip"}`, `{"query":"AAPL","fundamentals":true,"by":"symbol_regex"}`,
		`{"query":"AAPL","asset_types":["EQUITY"]}`, `{"query":"037833100","by":"cusip","asset_types":["EQUITY"]}`,
		`{"query":"` + strings.Repeat("A", 65) + `","by":"description"}`, `{"query":"café","by":"description"}`,
		`{"query":"AAPL,","by":"symbol"}`, `{"query":"` + strings.Repeat("A,", 50) + `B"}`,
	} {
		e := newEnv(t, withFake(func(f *schwabtest.Server) {
			// A known number of 7 digits, which no pattern masks.
			f.AddAccount(schwabtest.Account{Number: "2947013", Details: `{"securitiesAccount":{"type":"CASH","accountNumber":"2947013"}}`})
		}))
		r := e.call("search_instruments", args)
		if !r.isError || !strings.HasPrefix(r.text, "[bad_argument]") || strings.Contains(r.text, "2947") || strings.Contains(r.text, "0135") {
			t.Errorf("%s: %s", args, r.text)
		}
		if n := asked(e, schwabtest.InstrumentsRoute) + asked(e, schwabtest.InstrumentRoute); n != 0 {
			t.Errorf("%s asked Schwab %d times", args, n)
		}
	}
	// A CUSIP and a pattern that hold no known number are asked.
	e := newEnv(t)
	for _, args := range []string{`{"query":"78462f103","by":"cusip"}`, `{"query":"SPY.*","by":"symbol_regex"}`} {
		if r := e.call("search_instruments", args); r.isError || len(r.value["instruments"].([]any)) != 1 {
			t.Errorf("%s: %s", args, r.text)
		}
	}
}

// A search by symbols pages as get_quotes does, each page asking Schwab
// for its own symbols; a search by a pattern pages its sorted matches,
// asking Schwab again each time; a cursor of other arguments is refused.
func TestInstrumentSearchPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	args := map[string]any{"query": "AAPL,SPY,$SPX", "limit": 2}
	r := e.call("search_instruments", args)
	if _, order := rowsOf(r); !slices.Equal(order, []string{"AAPL", "SPY"}) || r.value["next_cursor"] == nil {
		t.Fatalf("the first page: %s", r.text)
	}
	args["cursor"] = r.value["next_cursor"]
	if next := e.call("search_instruments", args); !slices.Equal(second(rowsOf(next)), []string{"$SPX"}) || next.value["next_cursor"] != nil {
		t.Errorf("the second page: %s", next.text)
	}
	var asked []string
	for _, req := range e.fake.Requests() {
		if req.Route == schwabtest.InstrumentsRoute {
			asked = append(asked, req.Query)
		}
	}
	if want := []string{"projection=symbol-search&symbol=AAPL%2CSPY", "projection=symbol-search&symbol=%24SPX"}; !slices.Equal(asked, want) {
		t.Errorf("asked %v, want each page's own symbols, %v", asked, want)
	}
	if other := e.call("search_instruments", map[string]any{"query": "AAPL,SPY", "limit": 2, "cursor": args["cursor"]}); other.code() != "bad_cursor" {
		t.Errorf("a cursor of other symbols: %s", other.text)
	}

	var all []string
	pattern := map[string]any{"query": ".*", "by": "symbol_or_description", "limit": 3}
	for page := 0; ; page++ {
		r := e.call("search_instruments", pattern)
		if r.isError || r.value["total"] != 7.0 {
			t.Fatalf("page %d: %s", page, r.text)
		}
		all = append(all, second(rowsOf(r))...)
		if r.value["next_cursor"] == nil {
			break
		}
		pattern["cursor"] = r.value["next_cursor"]
	}
	if want := []string{"$SPX", "/ESZ26:XCME", "AAPL", "AAPL  261218C00200000", "EUR/USD", "SPY", "SWPPX"}; !slices.Equal(all, want) {
		t.Errorf("the pages hold %q, want %q", all, want)
	}
	if other := e.call("search_instruments", map[string]any{"query": "....", "by": "symbol_regex", "cursor": pattern["cursor"]}); other.code() != "bad_cursor" {
		t.Errorf("a cursor of another search: %s", other.text)
	}
	if other := e.call("search_instruments", map[string]any{"query": "037833100", "by": "cusip", "cursor": pattern["cursor"]}); other.code() != "bad_cursor" {
		t.Errorf("a cursor of a CUSIP's search: %s", other.text)
	}
}

// second returns the second of two values.
func second[A, B any](_ A, b B) B { return b }

// A row whose figures could not be read shows them null, and says so;
// Schwab's zeros for what it has none of are null, but a stock's dividends
// of 0; a null in the list is no row; and an answer too big to send is
// too_big.
func TestInstrumentFigures(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.SetInstruments(`{"fundamental":{"symbol":"NODIV","high52":10.0,"low52":5.0,"dividendAmount":0,"dividendYield":0,` +
			`"peRatio":"x","pegRatio":0,"pbRatio":0,"prRatio":0,"pcfRatio":0,"grossMarginTTM":0,"grossMarginMRQ":0,` +
			`"netProfitMarginTTM":0,"netProfitMarginMRQ":0,"operatingMarginTTM":0,"operatingMarginMRQ":0,"returnOnEquity":0,` +
			`"returnOnAssets":0,"returnOnInvestment":0,"quickRatio":0,"currentRatio":0,"interestCoverage":0,` +
			`"totalDebtToCapital":0,"ltDebtToEquity":0,"totalDebtToEquity":0,"epsTTM":-1.5,"epsChangePercentTTM":0,` +
			`"epsChangeYear":0,"epsChange":0,"revChangeYear":0,"revChangeTTM":0,"revChangeIn":0,"sharesOutstanding":1000000,` +
			`"marketCapFloat":0,"marketCap":0,"bookValuePerShare":0,"shortIntToFloat":0,"shortIntDayToCover":0,` +
			`"divGrowthRate3Year":0,"dividendPayAmount":0,"beta":0,"vol1DayAvg":0,"vol10DayAvg":0,"vol3MonthAvg":0,` +
			`"avg10DaysVolume":1000,"avg1DayVolume":1000,"avg3MonthVolume":1000,"dividendFreq":0,"eps":-1.2,"dtnVolume":5,` +
			`"fundLeverageFactor":0},"cusip":"000000000","symbol":"NODIV","description":"NO DIVIDENDS INC","exchange":"NYSE",` +
			`"assetType":"EQUITY"}`)
	}))
	r := e.call("search_instruments", `{"query":"NODIV","fundamentals":true,"detail":"full"}`)
	rows, _ := rowsOf(r)
	f := fundsOf(rows["NODIV"])
	if f == nil || f["pe_ratio"] != nil || f["div_amount"] != 0.0 || f["div_yield"] != 0.0 || f["div_freq"] != nil ||
		f["div_ex_date"] != nil || f["market_cap"] != nil || f["beta"] != nil || f["eps_ttm"] != -1.5 || rows["NODIV"]["cusip"] != "000000000" {
		t.Errorf("a stock without dividends: %v", f)
	}
	if d, _ := rows["NODIV"]["detail"].(map[string]any); d == nil || len(d["problems"].([]any)) != 1 || !slices.Contains(r.warnings(), "problems") {
		t.Errorf("its problems: %v, warned %v", rows["NODIV"]["detail"], r.warnings())
	}

	e = newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.InstrumentsRoute, schwabtest.Answer(200, `{"instruments":[null,`+
			`{"symbol":"ZZ","description":"ZZ CORP","exchange":"NYSE","assetType":"EQUITY"},5]}`, "Content-Type", "application/json"))
	}))
	r = e.call("search_instruments", `{"query":"ZZ.*","by":"symbol_regex"}`)
	if _, order := rowsOf(r); !slices.Equal(order, []string{"ZZ"}) || r.value["total"] != 1.0 || !slices.Contains(r.warnings(), "problems") {
		t.Errorf("a null and a number beside an instrument: %s", r.text)
	}

	e = newEnv(t, withFake(func(f *schwabtest.Server) { f.Override(schwabtest.InstrumentsRoute, schwabtest.TooBigBody) }))
	if r := e.call("search_instruments", `{"query":"A.*.*","by":"symbol_regex"}`); r.code() != "too_big" {
		t.Errorf("an answer too big to send: %s", r.text)
	}
}

// The pattern of an index that symbol_regex's no_instruments warning
// gives finds the index: a $ alone is an anchor, which matches no symbol.
func TestInstrumentsIndexPatternAdvice(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := e.call("search_instruments", `{"query":"SPX.","by":"symbol_regex"}`)
	ws, _ := r.value["warnings"].([]any)
	if !slices.Equal(r.warnings(), []string{"no_instruments"}) || len(ws) != 1 {
		t.Fatalf("an index's root without its $: %s", r.text)
	}
	message, _ := ws[0].(map[string]any)["message"].(string)
	var advised []string
	for w := range strings.FieldsSeq(message) {
		if w = strings.TrimRight(w, ".,:;"); strings.Contains(w, "SPX") {
			advised = append(advised, w)
		}
	}
	if len(advised) == 0 {
		t.Fatalf("the warning gives no pattern of an index: %s", message)
	}
	for _, p := range advised {
		r := e.call("search_instruments", map[string]any{"query": p, "by": "symbol_regex"})
		if _, order := rowsOf(r); !slices.Equal(order, []string{"$SPX"}) {
			t.Errorf("%s, as the warning gives it, finds %v: %s", p, order, r.text)
		}
	}
}

// A 401 to instruments, with a login that works, is
// market_data_not_enabled.
func TestInstrumentsNotEnabled(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.InstrumentsRoute, schwabtest.NotAuthorized)
		f.Override(schwabtest.InstrumentRoute, schwabtest.NotAuthorized)
	}))
	for _, args := range []string{`{"query":"AAPL"}`, `{"query":"037833100","by":"cusip"}`} {
		if r := e.call("search_instruments", args); r.code() != "market_data_not_enabled" {
			t.Errorf("%s: %s", args, r.text)
		}
	}
}

// A future's contract as search_instruments shows it, /ESZ26:XCME, can be
// passed back: get_quotes and get_price_history ask Schwab for /ESZ26, as
// quotes take a contract, and search_instruments for the symbol as shown.
// Only a future's symbol takes an exchange, and only one of 4 characters.
func TestFutureSymbolRoundTrips(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, order := rowsOf(e.call("search_instruments", `{"query":"/ES"}`)); !slices.Equal(order, []string{"/ESZ26:XCME"}) {
		t.Fatalf("a future's root found %q", order)
	}
	r := e.call("get_quotes", `{"symbols":["/esz26:xcme"]}`)
	if qs, order := quotesOf(r); r.isError || !slices.Equal(order, []string{"/ESZ26"}) || qs["/ESZ26"]["asked"] != nil {
		t.Errorf("get_quotes of the contract shown: %s", r.text)
	}
	if last := e.fake.Requests()[len(e.fake.Requests())-1]; last.Route != schwabtest.QuotesRoute || !strings.HasSuffix(last.Query, "symbols=%2FESZ26") {
		t.Errorf("get_quotes asked %s?%s", last.Route, last.Query)
	}
	if r := e.call("get_price_history", `{"symbol":"/ESZ26:XCME"}`); r.code() == "bad_argument" {
		t.Errorf("get_price_history of the contract shown: %s", r.text)
	}
	if last := e.fake.Requests()[len(e.fake.Requests())-1]; last.Route != schwabtest.PriceHistoryRoute || !strings.Contains(last.Query, "symbol=%2FESZ26&") &&
		!strings.HasSuffix(last.Query, "symbol=%2FESZ26") {
		t.Errorf("get_price_history asked %s?%s", last.Route, last.Query)
	}
	r = e.call("search_instruments", `{"query":"/ESZ26:XCME"}`)
	if rows, order := rowsOf(r); r.isError || !slices.Equal(order, []string{"/ESZ26:XCME"}) || rows["/ESZ26:XCME"]["asked"] != nil {
		t.Errorf("search_instruments of the contract shown: %s", r.text)
	}
	// The contract as a quote names it, by its month, Schwab's search by
	// symbol finds nothing of, as it does not of a symbol it does not know;
	// the warning says to ask for the root, and names the page's alone.
	r = e.call("search_instruments", `{"query":"/esz26,ZQZQZ"}`)
	if _, order := rowsOf(r); r.isError || len(order) != 0 || fmt.Sprint(r.value["invalid"]) != "[/ESZ26 ZQZQZ]" ||
		!slices.Equal(r.warnings(), []string{"no_instruments"}) || !strings.Contains(r.text, "as /ESZ26, though get_quotes") ||
		!strings.Contains(r.text, "its root, as /ES,") {
		t.Errorf("search_instruments of the contract as a quote names it: %s", r.text)
	}
	r = e.call("search_instruments", `{"query":"AAPL,/ESZ26","limit":1}`)
	if cursor, _ := r.value["next_cursor"].(string); r.isError || len(r.warnings()) != 0 || cursor == "" {
		t.Errorf("a page without the contract: %s", r.text)
	} else if r = e.call("search_instruments", `{"query":"AAPL,/ESZ26","limit":1,"cursor":"`+cursor+`"}`); !slices.Equal(r.warnings(), []string{"no_instruments"}) {
		t.Errorf("the page of the contract: %s", r.text)
	}
	for _, args := range []string{`{"symbols":["AAPL:XNAS"]}`, `{"symbols":["/ESZ26:XCM"]}`, `{"symbols":["/ESZ26:XCME:XCME"]}`, `{"symbols":["/:XCME"]}`} {
		if r := e.call("get_quotes", args); r.code() != "bad_argument" {
			t.Errorf("%s: %s", args, r.text)
		}
	}
}

// leakInstruments are instruments whose texts hold account numbers, as a
// planting: a name and an exchange; a symbol of digits and an OCC symbol
// whose strike is one, both null; a symbol of digits that no account the
// server knows has, which only the pattern nulls; and a CUSIP that holds
// one and its check digit, which only the numbers the server knows can
// tell, since no mask reads a CUSIP.
func leakInstruments() []string {
	return []string{
		`{"cusip":"294701354","symbol":"LEAK","description":"LEAK HOLDINGS ` + options + `","exchange":"EXCH ` + individual + `",` +
			`"assetType":"EQUITY"}`,
		`{"symbol":"LEAK` + individual + `","description":"LEAK NOTE","exchange":"NYSE","assetType":"EQUITY"}`,
		`{"symbol":"LEAK` + unknownShort + `","description":"LEAK BILL","exchange":"NYSE","assetType":"EQUITY"}`,
		`{"cusip":"9` + options + `","symbol":"LEAK  261218C` + options + `","description":"LEAK 12/18/2026 61803.398 C",` +
			`"exchange":"OPR","assetType":"OPTION"}`,
	}
}

// instrumentPlantings plant account numbers where an instrument holds
// text from outside, and a side where Schwab refuses instruments.
var instrumentPlantings = []func(t *testing.T, w *leakWorld){func(_ *testing.T, w *leakWorld) {
	w.opts = append(w.opts, withFake(func(f *schwabtest.Server) { f.SetInstruments(leakInstruments()...) }))
	w.masked = append(w.masked, "LEAK HOLDINGS ...398", "EXCH ...135")
	w.sides = append(w.sides, leakSide{
		name: "Schwab refuses instruments",
		opts: func(string) []envOption {
			return []envOption{withFake(func(f *schwabtest.Server) {
				f.Override(schwabtest.InstrumentsRoute, schwabtest.NotAuthorized)
				f.Override(schwabtest.InstrumentRoute, schwabtest.NotAuthorized)
			})}
		},
		calls: []leakCall{
			{tool: "search_instruments", args: `{"query":"AAPL"}`},
			{tool: "search_instruments", args: `{"query":"037833100","by":"cusip"}`},
		},
	})
}}

// instrumentLeakCalls are search_instruments' calls of
// TestNoAccountNumberLeaks.
var instrumentLeakCalls = []leakCall{
	{tool: "search_instruments", args: `{"query":"LEAK.*","by":"symbol_or_description","detail":"full"}`},
	{tool: "search_instruments", args: `{"query":"LEAK,LEAK  261218C` + options + `"}`},
	{tool: "search_instruments", args: `{"query":"LEAK","fundamentals":true,"detail":"full"}`},
	{tool: "search_instruments", args: `{"query":"294701354","by":"cusip"}`},
	{tool: "search_instruments", args: `{"query":"` + individual + `","by":"description"}`},
}

// The planted instruments show no account number, not even one the server
// does not know: the symbols and the CUSIP that could hold one are null,
// the name and the exchange masked, as a session's first call, before the
// server has read the numbers: a search by a pattern, and one by a symbol,
// with fundamentals and without.
func TestInstrumentsHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) { f.SetInstruments(leakInstruments()...) }))
	r := e.call("search_instruments", `{"query":"LEAK.*","by":"symbol_or_description"}`)
	if r.isError || strings.Contains(r.text, individual) || strings.Contains(r.text, options) || strings.Contains(r.text, unknownShort) ||
		r.value["total"] != 4.0 {
		t.Fatalf("an account number in %s", r.text)
	}
	rows, order := rowsOf(r)
	if !slices.Equal(order, []string{"-", "-", "-", "LEAK"}) || rows["LEAK"]["cusip"] != nil || rows["LEAK"]["description"] != "LEAK HOLDINGS ...398" {
		t.Errorf("rows %q: %s", order, r.text)
	}
	for _, args := range []string{`{"query":"LEAK"}`, `{"query":"LEAK","fundamentals":true,"detail":"full"}`} {
		e := newEnv(t, withFake(func(f *schwabtest.Server) { f.SetInstruments(leakInstruments()...) }))
		r := e.call("search_instruments", args)
		if r.isError || strings.Contains(r.text, individual) || strings.Contains(r.text, options) || strings.Contains(r.text, unknownShort) {
			t.Fatalf("%s: an account number in %s", args, r.text)
		}
		rows, order := rowsOf(r)
		if !slices.Equal(order, []string{"LEAK"}) || rows["LEAK"]["cusip"] != nil || rows["LEAK"]["description"] != "LEAK HOLDINGS ...398" {
			t.Errorf("%s: rows %q: %s", args, order, r.text)
		}
	}
}

// instrumentSizeCases are search_instruments' cases of TestSizeCap: a
// pattern that finds 300 instruments of long names, and 50 symbols with
// fundamentals in full detail, page within the budget and lose nothing.
var instrumentSizeCases = []sizeCase{{name: "search_instruments pages", opts: []envOption{withFake(func(f *schwabtest.Server) {
	var records []string
	for i := range 300 {
		records = append(records, fmt.Sprintf(`{"cusip":"Z%08d","symbol":"Z%03d","description":"Z NOTE %03d %s","exchange":"NYSE",`+
			`"assetType":"EQUITY"}`, i, i, i, strings.Repeat("LONG NAME ", 6)))
	}
	for i := range 50 {
		records = append(records, `{"fundamental":`+strings.Replace(fundamentalBlock, `"AAPL"`, fmt.Sprintf(`"F%02d"`, i), 1)+
			fmt.Sprintf(`,"cusip":"F%08d","symbol":"F%02d","description":"FUND %02d","exchange":"NYSE Arca","assetType":"ETF"}`, i, i, i))
	}
	f.SetInstruments(records...)
})}, run: func(t *testing.T, e *env) {
	var seen []string
	args := map[string]any{"query": "Z...", "by": "symbol_regex", "detail": "full", "limit": 100}
	for page := 0; ; page++ {
		r := e.call("search_instruments", args)
		if r.isError {
			t.Fatal(r.text)
		}
		_, order := rowsOf(r)
		if len(order) == 0 {
			t.Fatalf("page %d holds no row", page)
		}
		if page == 0 && !slices.Equal(r.warnings(), []string{"narrow_search"}) {
			t.Errorf("300 matches: warned %v", r.warnings())
		}
		seen = append(seen, order...)
		if r.value["next_cursor"] == nil {
			break
		}
		args["cursor"] = r.value["next_cursor"]
	}
	if len(seen) != 300 || !slices.IsSorted(seen) || len(slices.Compact(slices.Clone(seen))) != 300 {
		t.Errorf("the pages hold %d rows", len(seen))
	}
	var symbols []string
	for i := range 50 {
		symbols = append(symbols, fmt.Sprintf("F%02d", i))
	}
	seen = nil
	funds := map[string]any{"query": strings.Join(symbols, ","), "fundamentals": true, "detail": "full", "limit": 100}
	for page := 0; ; page++ {
		r := e.call("search_instruments", funds)
		if r.isError {
			t.Fatal(r.text)
		}
		_, order := rowsOf(r)
		if len(order) == 0 {
			t.Fatalf("page %d holds no row", page)
		}
		seen = append(seen, order...)
		if r.value["next_cursor"] == nil {
			break
		}
		funds["cursor"] = r.value["next_cursor"]
	}
	if !slices.Equal(seen, symbols) {
		t.Errorf("the pages hold %q, want the 50 in order", seen)
	}
}}}

// fundamentalBlock is AAPL's fundamental block, with every key.
const fundamentalBlock = `{"symbol":"AAPL","high52":260.1,"low52":169.21,"dividendAmount":1.04,"dividendYield":0.44324,` +
	`"dividendDate":"2026-11-10 00:00:00.0","peRatio":31.44234,"pegRatio":2.71568,"pbRatio":52.18346,"prRatio":8.92417,` +
	`"pcfRatio":25.40863,"grossMarginTTM":46.2108,"grossMarginMRQ":46.6797,"netProfitMarginTTM":24.2963,` +
	`"netProfitMarginMRQ":25.0071,"operatingMarginTTM":31.5133,"operatingMarginMRQ":30.6631,"returnOnEquity":151.9135,` +
	`"returnOnAssets":29.5627,"returnOnInvestment":63.12544,"quickRatio":0.83311,"currentRatio":0.86795,"interestCoverage":0,` +
	`"totalDebtToCapital":59.3236,"ltDebtToEquity":118.2715,"totalDebtToEquity":145.8412,"epsTTM":7.40435,` +
	`"epsChangePercentTTM":9.84162,"epsChangeYear":0,"epsChange":0,"revChangeYear":6.4271,"revChangeTTM":6.4271,` +
	`"revChangeIn":0,"sharesOutstanding":14776353000,"marketCapFloat":0,"marketCap":3.44008274193E12,` +
	`"bookValuePerShare":4.46133,"shortIntToFloat":0,"shortIntDayToCover":0,"divGrowthRate3Year":0,"dividendPayAmount":0.26,` +
	`"dividendPayDate":"2026-11-13 00:00:00.0","beta":1.08732,"vol1DayAvg":0,"vol10DayAvg":0,"vol3MonthAvg":0,` +
	`"avg10DaysVolume":46151338,"avg1DayVolume":53266917,"avg3MonthVolume":49872214,"declarationDate":"2026-10-30 00:00:00.0",` +
	`"dividendFreq":4,"eps":7.46,"dtnVolume":38542617,"nextDividendPayDate":"2027-02-12 00:00:00.0",` +
	`"nextDividendDate":"2027-02-09 00:00:00.0","fundLeverageFactor":0}`
