package schwabtest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// chainDay is the day of chains.json, the close of 2026-11-13, in New
// York.
var chainDay = time.Date(2026, 11, 13, 21, 40, 0, 0, time.UTC)

// chainsPath returns the path of a request of an option chain.
func chainsPath(q url.Values) string { return "/marketdata/v1/chains?" + q.Encode() }

// servedChain is an answer of an option chain, read: each side's
// expiration and strike keys, with each contract's symbol,
// daysToExpiration and inTheMoney.
type servedChain struct {
	Symbol            string          `json:"symbol"`
	NumberOfContracts int             `json:"numberOfContracts"`
	Underlying        json.RawMessage `json:"underlying"`
	// The members that an empty chain sends as 0.
	UnderlyingPrice  float64 `json:"underlyingPrice"`
	InterestRate     float64 `json:"interestRate"`
	Volatility       float64 `json:"volatility"`
	DaysToExpiration float64 `json:"daysToExpiration"`
	DividendYield    float64 `json:"dividendYield"`
	Calls            map[string]map[string][]struct {
		Symbol           string `json:"symbol"`
		DaysToExpiration int    `json:"daysToExpiration"`
		InTheMoney       bool   `json:"inTheMoney"`
	} `json:"callExpDateMap"`
	Puts map[string]map[string][]struct {
		Symbol           string `json:"symbol"`
		DaysToExpiration int    `json:"daysToExpiration"`
		InTheMoney       bool   `json:"inTheMoney"`
	} `json:"putExpDateMap"`
}

// shape returns c's sides as text: each expiration key, and its strike
// keys, in key order.
func (c servedChain) shape() (calls, puts []string) {
	for _, side := range []struct {
		m map[string]map[string][]struct {
			Symbol           string `json:"symbol"`
			DaysToExpiration int    `json:"daysToExpiration"`
			InTheMoney       bool   `json:"inTheMoney"`
		}
		out *[]string
	}{{c.Calls, &calls}, {c.Puts, &puts}} {
		for _, e := range slices.Sorted(mapKeys(side.m)) {
			strikes := slices.Sorted(mapKeys(side.m[e]))
			*side.out = append(*side.out, e+" "+strings.Join(strikes, ","))
		}
	}
	return calls, puts
}

// mapKeys yields the keys of m.
func mapKeys[V any](m map[string]V) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// The chain of chains.json is filtered by each request as Schwab is
// reported to filter it: the side, the window of dates, the strikes about
// the price, one strike, in or out of the money, and the underlying's
// quote; the days are counted from the fake's clock, and the members it
// does not change come as given, but for the figures that a chain without
// contracts sends as 0.
func TestChainsAnswer(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	s.SetNow(func() time.Time { return chainDay })
	read := func(q url.Values) (servedChain, string) {
		t.Helper()
		rec := get(chainsPath(q))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", q.Encode(), rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusOK)
		var c servedChain
		if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
			t.Fatalf("%s: %v", q.Encode(), err)
		}
		return c, rec.Body.String()
	}

	// The whole chain, with its quote, is the fixture itself.
	whole := url.Values{"symbol": {"AAPL"}, "includeUnderlyingQuote": {"true"}}
	if _, body := read(whole); compact(t, []byte(body)) != compact(t, Fixture(t, "chains.json")) {
		t.Errorf("the whole chain differs from chains.json")
	}

	for _, tc := range []struct {
		name        string
		q           url.Values
		calls, puts []string
	}{
		{
			"calls of one day",
			url.Values{"symbol": {"AAPL"}, "contractType": {"CALL"}, "fromDate": {"2026-11-20"}, "toDate": {"2026-11-20"}},
			[]string{"2026-11-20:7 220.0,225.0,230.0,235.0,240.0,245.0,250.0"},
			nil,
		},
		{
			"puts, four strikes about the price",
			url.Values{"symbol": {"AAPL"}, "contractType": {"PUT"}, "strikeCount": {"4"}, "toDate": {"2026-11-20"}},
			nil,
			[]string{"2026-11-13:0 225.0,230.0,235.0,240.0", "2026-11-20:7 225.0,230.0,235.0,240.0"},
		},
		{
			"an odd count, one more above",
			url.Values{"symbol": {"AAPL"}, "strikeCount": {"3"}, "fromDate": {"2026-12-18"}},
			[]string{"2026-12-18:35 230.0,240.0,250.0"},
			[]string{"2026-12-18:35 230.0,240.0,250.0"},
		},
		{"no strikes", url.Values{"symbol": {"AAPL"}, "strikeCount": {"0"}}, nil, nil},
		{
			"one strike, only where listed",
			url.Values{"symbol": {"AAPL"}, "strike": {"220"}, "contractType": {"CALL"}},
			[]string{"2026-11-20:7 220.0", "2026-12-18:35 220.0"},
			nil,
		},
		{
			"a strike count beside a strike, which goes",
			url.Values{"symbol": {"AAPL"}, "strikeCount": {"2"}, "strike": {"220"}, "toDate": {"2026-11-13"}},
			[]string{"2026-11-13:0 230.0,235.0"},
			[]string{"2026-11-13:0 230.0,235.0"},
		},
		{
			"in the money",
			url.Values{"symbol": {"AAPL"}, "range": {"ITM"}, "toDate": {"2026-11-13"}},
			[]string{"2026-11-13:0 225.0,230.0"},
			[]string{"2026-11-13:0 235.0,240.0,245.0"},
		},
		{
			"out of the money",
			url.Values{"symbol": {"AAPL"}, "range": {"OTM"}, "toDate": {"2026-11-13"}},
			[]string{"2026-11-13:0 235.0,240.0,245.0"},
			[]string{"2026-11-13:0 225.0,230.0"},
		},
		{
			"a month",
			url.Values{"symbol": {"AAPL"}, "expMonth": {"DEC"}, "contractType": {"CALL"}, "strikeCount": {"2"}},
			[]string{"2026-12-04:21 230.0,235.0", "2026-12-11:28 230.0,235.0", "2026-12-18:35 230.0,240.0"},
			nil,
		},
		{"a window without expirations", url.Values{"symbol": {"AAPL"}, "fromDate": {"2026-11-14"}, "toDate": {"2026-11-19"}}, nil, nil},
		{
			"standard contracts",
			url.Values{"symbol": {"AAPL"}, "optionType": {"S"}, "strikeCount": {"1"}, "toDate": {"2026-11-13"}},
			[]string{"2026-11-13:0 235.0"},
			[]string{"2026-11-13:0 235.0"},
		},
		{"other contracts", url.Values{"symbol": {"AAPL"}, "optionType": {"NS"}}, nil, nil},
	} {
		c, _ := read(tc.q)
		calls, puts := c.shape()
		if !slices.Equal(calls, tc.calls) || !slices.Equal(puts, tc.puts) {
			t.Errorf("%s: calls %q, puts %q; want %q and %q", tc.name, calls, puts, tc.calls, tc.puts)
		}
		n := 0
		for _, m := range []map[string]map[string][]struct {
			Symbol           string `json:"symbol"`
			DaysToExpiration int    `json:"daysToExpiration"`
			InTheMoney       bool   `json:"inTheMoney"`
		}{c.Calls, c.Puts} {
			for e, strikes := range m {
				for _, list := range strikes {
					for _, k := range list {
						n++
						if !strings.HasSuffix(e, ":"+itoa(k.DaysToExpiration)) {
							t.Errorf("%s: %s of %s has %d days", tc.name, k.Symbol, e, k.DaysToExpiration)
						}
					}
				}
			}
		}
		if c.NumberOfContracts != n || string(c.Underlying) != "null" || c.Symbol != "AAPL" {
			t.Errorf("%s: numberOfContracts %d of %d, underlying %s, symbol %q", tc.name, c.NumberOfContracts, n, c.Underlying, c.Symbol)
		}
		figures := []float64{c.UnderlyingPrice, c.InterestRate, c.Volatility, c.DaysToExpiration, c.DividendYield}
		want := []float64{234.7, 3.882, 29, 0, 0.44}
		if n == 0 {
			want = make([]float64, len(want))
		}
		if !slices.Equal(figures, want) {
			t.Errorf("%s: %d contracts, with the figures %v, want %v", tc.name, n, figures, want)
		}
	}

	// A chain without contracts keeps the underlying's quote it was asked
	// for, as Schwab's did.
	c, _ := read(url.Values{"symbol": {"AAPL"}, "fromDate": {"2026-11-14"}, "toDate": {"2026-11-19"}, "includeUnderlyingQuote": {"true"}})
	var u struct {
		Symbol string  `json:"symbol"`
		Last   float64 `json:"last"`
	}
	if err := json.Unmarshal(c.Underlying, &u); err != nil || c.NumberOfContracts != 0 || u.Symbol != "AAPL" || u.Last != 234.7 || c.UnderlyingPrice != 0 {
		t.Errorf("an empty window with the quote: underlying %s, price %v", c.Underlying, c.UnderlyingPrice)
	}

	// A week later, the days are counted from then, and what expired is
	// gone.
	s.SetNow(func() time.Time { return chainDay.AddDate(0, 0, 7) })
	c, _ = read(url.Values{"symbol": {"AAPL"}, "contractType": {"CALL"}, "strikeCount": {"1"}})
	if calls, _ := c.shape(); !slices.Equal(calls, []string{
		"2026-11-20:0 235.0", "2026-11-27:7 235.0", "2026-12-04:14 235.0",
		"2026-12-11:21 235.0", "2026-12-18:28 240.0",
	}) {
		t.Errorf("a week later: %q", calls)
	}
}

// itoa writes n.
func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// A request that Schwab refuses gets its 400, in Market Data's form: a
// symbol it does not know, in its case too, a fromDate before the fake's
// day or after toDate, a date or count that is no such thing, a value of
// no closed list, a future, a currency pair or an option; and range NTM,
// which the fake does not serve. A fund that the world quotes without a
// chain gets a chain without contracts, with its quote when asked.
func TestChainsRefused(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	s.SetNow(func() time.Time { return chainDay })
	for _, q := range []url.Values{
		{"symbol": {"ZQZQZ"}},
		{"symbol": {"aapl"}},
		{},
		{"symbol": {"AAPL"}, "fromDate": {"2026-11-12"}},
		{"symbol": {"AAPL"}, "fromDate": {"2026-11-20"}, "toDate": {"2026-11-19"}},
		{"symbol": {"AAPL"}, "toDate": {"2026-13-01"}},
		{"symbol": {"AAPL"}, "strikeCount": {"3.7"}},
		{"symbol": {"AAPL"}, "contractType": {"BOTH"}},
		{"symbol": {"AAPL"}, "range": {"ATM"}},
		{"symbol": {"AAPL"}, "expMonth": {"DECEMBER"}},
		{"symbol": {"AAPL"}, "optionType": {"X"}},
		{"symbol": {"AAPL"}, "strategy": {"VERTICAL"}},
		{"symbol": {"AAPL"}, "range": {"NTM"}},
		{"symbol": {"/ESZ26"}},
		{"symbol": {"EUR/USD"}},
		{"symbol": {"AAPL  261218C00200000"}},
	} {
		rec := get(chainsPath(q))
		var e struct {
			Errors []struct {
				Status string `json:"status"`
				Title  string `json:"title"`
			} `json:"errors"`
		}
		if rec.Code != http.StatusBadRequest || json.Unmarshal(rec.Body.Bytes(), &e) != nil || len(e.Errors) != 1 || e.Errors[0].Status != "400" {
			t.Errorf("%s: %d %s", q.Encode(), rec.Code, rec.Body)
		}
	}
	rec := get(chainsPath(url.Values{"symbol": {"SWPPX"}, "strikeCount": {"5"}}))
	var c servedChain
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &c) != nil || c.Symbol != "SWPPX" || c.NumberOfContracts != 0 ||
		len(c.Calls) != 0 || len(c.Puts) != 0 || !strings.Contains(rec.Body.String(), `"callExpDateMap":{}`) {
		t.Errorf("a fund without options: %d %s", rec.Code, rec.Body)
	}
	rec = get(chainsPath(url.Values{"symbol": {"SWPPX"}, "strikeCount": {"5"}, "includeUnderlyingQuote": {"true"}}))
	var u struct {
		Underlying map[string]any `json:"underlying"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil || len(u.Underlying) != 23 || u.Underlying["symbol"] != "SWPPX" ||
		u.Underlying["last"] == 0.0 || u.Underlying["delayed"] != false {
		t.Errorf("a fund without options, with its quote: %v %s", err, rec.Body)
	}
}

// SetChains takes a whole chain, which replaces its symbol's, whose dates
// are its expiration chain, and refuses what the fake cannot filter.
func TestSetChains(t *testing.T) {
	r := &recorder{TB: t}
	s, get := loggedIn(t, r)
	s.SetNow(func() time.Time { return chainDay })
	chain := `{"symbol":"XYZ","underlyingPrice":10.0,"numberOfContracts":2,"underlying":null,` +
		`"callExpDateMap":{"2026-12-18:35":{"10.0":[{"symbol":"XYZ   261218C00010000","daysToExpiration":35,"inTheMoney":false,` +
		`"optionRoot":"XYZ","expirationType":"S","settlementType":"P"},{"symbol":"XYZ1  261218C00010000","daysToExpiration":35,` +
		`"inTheMoney":true,"optionRoot":"XYZ1","nonStandard":true}]}},"putExpDateMap":{"2026-11-20:7":{"5.0":[{"optionRoot":"XYZ",` +
		`"nonStandard":true}]}}}`
	s.SetChains(chain)
	rec := get(chainsPath(url.Values{"symbol": {"XYZ"}, "range": {"ITM"}}))
	var c servedChain
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &c) != nil || c.NumberOfContracts != 1 ||
		len(c.Calls["2026-12-18:35"]["10.0"]) != 1 || c.Calls["2026-12-18:35"]["10.0"][0].Symbol != "XYZ1  261218C00010000" {
		t.Errorf("two roots at one strike, in the money: %d %s", rec.Code, rec.Body)
	}
	wantAnswer(t, get("/marketdata/v1/expirationchain?symbol=XYZ"), `{"expirationList":[{"expirationDate":"2026-11-20",`+
		`"daysToExpiration":7,"expirationType":"","settlementType":"","optionRoots":"XYZ","standard":false},{"expirationDate":`+
		`"2026-12-18","daysToExpiration":35,"expirationType":"S","settlementType":"P","optionRoots":"XYZ,XYZ1","standard":true}],"status":null}`)
	for _, bad := range []string{
		`[]`, `{"callExpDateMap":{},"putExpDateMap":{}}`, `{"symbol":"X","putExpDateMap":{}}`,
		`{"symbol":"X","callExpDateMap":[],"putExpDateMap":{}}`, `{"symbol":"X","callExpDateMap":{"soon":{}},"putExpDateMap":{}}`,
		`{"symbol":"X","callExpDateMap":{"2026-12-18:35":{"ten":[]}},"putExpDateMap":{}}`,
		`{"symbol":"X","callExpDateMap":{"2026-12-18:35":{"10.0":{}}},"putExpDateMap":{}}`,
	} {
		s.SetChains(bad)
		if errs := r.took(); len(errs) != 1 || !strings.Contains(errs[0], "SetChains") {
			t.Errorf("SetChains(%s): reported %q", bad, errs)
		}
	}
}

// The expiration chain of expirationchain.json comes from the fake's day
// on, each date's days counted from it; any other symbol has an empty
// list and a null status, as Schwab is reported to answer one it does not
// know.
func TestExpirationChainAnswer(t *testing.T) {
	r := &recorder{TB: t}
	s, get := loggedIn(t, r)
	s.LoadFixtures()
	s.SetNow(func() time.Time { return chainDay })
	rec := get("/marketdata/v1/expirationchain?symbol=AAPL")
	if rec.Code != http.StatusOK || compact(t, rec.Body.Bytes()) != compact(t, Fixture(t, "expirationchain.json")) {
		t.Errorf("AAPL on the fixture's day: %d %s", rec.Code, rec.Body)
	}
	wantFakeHeaders(t, rec.Header(), http.StatusOK)
	s.SetNow(func() time.Time { return chainDay.AddDate(0, 0, 8) })
	var a struct {
		List []struct {
			Date string `json:"expirationDate"`
			Days int    `json:"daysToExpiration"`
		} `json:"expirationList"`
	}
	rec = get("/marketdata/v1/expirationchain?symbol=AAPL")
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil || len(a.List) == 0 || a.List[0].Date != "2026-11-27" || a.List[0].Days != 6 ||
		!strings.HasSuffix(rec.Body.String(), "\"status\": null\n}\n") {
		t.Errorf("eight days later: %v %s", err, rec.Body)
	}
	for _, symbol := range []string{"ZQZQZ", "SWPPX", "aapl"} {
		wantAnswer(t, get("/marketdata/v1/expirationchain?symbol="+url.QueryEscape(symbol)), `{"expirationList":[],"status":null}`)
	}
	if rec := get("/marketdata/v1/expirationchain"); rec.Code != http.StatusBadRequest {
		t.Errorf("no symbol: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{`[]`, `{}`, `{"expirationList":{}}`, `{"expirationList":[5]}`, `{"expirationList":[{"expirationDate":"soon"}]}`} {
		s.SetExpirationChain("X", bad)
		if errs := r.took(); len(errs) != 1 || !strings.Contains(errs[0], "SetExpirationChain") {
			t.Errorf("SetExpirationChain(%s): reported %q", bad, errs)
		}
	}
}
