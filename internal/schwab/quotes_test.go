package schwab

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// decodeQuotes reads an answer of quotes in the order of its keys, each
// quote under its key; the errors entry's lists, an SSID as its number's
// text; and a key sent twice, of which the last copy counts in its place, a
// value that is no object, and an errors entry that is not an object of
// lists, as the answer's problems. Only an answer that is no object of JSON
// is an error.
func TestDecodeQuotes(t *testing.T) {
	q := func(symbol string) string { return withKeys(baseQuote, "symbol", strconv.Quote(symbol)) }
	bs := "\x5c" // a backslash, spelled so that no editor unescapes the keys below
	for _, tc := range []struct {
		name, body string
		keys       []string
		invalid    []string
		problems   []string
	}{
		{"in order", `{"B":` + q("B") + `,"A":` + q("A") + `}`, []string{"B", "A"}, nil, nil},
		{"with errors", ` {"A":` + q("A") + `,"errors":{"invalidSymbols":["X","Y"]}} `, []string{"A"}, []string{"X", "Y"}, nil},
		{
			"errors alone", `{"errors":{"invalidSymbols":["X"],"invalidCusips":["037833100"],"invalidSSIDs":[1973757747]}}`, nil,
			[]string{"X", "037833100", "1973757747"},
			nil,
		},
		{"errors with a key of no list", `{"errors":{"note":"x","invalidSymbols":null}}`, nil, nil, nil},
		{"empty", `{}`, nil, nil, nil},
		{
			"a key twice", `{"A":` + q("A") + `,"B":` + q("B") + `,"A":` + q("A2") + `}`,
			[]string{"B", "A"},
			nil,
			[]string{"A: Schwab sent it more than once; the last copy counts"},
		},
		{
			"errors twice", `{"errors":{"invalidSymbols":["X"]},"errors":{"invalidSymbols":["Y"]}}`, nil,
			[]string{"Y"},
			[]string{"errors: Schwab sent it more than once; the last copy counts"},
		},
		{"values that are no quotes", `{"A":null,"B":5,"C":[],"D":` + q("D") + `}`, []string{"D"}, nil, []string{
			"A: Schwab sent null where an object was expected",
			"B: Schwab sent a number where an object was expected",
			"C: Schwab sent an array where an object was expected",
		}},
		{"errors of no lists", `{"errors":{"invalidSymbols":"X","invalidSSIDs":[true,2]}}`, nil, []string{"2"}, []string{
			"errors.invalidSymbols: Schwab sent a string where an array was expected",
			"errors.invalidSSIDs: Schwab sent a boolean where a symbol was expected",
		}},
		{"errors not an object", `{"errors":["X"]}`, nil, nil, []string{"errors: Schwab sent an array where an object was expected"}},
		{
			"keys escaped", `{"` + bs + `u0041":` + q("A") + `,"B` + bs + `u0026C":` + q("B&C") + `,"` + bs + `u0024SPX":` + q("$SPX") + `}`,
			[]string{"A", "B&C", "$SPX"},
			nil,
			nil,
		},
		{
			"a key escaped, then sent plain", `{"` + bs + `u0041":` + q("A") + `,"B":` + q("B") + `,"A":` + q("A2") + `}`,
			[]string{"B", "A"},
			nil,
			[]string{"A: Schwab sent it more than once; the last copy counts"},
		},
		{
			"a key sent plain, then escaped", `{"A":` + q("A") + `,"` + bs + `u0041":` + q("A2") + `}`,
			[]string{"A"},
			nil,
			[]string{"A: Schwab sent it more than once; the last copy counts"},
		},
	} {
		a, err := decodeQuotes([]byte(tc.body))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		var keys []string
		for _, quote := range a.Quotes {
			keys = append(keys, quote.Key)
			if len(quote.Problems) > 0 || quote.Symbol == "" {
				t.Errorf("%s: the quote under %s: %+v", tc.name, quote.Key, quote)
			}
		}
		if !slices.Equal(keys, tc.keys) || !slices.Equal(a.Invalid, tc.invalid) || !slices.Equal(problemStrings(a.Problems), tc.problems) {
			t.Errorf("%s: keys %q, invalid %q, problems %q; want %q, %q, %q", tc.name, keys, a.Invalid, problemStrings(a.Problems),
				tc.keys, tc.invalid, tc.problems)
		}
	}
	for _, second := range []string{`"A"`, `"` + bs + `u0041"`} {
		if a, _ := decodeQuotes([]byte(`{"A":` + q("A") + `,` + second + `:` + q("A2") + `}`)); len(a.Quotes) != 1 || a.Quotes[0].Symbol != "A2" {
			t.Errorf("the last copy of a key, %s, does not count: %+v", second, a.Quotes)
		}
	}
	for _, body := range []string{``, `null`, `[]`, `"x"`, `{"A":`, `{"A":{}} {}`, `{"A":{}`} {
		if a, err := decodeQuotes([]byte(body)); err == nil {
			t.Errorf("decodeQuotes(%q) = %+v, want an error", body, a)
		}
	}
}

// A quote decodes leniently: a fundamental block that is no object is no
// block, with a problem, and its dates are read by hand, in either of
// Schwab's forms, their day the UTC date written.
func TestDecodeQuote(t *testing.T) {
	var q Quote
	if err := q.UnmarshalJSON([]byte(withKeys(baseQuote, "fundamental", `"x"`))); err != nil || q.Fundamental != nil ||
		!slices.Equal(problemStrings(q.Problems), []string{"fundamental: Schwab sent a string where an object was expected"}) {
		t.Errorf("a fundamental block that is a string: %+v, %q, %v", q.Fundamental, q.Problems, err)
	}
	body := withKeys(baseQuote, "fundamental", `{"avg10DaysVolume":3.01570298E8,"avg1YearVolume":0,"divAmount":1,"divFreq":4,`+
		`"divPayAmount":0.25,"divYield":0.5,"eps":6.13,"fundLeverageFactor":0,"peRatio":29.5,`+
		`"divExDate":"2024-05-10T04:00:00Z","nextDivExDate":"2026-11-10T00:00:00Z","divPayDate":"soon"}`)
	if err := q.UnmarshalJSON([]byte(body)); err != nil {
		t.Fatal(err)
	}
	f := q.Fundamental
	if f == nil || f.Avg10DaysVolume != 301570298 || DateOf(f.DivExDate) != "2024-05-10" || DateOf(f.NextDivExDate) != "2026-11-10" ||
		!f.DivPayDate.IsZero() || f.problems != nil {
		t.Errorf("the fundamental block: %+v", f)
	}
	if want := []string{`fundamental.divPayDate: Schwab sent "soon", which is not a time`}; !slices.Equal(problemStrings(q.Problems), want) {
		t.Errorf("problems %q, want %q", q.Problems, want)
	}
	if DateOf(time.Time{}) != "" {
		t.Error("DateOf of the zero time is not empty")
	}
}

// The quotes of quotes.json come back read: each asset type's blocks, an
// option's expiration, and times in Unix milliseconds, 0 for none.
func TestQuotesFixture(t *testing.T) {
	a, err := decodeQuotes(readTestdata(t, "quotes.json"))
	if err != nil || len(a.Problems) > 0 || !slices.Equal(a.Invalid, []string{"ZQZQZ"}) {
		t.Fatalf("%+v, %v", a, err)
	}
	by := map[string]Quote{}
	for _, q := range a.Quotes {
		if len(q.Problems) > 0 || q.Key != q.Symbol {
			t.Errorf("%s: %+v", q.Key, q)
		}
		by[q.Key] = q
	}
	aapl := by["AAPL"]
	if aapl.Quote == nil || aapl.Reference == nil || aapl.Fundamental == nil || aapl.Regular == nil || aapl.Extended == nil ||
		*aapl.Quote.LastPrice != 234.7 || aapl.Quote.TradeTime != 1795654781877 || DateOf(aapl.Fundamental.DivExDate) != "2026-11-10" {
		t.Errorf("AAPL: %+v", aapl)
	}
	if got := MillisTime(aapl.Quote.TradeTime); !got.Equal(time.Date(2026, 11, 26, 0, 59, 41, 877e6, time.UTC)) || got.Location() != time.UTC {
		t.Errorf("AAPL's trade time: %v", got)
	}
	option := by["AAPL  261218C00200000"]
	if r := option.Reference; r == nil || r.Expiration() != "2026-12-18" || *r.DaysToExpiration != 23 || option.Quote.IndQuoteTime != 0 ||
		!MillisTime(option.Quote.IndQuoteTime).IsZero() {
		t.Errorf("the option: %+v", option.Reference)
	}
	if spx := by["$SPX"]; spx.Quote.BidPrice != nil || spx.Fundamental == nil || spx.Fundamental.PERatio != 0 {
		t.Errorf("$SPX: %+v", spx)
	}
	if fx := by["EUR/USD"]; fx.SSID != 0 || fx.Reference.IsTradable == nil || *fx.Reference.IsTradable {
		t.Errorf("EUR/USD: %+v", fx)
	}
	if fund := by["SWPPX"]; fund.Quote.NAV == nil || DateOf(fund.Fundamental.DivExDate) != "2025-12-10" {
		t.Errorf("SWPPX: %+v", fund)
	}
}

// An option's expiration is its three numbers, or else its last day of
// trading's date in New York, or none.
func TestQuoteExpiration(t *testing.T) {
	last := time.Date(2026, 12, 18, 20, 0, 0, 0, newYork()).UnixMilli()
	for _, tc := range []struct {
		r    QuoteReference
		want Date
	}{
		{QuoteReference{ExpirationYear: 2026, ExpirationMonth: 12, ExpirationDay: 18}, "2026-12-18"},
		{QuoteReference{ExpirationYear: 2026, ExpirationMonth: 2, ExpirationDay: 30, LastTradingDay: last}, "2026-12-18"},
		{QuoteReference{ExpirationYear: 2026, ExpirationMonth: 13, ExpirationDay: 1}, ""},
		{QuoteReference{LastTradingDay: last}, "2026-12-18"},
		{QuoteReference{}, ""},
	} {
		if got := tc.r.Expiration(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.r, got, tc.want)
		}
	}
}

// Quotes asks for the symbols as given, joined by commas, and reads the
// answer in its order; a symbol that Schwab does not know is in Invalid,
// and a future's root comes under its contract. A request of no symbols,
// of more than MaxQuoteSymbols, or of one empty or with a comma, is
// refused before it is sent.
func TestClientQuotes(t *testing.T) {
	cl, f := fixturesClient(t)
	a, err := cl.Quotes(t.Context(), "SPY", "AAPL  261218C00200000", "/ES", "ZQZQZ", "AAPL")
	if err != nil || len(a.Problems) > 0 || !slices.Equal(a.Invalid, []string{"ZQZQZ"}) {
		t.Fatalf("%+v, %v", a, err)
	}
	var keys []string
	for _, q := range a.Quotes {
		keys = append(keys, q.Key)
	}
	if want := []string{"SPY", "AAPL  261218C00200000", "/ESZ26", "AAPL"}; !slices.Equal(keys, want) {
		t.Errorf("keys %q, want %q", keys, want)
	}
	rs := f.Requests()
	if r := rs[len(rs)-1]; r.Route != schwabtest.QuotesRoute || r.Query != "symbols=SPY%2CAAPL++261218C00200000%2C%2FES%2CZQZQZ%2CAAPL" {
		t.Errorf("the request: %+v", r)
	}

	many := make([]string, MaxQuoteSymbols+1)
	for i := range many {
		many[i] = "S" + strconv.Itoa(i)
	}
	calls := f.APICalls()
	for _, symbols := range [][]string{nil, many, {"AAPL", ""}, {" "}, {"AAPL,SPY"}} {
		if a, err := cl.Quotes(t.Context(), symbols...); err == nil {
			t.Errorf("Quotes(%d symbols, %.20q): %+v", len(symbols), symbols, a)
		}
	}
	if f.APICalls() != calls {
		t.Errorf("a refused request was sent")
	}
	if a, err := cl.Quotes(t.Context(), many[:MaxQuoteSymbols]...); err != nil || len(a.Invalid) != MaxQuoteSymbols {
		t.Errorf("%d symbols: %d invalid, %v", MaxQuoteSymbols, len(a.Invalid), err)
	}

	f.Override(schwabtest.QuotesRoute, answer(200, `[{"symbol":"AAPL"}]`))
	var de *decodeError
	if _, err := cl.Quotes(t.Context(), "AAPL"); !errors.As(err, &de) || !strings.Contains(err.Error(), "decoding the quotes: the answer is an array, not an object") {
		t.Errorf("a list for an answer: %v", err)
	}
	f.Override(schwabtest.QuotesRoute, schwabtest.NotAuthorized)
	var e *Error
	if _, err := cl.Quotes(t.Context(), "AAPL"); !errors.As(err, &e) || e.Status != 401 {
		t.Errorf("a 401: %v", err)
	}
}
