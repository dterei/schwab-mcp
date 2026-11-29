package mcpserver

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// The option tools' tests join the shared ones.
var _ = addToolCases(chainCases...) && addLeaks(chainPlantings, chainLeakCalls...) && addSizeCases(chainSizeCases...)

// groupsOf returns the expirations of r, get_option_chain's answer, as
// "date root" with their strikes.
func groupsOf(r result) []string {
	var out []string
	es, _ := r.value["expirations"].([]any)
	for _, e := range es {
		m, _ := e.(map[string]any)
		var strikes []string
		ss, _ := m["strikes"].([]any)
		for _, s := range ss {
			sm, _ := s.(map[string]any)
			side := ""
			if sm["call"] != nil {
				side += "C"
			}
			if sm["put"] != nil {
				side += "P"
			}
			strikes = append(strikes, fmt.Sprint(sm["strike"])+side)
		}
		out = append(out, fmt.Sprint(m["date"], " ", m["root"], " ", strings.Join(strikes, ",")))
	}
	return out
}

// contractOf returns the call or put of r's strike of the group at date.
func contractOf(r result, date string, strike float64, side string) map[string]any {
	es, _ := r.value["expirations"].([]any)
	for _, e := range es {
		m, _ := e.(map[string]any)
		if m["date"] != date {
			continue
		}
		ss, _ := m["strikes"].([]any)
		for _, s := range ss {
			sm, _ := s.(map[string]any)
			if sm["strike"] == strike {
				c, _ := sm[side].(map[string]any)
				return c
			}
		}
	}
	return nil
}

// lastQuery returns the query of the fake's last request of route.
func lastQuery(t *testing.T, e *env, route schwabtest.Route) url.Values {
	t.Helper()
	for _, req := range slices.Backward(e.fake.Requests()) {
		if req.Route == route {
			q, err := url.ParseQuery(req.Query)
			if err != nil {
				t.Fatal(err)
			}
			return q
		}
	}
	t.Fatalf("no request of %s", route)
	return nil
}

// asked returns how many requests of route the fake had.
func asked(e *env, route schwabtest.Route) int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Route == route {
			n++
		}
	}
	return n
}

// expirationsOf returns the dates of r, get_option_expirations' answer.
func expirationsOf(r result) []string {
	var out []string
	es, _ := r.value["expirations"].([]any)
	for _, e := range es {
		m, _ := e.(map[string]any)
		out = append(out, fmt.Sprint(m["date"]))
	}
	return out
}

// chainCases are the option tools' cases of TestToolsEmptyAndFull.
var chainCases = []toolCase{
	{tool: "get_option_chain", name: "empty", args: `{"symbol":"swppx"}`, check: func(t *testing.T, e *env, r result) {
		if len(groupsOf(r)) != 0 || !slices.Equal(r.warnings(), []string{"no_contracts"}) || r.value["next_cursor"] != nil ||
			r.value["underlying_price"] != nil || r.value["symbol"] != "SWPPX" {
			t.Errorf("a fund without options: %s", r.text)
		}
		q := lastQuery(t, e, schwabtest.ChainsRoute)
		for k, v := range map[string]string{
			"symbol": "SWPPX", "strikeCount": "10", "fromDate": "2026-11-13", "toDate": "2026-12-13", "strategy": "SINGLE",
			"contractType": "ALL", "includeUnderlyingQuote": "false",
		} {
			if q.Get(k) != v {
				t.Errorf("asked %s=%s, want %s", k, q.Get(k), v)
			}
		}
	}},
	{
		tool: "get_option_chain", name: "full", args: `{"symbol":"aapl","detail":"full","strike_count":4,"to":"2026-11-20"}`,
		check: func(t *testing.T, e *env, r result) {
			want := []string{"2026-11-13 AAPL 225CP,230CP,235CP,240CP", "2026-11-20 AAPL 225CP,230CP,235CP,240CP"}
			if got := groupsOf(r); !slices.Equal(got, want) || r.value["next_cursor"] != nil {
				t.Fatalf("groups %q, want %q: %s", got, want, r.text)
			}
			d, _ := r.value["detail"].(map[string]any)
			if d == nil || d["underlying"] == nil || d["contracts"] != 16.0 || d["dividend_yield"] != 0.44 {
				t.Errorf("the chain's detail: %v", d)
			}
			if lastQuery(t, e, schwabtest.ChainsRoute).Get("includeUnderlyingQuote") != "true" {
				t.Error("detail full did not ask for the underlying's quote")
			}
			// The call on its last day has no volatility, which Schwab sends
			// as -999; its gamma of 0 is real.
			c := contractOf(r, "2026-11-13", 225, "call")
			if c == nil || c["iv"] != nil || c["gamma"] != 0.0 || c["symbol"] != "AAPL  261113C00225000" || c["itm"] != true {
				t.Errorf("the call on its last day: %v", c)
			}
			if cd, _ := c["detail"].(map[string]any); cd == nil || cd["theoretical_value"] != nil || cd["description"] != "AAPL 11/13/2026 225.00 C" {
				t.Errorf("its detail: %v", cd)
			}
			es, _ := r.value["expirations"].([]any)
			first, _ := es[0].(map[string]any)
			if fd, _ := first["detail"].(map[string]any); fd == nil || fd["settlement"] != "PM" || fd["exercise"] != "american" ||
				fd["last_trading_day"] != "2026-11-13" || fd["deliverable"] != "100 AAPL" || first["kind"] != "weekly" || first["days"] != 0.0 {
				t.Errorf("the first expiration: %v", first)
			}
		},
	},
	{tool: "get_option_chain", name: "compact", args: `{"symbol":"AAPL"}`, check: func(t *testing.T, _ *env, r result) {
		want := []string{
			"2026-11-13 AAPL 225CP,230CP,235CP,240CP,245CP",
			"2026-11-20 AAPL 220CP,225CP,230CP,235CP,240CP,245CP,250CP",
			"2026-11-27 AAPL 225CP,230CP,235CP,240CP,245CP",
			"2026-12-04 AAPL 225CP,230CP,235CP,240CP,245CP",
			"2026-12-11 AAPL 225CP,230CP,235CP,240CP,245CP",
		}
		if got := groupsOf(r); !slices.Equal(got, want) || r.value["detail"] != nil || len(r.warnings()) != 0 {
			t.Errorf("groups %q, want %q: %s", got, want, r.text)
		}
		// A new strike never traded: no last, a volume of 0.
		if p := contractOf(r, "2026-11-27", 225, "put"); p == nil || p["last"] != nil || p["volume"] != 0.0 || p["bid"] == nil {
			t.Errorf("the put never traded: %v", p)
		}
	}},
	{
		tool: "get_option_chain", name: "strike", args: `{"symbol":"AAPL","strike":260,"contract_type":"put","to":"2026-12-31","detail":"full"}`,
		check: func(t *testing.T, e *env, r result) {
			if got := groupsOf(r); !slices.Equal(got, []string{"2026-12-18 AAPL 260P"}) || r.value["strike"] != 260.0 || r.value["strike_count"] != nil {
				t.Fatalf("one strike: %q", got)
			}
			// Listed but never quoted: zeros, -999 greeks and -1 for the
			// model value are null.
			p := contractOf(r, "2026-12-18", 260, "put")
			pd, _ := p["detail"].(map[string]any)
			if p["bid"] != nil || p["mark"] != nil || p["delta"] != nil || p["iv"] != nil || pd == nil || pd["theoretical_value"] != nil ||
				pd["break_even"] != nil || pd["quote_time"] != nil || pd["intrinsic_value"] != 25.3 {
				t.Errorf("the put never quoted: %v", p)
			}
			q := lastQuery(t, e, schwabtest.ChainsRoute)
			if q.Get("strike") != "260" || q.Has("strikeCount") || q.Get("contractType") != "PUT" {
				t.Errorf("asked %v", q)
			}
		},
	},
	{tool: "get_option_chain", name: "unlisted_strike", args: `{"symbol":"AAPL","strike":272}`, check: func(t *testing.T, _ *env, r result) {
		// Schwab's chain without contracts has an underlying price of 0,
		// whatever the reason: the strike's is named first.
		if len(groupsOf(r)) != 0 || !slices.Equal(r.warnings(), []string{"no_contracts"}) || r.value["underlying_price"] != nil ||
			!strings.Contains(r.text, "it lists no such strike") {
			t.Errorf("a strike not listed: %s", r.text)
		}
	}},
	{
		tool: "get_option_chain", name: "no_expiration", args: `{"symbol":"AAPL","from":"2026-11-14","to":"2026-11-19"}`,
		check: func(t *testing.T, _ *env, r result) {
			if len(groupsOf(r)) != 0 || !slices.Equal(r.warnings(), []string{"no_contracts"}) || r.value["underlying_price"] != nil ||
				!strings.Contains(r.text, "none that expire in these days") {
				t.Errorf("a window without an expiration: %s", r.text)
			}
		},
	},
	{tool: "get_option_chain", name: "future", args: `{"symbol":"/ESZ26"}`, check: func(t *testing.T, _ *env, r result) {
		if !r.isError || !strings.HasPrefix(r.text, "[bad_argument] Schwab refused") {
			t.Errorf("a future, whose chain Schwab refuses: %s", r.text)
		}
	}},
	{tool: "get_option_chain", name: "bad_symbol", args: `{"symbol":"29470135"}`, check: func(t *testing.T, e *env, r result) {
		if !r.isError || !strings.Contains(r.text, "[bad_argument]") || strings.Contains(r.text, "29470135") || asked(e, schwabtest.ChainsRoute) != 0 {
			t.Errorf("an account number as a symbol: %s", r.text)
		}
	}},
	{tool: "get_option_chain", name: "unknown", args: `{"symbol":"zqzqz"}`, check: func(t *testing.T, _ *env, r result) {
		if !r.isError || !strings.HasPrefix(r.text, "[bad_argument] Schwab refused") || !strings.Contains(r.text, "Detail: HTTP 400") {
			t.Errorf("a symbol Schwab does not know: %s", r.text)
		}
	}},
	{
		tool: "get_option_chain", name: "too_long", args: `{"symbol":"AAPL","strike_count":20,"to":"2027-02-15"}`,
		check: func(t *testing.T, e *env, r result) {
			if !r.isError || !strings.Contains(r.text, "at most 77 days") || asked(e, schwabtest.ChainsRoute) != 0 {
				t.Errorf("95 days at 20 strikes: %s", r.text)
			}
		},
	},
	{tool: "get_option_expirations", name: "empty", args: `{"symbol":"zqzqz"}`, check: func(t *testing.T, e *env, r result) {
		if len(expirationsOf(r)) != 0 || !slices.Equal(r.warnings(), []string{"no_expirations"}) || r.value["symbol"] != "ZQZQZ" {
			t.Errorf("a symbol without options: %s", r.text)
		}
		if q := lastQuery(t, e, schwabtest.ExpirationChainRoute); q.Encode() != "symbol=ZQZQZ" {
			t.Errorf("asked %s", q.Encode())
		}
	}},
	{tool: "get_option_expirations", name: "full", args: `{"symbol":"aapl","detail":"full"}`, check: func(t *testing.T, _ *env, r result) {
		dates := expirationsOf(r)
		if len(dates) != 15 || dates[0] != "2026-11-13" || dates[11] != "2027-06-17" || len(r.warnings()) != 0 {
			t.Fatalf("AAPL's dates: %q", dates)
		}
		es, _ := r.value["expirations"].([]any)
		christmas, _ := es[6].(map[string]any)
		if cd, _ := christmas["detail"].(map[string]any); christmas["date"] != "2026-12-24" || cd == nil || cd["weekday"] != "Thu" {
			t.Errorf("the weekly of Christmas week: %v", christmas)
		}
		june, _ := es[11].(map[string]any)
		d, _ := june["detail"].(map[string]any)
		if june["kind"] != "monthly" || june["settlement"] != "PM" || june["standard"] != true || d == nil || d["weekday"] != "Thu" ||
			d["type"] != "S" || fmt.Sprint(r.value["roots"]) != "[AAPL]" {
			t.Errorf("June's monthly: %v, roots %v", june, r.value["roots"])
		}
	}},
	{
		tool: "get_option_expirations", name: "window", args: `{"symbol":"AAPL","from":"2026-12-01","to":"2027-03-31"}`,
		check: func(t *testing.T, _ *env, r result) {
			want := []string{"2026-12-04", "2026-12-11", "2026-12-18", "2026-12-24", "2026-12-31", "2027-01-15", "2027-02-19", "2027-03-19"}
			if got := expirationsOf(r); !slices.Equal(got, want) {
				t.Errorf("dates %q, want %q", got, want)
			}
		},
	},
}

// get_option_chain refuses, before it asks Schwab, an option's symbol, an
// account number, a strike count beside a strike, a strike count over the
// bound of its detail, a from before today and a to before from.
func TestOptionChainRefuses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, args := range []string{
		`{"symbol":"AAPL  261218C00200000"}`, `{"symbol":"ACCT 2947 0135"}`, `{"symbol":"AAPL","strike":200,"strike_count":4}`,
		`{"symbol":"AAPL","strike_count":13,"detail":"full"}`, `{"symbol":"AAPL","strike_count":41}`,
		`{"symbol":"AAPL","from":"2026-11-12"}`, `{"symbol":"AAPL","to":"2026-11-12"}`, `{"symbol":"AAPL","from":"2026-13-01"}`,
		`{"symbol":"AAPL","strike":0.0001}`, `{"symbol":"AAPL","contract_type":"both"}`,
	} {
		if r := e.call("get_option_chain", args); !r.isError || !strings.HasPrefix(r.text, "[bad_argument]") || strings.Contains(r.text, "2947") {
			t.Errorf("%s: %s", args, r.text)
		}
	}
	for _, args := range []string{`{"symbol":"AAPL  261218C00200000"}`, `{"symbol":"AAPL","from":"2026-12-01","to":"2026-11-30"}`} {
		if r := e.call("get_option_expirations", args); !r.isError || !strings.HasPrefix(r.text, "[bad_argument]") {
			t.Errorf("get_option_expirations %s: %s", args, r.text)
		}
	}
	if n := asked(e, schwabtest.ChainsRoute) + asked(e, schwabtest.ExpirationChainRoute); n != 0 {
		t.Errorf("asked Schwab %d times", n)
	}
	// A share class's dot is sent as Schwab takes it, a slash.
	if r := e.call("get_option_expirations", `{"symbol":"brk.b"}`); r.isError || r.value["symbol"] != "BRK/B" ||
		lastQuery(t, e, schwabtest.ExpirationChainRoute).Get("symbol") != "BRK/B" {
		t.Errorf("BRK.B: %s", r.text)
	}
}

// The pages of a chain hold whole groups, in order, each once, and each
// page asks Schwab again from the date of the last group sent; a cursor of
// other arguments is refused.
func TestOptionChainPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	args := map[string]any{"symbol": "AAPL", "detail": "full", "strike_count": 12, "to": "2026-12-18"}
	var groups []string
	var froms []string
	for page := 0; ; page++ {
		r := e.call("get_option_chain", args)
		if r.isError {
			t.Fatal(r.text)
		}
		g := groupsOf(r)
		if len(g) == 0 {
			t.Fatalf("page %d holds no group", page)
		}
		groups = append(groups, g...)
		froms = append(froms, lastQuery(t, e, schwabtest.ChainsRoute).Get("fromDate"))
		if r.value["next_cursor"] == nil {
			break
		}
		args["cursor"] = r.value["next_cursor"]
		if page == 0 {
			other := e.call("get_option_chain", map[string]any{
				"symbol": "AAPL", "detail": "full", "strike_count": 11,
				"to": "2026-12-18", "cursor": r.value["next_cursor"],
			})
			if !other.isError || !strings.Contains(other.text, "[bad_cursor]") {
				t.Errorf("a cursor of another strike count: %s", other.text)
			}
		}
	}
	var dates []string
	for _, g := range groups {
		dates = append(dates, strings.Fields(g)[0])
	}
	if want := []string{"2026-11-13", "2026-11-20", "2026-11-27", "2026-12-04", "2026-12-11", "2026-12-18"}; !slices.Equal(dates, want) || len(froms) < 2 {
		t.Errorf("the pages hold %q, asked from %q", dates, froms)
	}
	for i := 1; i < len(froms); i++ {
		if froms[i] < froms[i-1] {
			t.Errorf("page %d asked from %s, before %s", i, froms[i], froms[i-1])
		}
	}
}

// A chain that Schwab finds too big to send is asked for again over half
// the window, at most twice; the page then goes on from the halved
// window's end, and a window that stays too big is too_big.
func TestOptionChainTooBig(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) { f.Queue(schwabtest.ChainsRoute, schwabtest.TooBigBody) }))
	args := map[string]any{"symbol": "AAPL", "to": "2026-12-18"}
	r := e.call("get_option_chain", args)
	if r.isError {
		t.Fatal(r.text)
	}
	if q := lastQuery(t, e, schwabtest.ChainsRoute); q.Get("fromDate") != "2026-11-13" || q.Get("toDate") != "2026-11-30" {
		t.Errorf("the halved window: %s", q.Encode())
	}
	var dates []string
	for g := groupsOf(r); ; g = groupsOf(r) {
		for _, x := range g {
			dates = append(dates, strings.Fields(x)[0])
		}
		if r.value["next_cursor"] == nil {
			break
		}
		args["cursor"] = r.value["next_cursor"]
		if r = e.call("get_option_chain", args); r.isError {
			t.Fatal(r.text)
		}
	}
	if want := []string{"2026-11-13", "2026-11-20", "2026-11-27", "2026-12-04", "2026-12-11", "2026-12-18"}; !slices.Equal(dates, want) {
		t.Errorf("the pages hold %q, want %q", dates, want)
	}

	e = newEnv(t, withFake(func(f *schwabtest.Server) { f.Override(schwabtest.ChainsRoute, schwabtest.TooBigBody) }))
	r = e.call("get_option_chain", `{"symbol":"AAPL","to":"2026-12-18"}`)
	if !r.isError || !strings.HasPrefix(r.text, "[too_big]") || asked(e, schwabtest.ChainsRoute) != 3 {
		t.Errorf("a chain too big, %d asks: %s", asked(e, schwabtest.ChainsRoute), r.text)
	}
}

// leakChain is a whole chain whose texts hold account numbers, as a
// planting: a contract's description and deliverable, the underlying's
// name and exchange, a root that is one, and an OCC symbol whose strike is
// one.
func leakChain() string {
	contract := func(symbol, root, strike string) string {
		return `{"putCall":"CALL","symbol":"` + symbol + `","description":"LEAK 12/18/2026 50.00 C ` + individual + `",` +
			`"exchangeName":"OPR","bid":1.5,"ask":1.6,"last":1.55,"mark":1.55,"bidSize":1,"askSize":1,"bidAskSize":"1X1",` +
			`"lastSize":1,"highPrice":1.6,"lowPrice":1.5,"openPrice":1.5,"closePrice":1.4,"totalVolume":10,` +
			`"tradeTimeInLong":1794604686917,"quoteTimeInLong":1794604799880,"netChange":0.15,"volatility":30.0,"delta":0.5,` +
			`"gamma":0.01,"theta":-0.01,"vega":0.02,"rho":0.01,"openInterest":5,"timeValue":1.55,"theoreticalOptionValue":1.5,` +
			`"theoreticalVolatility":29.0,"optionDeliverablesList":[{"symbol":"LEAK","assetType":"STOCK","deliverableUnits":100.0,` +
			`"currencyType":null}],"strikePrice":` + strike + `,"expirationDate":"2026-12-18T21:00:00.000+00:00",` +
			`"daysToExpiration":35,"expirationType":"S","lastTradingDay":1797642000000,"multiplier":100.0,"settlementType":"P",` +
			`"deliverableNote":"100 LEAK for ` + options + `","percentChange":10.7,"markChange":0.15,"markPercentChange":10.7,` +
			`"intrinsicValue":0.0,"extrinsicValue":1.55,"optionRoot":"` + root + `","exerciseType":"A","high52Week":3.0,` +
			`"low52Week":0.5,"inTheMoney":false,"mini":false,"nonStandard":false,"pennyPilot":true}`
	}
	return `{"symbol":"LEAK","status":"SUCCESS","underlying":{"symbol":"LEAK","description":"LEAK HOLDINGS ` + options + `",` +
		`"change":0.1,"percentChange":0.2,"close":50.0,"quoteTime":1794604799917,"tradeTime":1794604794834,"bid":50.0,` +
		`"ask":50.1,"last":50.05,"mark":50.05,"markChange":0.05,"markPercentChange":0.1,"bidSize":1,"askSize":1,` +
		`"highPrice":50.2,"lowPrice":49.9,"openPrice":50.0,"totalVolume":1000,"exchangeName":"EXCH ` + individual + `",` +
		`"fiftyTwoWeekHigh":60.0,"fiftyTwoWeekLow":40.0,"delayed":false},"strategy":"SINGLE","interval":0.0,` +
		`"isDelayed":false,"isIndex":false,"interestRate":3.9,"underlyingPrice":50.05,"volatility":29.0,"daysToExpiration":0.0,` +
		`"numberOfContracts":3,"assetMainType":"EQUITY","assetSubType":"COE","isChainTruncated":false,` +
		`"callExpDateMap":{"2026-12-18:35":{"50.0":[` + contract("LEAK  261218C00050000", "LEAK", "50.0") + `],` +
		`"55.0":[` + contract("LEAK  261218C00055000", options, "55.0") + `],` +
		`"29470.135":[` + contract("LEAK  261218C"+individual, "LEAK", "29470.135") + `]}},"putExpDateMap":{}}`
}

// chainPlantings plant account numbers where a chain holds text from
// outside, in a root and in an OCC symbol's strike, and where an
// expiration chain names its roots.
var chainPlantings = []func(t *testing.T, w *leakWorld){func(_ *testing.T, w *leakWorld) {
	w.opts = append(w.opts, withFake(func(f *schwabtest.Server) {
		f.SetChains(leakChain())
		f.SetExpirationChain("LEAK", `{"expirationList":[{"expirationDate":"2026-12-18","daysToExpiration":35,"expirationType":"S",`+
			`"settlementType":"P","optionRoots":"LEAK,`+options+`","standard":true}],"status":null}`)
	}))
	w.masked = append(w.masked, "LEAK 12/18/2026 50.00 C ...135", "100 LEAK for ...398", "LEAK HOLDINGS ...398", "EXCH ...135")
	w.sides = append(w.sides, leakSide{
		name: "Schwab refuses option data",
		opts: func(string) []envOption {
			return []envOption{withFake(func(f *schwabtest.Server) {
				f.Override(schwabtest.ChainsRoute, schwabtest.NotAuthorized)
				f.Override(schwabtest.ExpirationChainRoute, schwabtest.NotAuthorized)
			})}
		},
		calls: []leakCall{
			{tool: "get_option_chain", args: `{"symbol":"AAPL"}`},
			{tool: "get_option_expirations", args: `{"symbol":"AAPL"}`},
		},
	})
}}

// chainLeakCalls are the option tools' calls of TestNoAccountNumberLeaks.
var chainLeakCalls = []leakCall{
	{tool: "get_option_chain", args: `{"symbol":"LEAK","to":"2026-12-18","detail":"full"}`},
	{tool: "get_option_chain", args: `{"symbol":"29470135"}`},
	{tool: "get_option_expirations", args: `{"symbol":"LEAK","detail":"full"}`},
	{tool: "get_option_expirations", args: `{"symbol":"LEAK` + options + `"}`},
}

// A planted chain's contract whose symbol's strike or root is an account
// number shows neither, and its group's root is none.
func TestChainSymbolsHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) { f.SetChains(leakChain()) }))
	r := e.call("get_option_chain", `{"symbol":"LEAK","to":"2026-12-18"}`)
	if r.isError {
		t.Fatal(r.text)
	}
	if strings.Contains(r.text, individual) || strings.Contains(r.text, options) {
		t.Fatalf("an account number in %s", r.text)
	}
	if c := contractOf(r, "2026-12-18", 29470.135, "call"); c == nil || c["symbol"] != nil {
		t.Errorf("the contract whose strike is an account number: %v", c)
	}
	// The root that is an account number gives way to the OCC symbol's.
	if got := groupsOf(r); !slices.Equal(got, []string{"2026-12-18 LEAK 50C,55C,29470.135C"}) {
		t.Errorf("groups %q", got)
	}
}

// A chain's expiration key that is a known account number in two groups,
// joined by a tab or a no-break space, which mask.Text joins as it joins
// a plain space, is masked where its problem quotes it: in the warning and
// in detail.problems.
func TestChainKeysHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	for _, space := range []string{`\t`, "\xc2\xa0"} {
		key := individual[:4] + space + individual[4:]
		body := strings.Replace(leakChain(), `"callExpDateMap":{"2026-12-18:35":`, `"callExpDateMap":{"`+key+`":`, 1)
		e := newEnv(t, withFake(func(f *schwabtest.Server) {
			f.Override(schwabtest.ChainsRoute, schwabtest.Answer(http.StatusOK, body, "Content-Type", "application/json"))
		}))
		r := e.call("get_option_chain", `{"symbol":"LEAK","to":"2026-12-18","detail":"full"}`)
		if r.isError {
			t.Fatal(r.text)
		}
		d, _ := r.value["detail"].(map[string]any)
		said := fmt.Sprint(d["problems"], r.value["warnings"])
		if strings.Contains(said, individual[:4]) || strings.Count(said, `the expiration key "...135"`) != 2 {
			t.Errorf("%q: %s", key, said)
		}
	}
}

// An expiration chain's roots show none that could hold an account number,
// as a session's first call, before the server knows the numbers: one
// shaped as an OCC symbol, whose strike would pass as a symbol's, or of
// digits in a run. A null or a number in the list is no expiration.
func TestExpirationRootsHoldNoAccountNumber(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.ExpirationChainRoute, schwabtest.Answer(http.StatusOK, `{"expirationList":[{"expirationDate":"2026-12-18",`+
			`"daysToExpiration":35,"expirationType":"S","settlementType":"P","optionRoots":"LEAK,LEAK  261218C`+individual+`,LEAK`+
			individual+`","standard":true},null,5],"status":null}`, "Content-Type", "application/json"))
	}))
	r := e.call("get_option_expirations", `{"symbol":"LEAK","detail":"full"}`)
	if r.isError || strings.Contains(r.text, individual) || fmt.Sprint(r.value["roots"]) != "[LEAK]" || !slices.Equal(expirationsOf(r), []string{"2026-12-18"}) {
		t.Errorf("roots %v, dates %q: %s", r.value["roots"], expirationsOf(r), r.text)
	}
	if es, _ := r.value["expirations"].([]any); len(es) != 1 || !slices.Equal(r.warnings(), []string{"problems"}) {
		t.Errorf("the expirations %v, warned %q", es, r.warnings())
	}
}

// The underlying of an index's chain, as Schwab sent $SPX's on 2026-05-01,
// has a bid and ask 47 points apart, which are no market, a mark that is
// its last and a mark change of 0 beside a change of 21.11: all null, as
// get_quotes shows an index, with its sizes of 0; its last and change stay.
func TestOptionChainIndexUnderlying(t *testing.T) {
	t.Parallel()
	underlying := `{"symbol":"$SPX","description":"S & P 500 INDEX","bid":7199.46,"ask":7246.78,"last":7230.12,` +
		`"mark":7230.12,"bidSize":0,"askSize":0,"change":21.11,"percentChange":0.29,"markChange":0.0,"markPercentChange":0.0,` +
		`"openPrice":7210.0,"highPrice":7240.0,"lowPrice":7200.0,"close":7209.01,"totalVolume":2930613579,` +
		`"fiftyTwoWeekHigh":7300.0,"fiftyTwoWeekLow":5000.0,"exchangeName":"Index","delayed":false,` +
		`"quoteTime":1777669620000,"tradeTime":1777669620000}`
	chain := `{"symbol":"$SPX","status":"SUCCESS","underlying":` + underlying + `,"strategy":"SINGLE","interval":0.0,` +
		`"isDelayed":false,"isIndex":true,"interestRate":3.9,"underlyingPrice":7230.12,"volatility":29.0,` +
		`"daysToExpiration":0.0,"dividendYield":-1.0,"numberOfContracts":0,"assetMainType":"INDEX","assetSubType":"",` +
		`"isChainTruncated":false,"callExpDateMap":{},"putExpDateMap":{}}`
	e := newEnv(t, withFake(func(f *schwabtest.Server) { f.SetChains(chain) }))
	r := e.call("get_option_chain", map[string]any{"symbol": "$SPX", "detail": "full"})
	d, _ := r.value["detail"].(map[string]any)
	u, _ := d["underlying"].(map[string]any)
	if u == nil {
		t.Fatalf("no underlying: %s", r.text)
	}
	for _, k := range []string{"bid", "ask", "mark", "mark_change", "mark_change_pct", "bid_size", "ask_size"} {
		if u[k] != nil {
			t.Errorf("the index's %s is %v, want null", k, u[k])
		}
	}
	if u["last"] != 7230.12 || u["change"] != 21.11 || u["volume"] != 2930613579.0 {
		t.Errorf("the index's quote: %v", u)
	}
	q := e.call("get_quotes", map[string]any{"symbols": []string{"$SPX"}})
	qs, _ := q.value["quotes"].([]any)
	if len(qs) != 1 {
		t.Fatalf("get_quotes: %s", q.text)
	}
	if m, _ := qs[0].(map[string]any); m["bid"] != nil || m["ask"] != nil || m["mark"] != nil {
		t.Errorf("get_quotes shows the index's market: %v", m)
	}
}

// A chain of $SPX, whose SPX and SPXW share the third Friday, pages by
// date and root: each group once, in order, and a page that ends between
// a date's two roots asks Schwab again from that date.
func TestOptionChainRoots(t *testing.T) {
	t.Parallel()
	contract := func(root, date, side string, strike int) string {
		d := date[2:4] + date[5:7] + date[8:10]
		symbol := fmt.Sprintf("%-6s%s%s%08d", root, d, side[:1], strike*1000)
		return `{"putCall":"` + side + `","symbol":"` + symbol + `","description":"` + root + `","exchangeName":"OPR","bid":10.0,` +
			`"ask":10.5,"last":10.2,"mark":10.25,"bidSize":5,"askSize":5,"bidAskSize":"5X5","lastSize":1,"highPrice":11.0,` +
			`"lowPrice":9.0,"openPrice":9.5,"closePrice":9.8,"totalVolume":100,"tradeTimeInLong":1794604686917,` +
			`"quoteTimeInLong":1794604799880,"netChange":0.4,"volatility":15.0,"delta":0.5,"gamma":0.001,"theta":-1.0,` +
			`"vega":3.0,"rho":0.5,"openInterest":1000,"timeValue":10.2,"theoreticalOptionValue":10.1,"theoreticalVolatility":29.0,` +
			`"optionDeliverablesList":[{"symbol":"$SPX","assetType":"INDEX","deliverableUnits":100.0,"currencyType":null}],` +
			`"strikePrice":` + strconv.Itoa(strike) + `.0,"expirationDate":"` + date + `T21:00:00.000+00:00","daysToExpiration":0,` +
			`"expirationType":"W","lastTradingDay":1797642000000,"multiplier":100.0,"settlementType":"P","deliverableNote":"",` +
			`"percentChange":4.0,"markChange":0.45,"markPercentChange":4.6,"intrinsicValue":0.0,"extrinsicValue":10.2,` +
			`"optionRoot":"` + root + `","exerciseType":"E","high52Week":50.0,"low52Week":1.0,"inTheMoney":false,"mini":false,` +
			`"nonStandard":false,"pennyPilot":false}`
	}
	expiration := func(date string, days int, roots ...string) string {
		var sides [2][]string
		for i, side := range []string{"CALL", "PUT"} {
			var strikes []string
			for _, k := range []int{5990, 6000, 6010} {
				var cs []string
				for _, root := range roots {
					cs = append(cs, contract(root, date, side, k))
				}
				strikes = append(strikes, fmt.Sprintf(`"%d.0":[%s]`, k, strings.Join(cs, ",")))
			}
			sides[i] = append(sides[i], fmt.Sprintf(`"%s:%d":{%s}`, date, days, strings.Join(strikes, ",")))
		}
		return sides[0][0] + "\x00" + sides[1][0]
	}
	var calls, puts []string
	for _, x := range []string{
		expiration("2026-11-16", 3, "SPXW"), expiration("2026-11-17", 4, "SPXW"), expiration("2026-11-20", 7, "SPX", "SPXW"),
		expiration("2026-11-23", 10, "SPXW"),
	} {
		c, p, _ := strings.Cut(x, "\x00")
		calls, puts = append(calls, c), append(puts, p)
	}
	chain := `{"symbol":"$SPX","status":"SUCCESS","underlying":null,"strategy":"SINGLE","interval":0.0,"isDelayed":false,` +
		`"isIndex":true,"interestRate":3.9,"underlyingPrice":5995.0,"volatility":29.0,"daysToExpiration":0.0,` +
		`"dividendYield":-1.0,"numberOfContracts":30,"assetMainType":"INDEX","assetSubType":"","isChainTruncated":false,` +
		`"callExpDateMap":{` + strings.Join(calls, ",") + `},"putExpDateMap":{` + strings.Join(puts, ",") + `}}`
	e := newEnv(t, withFake(func(f *schwabtest.Server) { f.SetChains(chain) }), withOptions(func(o *Options) { o.PageBytes = 2600 }))
	args := map[string]any{"symbol": "$SPX", "strike_count": 3, "to": "2026-11-30"}
	var groups, froms []string
	var pages [][]string
	for range 10 {
		r := e.call("get_option_chain", args)
		if r.isError {
			t.Fatal(r.text)
		}
		pages = append(pages, groupsOf(r))
		groups = append(groups, groupsOf(r)...)
		froms = append(froms, lastQuery(t, e, schwabtest.ChainsRoute).Get("fromDate"))
		if r.value["next_cursor"] == nil {
			break
		}
		args["cursor"] = r.value["next_cursor"]
	}
	want := []string{
		"2026-11-16 SPXW 5990CP,6000CP,6010CP", "2026-11-17 SPXW 5990CP,6000CP,6010CP", "2026-11-20 SPX 5990CP,6000CP,6010CP",
		"2026-11-20 SPXW 5990CP,6000CP,6010CP", "2026-11-23 SPXW 5990CP,6000CP,6010CP",
	}
	if !slices.Equal(groups, want) || len(froms) < 3 {
		t.Fatalf("the pages hold %q, asked from %q; want %q", groups, froms, want)
	}
	// A page ended between the third Friday's roots, and the next asked
	// from that Friday.
	between := slices.IndexFunc(pages[:len(pages)-1], func(p []string) bool { return len(p) > 0 && p[len(p)-1] == want[2] })
	if between < 0 || froms[between+1] != "2026-11-20" || pages[between+1][0] != want[3] {
		t.Errorf("pages %q, asked from %q: no page ended between SPX and SPXW of 2026-11-20", pages, froms)
	}
}

// A chain names the previous close prev_close, as get_quotes does, for the
// underlying and each contract: close is a bar's own close, which a model
// would read as the day's, after the close as well.
func TestChainPrevCloseIsTheQuotes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	q := e.call("get_quotes", `{"symbols":["AAPL"]}`)
	r := e.call("get_option_chain", `{"symbol":"AAPL","detail":"full","strike_count":2,"to":"2026-11-13"}`)
	if q.isError || r.isError {
		t.Fatal(q.text, r.text)
	}
	quotes, _ := quotesOf(q)
	d, _ := r.value["detail"].(map[string]any)
	u, _ := d["underlying"].(map[string]any)
	if _, ok := u["close"]; ok || u["prev_close"] == nil || u["prev_close"] != quotes["AAPL"]["prev_close"] {
		t.Errorf("the underlying's previous close %v, get_quotes' %v: %v", u["prev_close"], quotes["AAPL"]["prev_close"], u)
	}
	c := contractOf(r, "2026-11-13", 230, "call")
	cd, _ := c["detail"].(map[string]any)
	if _, ok := cd["close"]; ok || cd["prev_close"] == nil {
		t.Errorf("the contract's previous close: %v", cd)
	}
}

// chainSizeCases are the option tools' cases of TestSizeCap: a chain of
// many expirations of the most strikes, in each detail, pages within the
// budget and loses no group.
var chainSizeCases = []sizeCase{{name: "get_option_chain pages", opts: []envOption{withFake(func(f *schwabtest.Server) {
	f.SetChains(bigChain())
})}, run: func(t *testing.T, e *env) {
	for _, tc := range []struct {
		detail string
		count  int
	}{{"compact", chainStrikesMax}, {"full", chainStrikesFull}} {
		args := map[string]any{"symbol": "BIG", "strike_count": tc.count, "to": "2026-11-24", "detail": tc.detail}
		var dates []string
		for page := 0; ; page++ {
			r := e.call("get_option_chain", args)
			if r.isError {
				t.Fatal(r.text)
			}
			g := groupsOf(r)
			if len(g) == 0 {
				t.Fatalf("%s: page %d holds no group", tc.detail, page)
			}
			for _, x := range g {
				if n := len(strings.Split(strings.Fields(x)[2], ",")); n != tc.count {
					t.Errorf("%s: %s holds %d strikes, want %d", tc.detail, strings.Fields(x)[0], n, tc.count)
				}
				dates = append(dates, strings.Fields(x)[0])
			}
			if cut, _ := r.value["cut"].([]any); len(cut) > 0 {
				t.Errorf("%s: page %d was cut: %v", tc.detail, page, cut)
			}
			if r.value["next_cursor"] == nil {
				break
			}
			args["cursor"] = r.value["next_cursor"]
		}
		if len(dates) != bigDates || len(slices.Compact(slices.Clone(dates))) != bigDates || !slices.IsSorted(dates) {
			t.Errorf("%s: the pages hold %d groups: %q", tc.detail, len(dates), dates)
		}
	}
}}}

// bigDates is how many expirations bigChain has.
const bigDates = 8

// bigChain is a whole chain of BIG: an expiration on each of the 8
// weekdays from 2026-11-13 to 2026-11-24, as an index's dailies are, of
// 41 strikes about its price, 500, calls and puts.
func bigChain() string {
	var calls, puts []string
	day := 13
	month := 11
	n := 0
	for len(calls) < bigDates {
		date := fmt.Sprintf("2026-%02d-%02d", month, day)
		weekday := (5 + n) % 7 // 2026-11-13 is a Friday
		n++
		day++
		if month == 11 && day > 30 {
			month, day = 12, 1
		}
		if weekday == 6 || weekday == 0 {
			continue
		}
		var cs, ps []string
		for k := range 41 {
			strike := 480 + k
			for _, side := range []string{"C", "P"} {
				put := side == "P"
				c := fmt.Sprintf(`{"putCall":"%s","symbol":"BIG   %s%s%08d","description":"BIG %s/%s/2026 %d.00 %s",`+
					`"exchangeName":"OPR","bid":12.15,"ask":12.35,"last":12.25,"mark":12.25,"bidSize":120,"askSize":135,`+
					`"bidAskSize":"120X135","lastSize":3,"highPrice":13.5,"lowPrice":11.25,"openPrice":12.0,"closePrice":11.85,`+
					`"totalVolume":12345,"tradeTimeInLong":1794604686917,"quoteTimeInLong":1794604799880,"netChange":0.4,`+
					`"volatility":18.725,"delta":0.512,"gamma":0.018,"theta":-0.254,"vega":0.416,"rho":0.087,"openInterest":23456,`+
					`"timeValue":12.25,"theoreticalOptionValue":12.275,"theoreticalVolatility":29.0,"optionDeliverablesList":`+
					`[{"symbol":"BIG","assetType":"STOCK","deliverableUnits":100.0,"currencyType":null}],"strikePrice":%d.0,`+
					`"expirationDate":"%sT21:00:00.000+00:00","daysToExpiration":%d,"expirationType":"W","lastTradingDay":1797642000000,`+
					`"multiplier":100.0,"settlementType":"P","deliverableNote":"100 BIG","percentChange":3.38,"markChange":0.4,`+
					`"markPercentChange":3.38,"intrinsicValue":-1.5,"extrinsicValue":13.75,"optionRoot":"BIG","exerciseType":"A",`+
					`"high52Week":45.5,"low52Week":1.25,"inTheMoney":false,"mini":false,"nonStandard":false,"pennyPilot":true,`+
					`"breakEven":%d.25,"ssid":146577764}`,
					map[bool]string{false: "CALL", true: "PUT"}[put], strings.ReplaceAll(date[2:], "-", ""), side, strike*1000,
					date[5:7], date[8:10], strike, side, strike, date, n-1, strike)
				if put {
					ps = append(ps, fmt.Sprintf(`"%d.0":[%s]`, strike, c))
				} else {
					cs = append(cs, fmt.Sprintf(`"%d.0":[%s]`, strike, c))
				}
			}
		}
		key := fmt.Sprintf(`"%s:%d"`, date, n-1)
		calls = append(calls, key+":{"+strings.Join(cs, ",")+"}")
		puts = append(puts, key+":{"+strings.Join(ps, ",")+"}")
	}
	return `{"symbol":"BIG","status":"SUCCESS","underlying":null,"strategy":"SINGLE","interval":0.0,"isDelayed":false,` +
		`"isIndex":false,"interestRate":3.9,"underlyingPrice":500.0,"volatility":29.0,"daysToExpiration":0.0,` +
		`"numberOfContracts":656,"assetMainType":"EQUITY","assetSubType":"ETF","isChainTruncated":false,` +
		`"callExpDateMap":{` + strings.Join(calls, ",") + `},"putExpDateMap":{` + strings.Join(puts, ",") + `}}`
}
