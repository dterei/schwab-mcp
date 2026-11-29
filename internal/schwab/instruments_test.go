package schwab

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// baseInstrumentAnswer is the answer of a search that found nothing.
const baseInstrumentAnswer = `{}`

// baseMarketInstrument is an instrument with every key that Schwab sends
// on every one.
const baseMarketInstrument = `{"cusip":"037833100","symbol":"AAPL","description":"Apple Inc","exchange":"NASDAQ","assetType":"EQUITY"}`

// baseInstrumentFundamental is a fundamental block with every key that
// Schwab sends on every one, and its dates, as a stock that pays
// dividends has them.
const baseInstrumentFundamental = `{"symbol":"AAPL","high52":260.1,"low52":169.21,"dividendAmount":1.04,` +
	`"dividendYield":0.44324,"dividendDate":"2026-11-10 00:00:00.0","peRatio":31.44234,"pegRatio":2.71568,` +
	`"pbRatio":52.18346,"prRatio":8.92417,"pcfRatio":25.40863,"grossMarginTTM":46.2108,"grossMarginMRQ":46.6797,` +
	`"netProfitMarginTTM":24.2963,"netProfitMarginMRQ":25.0071,"operatingMarginTTM":31.5133,"operatingMarginMRQ":30.6631,` +
	`"returnOnEquity":151.9135,"returnOnAssets":29.5627,"returnOnInvestment":63.12544,"quickRatio":0.83311,` +
	`"currentRatio":0.86795,"interestCoverage":0,"totalDebtToCapital":59.3236,"ltDebtToEquity":118.2715,` +
	`"totalDebtToEquity":145.8412,"epsTTM":7.40435,"epsChangePercentTTM":9.84162,"epsChangeYear":0,"epsChange":0,` +
	`"revChangeYear":6.4271,"revChangeTTM":6.4271,"revChangeIn":0,"sharesOutstanding":14776353000,"marketCapFloat":0,` +
	`"marketCap":3.44008274193E12,"bookValuePerShare":4.46133,"shortIntToFloat":0,"shortIntDayToCover":0,` +
	`"divGrowthRate3Year":0,"dividendPayAmount":0.26,"dividendPayDate":"2026-11-13 00:00:00.0","beta":1.08732,` +
	`"vol1DayAvg":0,"vol10DayAvg":0,"vol3MonthAvg":0,"avg10DaysVolume":46151338,"avg1DayVolume":53266917,` +
	`"avg3MonthVolume":49872214,"declarationDate":"2026-10-30 00:00:00.0","dividendFreq":4,"eps":7.46,` +
	`"dtnVolume":38542617,"nextDividendPayDate":"2027-02-12 00:00:00.0","nextDividendDate":"2027-02-09 00:00:00.0",` +
	`"fundLeverageFactor":0}`

// instrumentWith returns baseMarketInstrument with block as its
// fundamental, JSON as sent.
func instrumentWith(block string) string {
	return `{"fundamental":` + block + `,` + baseMarketInstrument[1:]
}

// instrumentAnswerOf returns an answer of instruments that holds records.
func instrumentAnswerOf(records ...string) string {
	return `{"instruments":[` + strings.Join(records, ",") + `]}`
}

// An answer of instruments reads each instrument as a record of its own,
// with its own problems: a key missing, a value of another kind, a block
// that names another symbol or is no object, and an element that is null
// or no object, which is a zero instrument, so that the list keeps its
// length. {} and an empty or null list hold none, and a bare instrument is
// read as a list of one, with a problem of the answer's.
func TestDecodeInstrumentAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		symbols    []string
		blocks     int
		problems   []string
	}{
		{"none", baseInstrumentAnswer, nil, 0, nil},
		{"an empty list", instrumentAnswerOf(), []string{}, 0, nil},
		{"a null list", `{"instruments":null}`, nil, 0, nil},
		{"two", instrumentAnswerOf(baseMarketInstrument, instrumentWith(baseInstrumentFundamental)), []string{"AAPL", "AAPL"}, 1, nil},
		{"a list of another kind", `{"instruments":{}}`, nil, 0, []string{"instruments: Schwab sent an object where an array was expected"}},
		{
			"elements of other kinds", instrumentAnswerOf("null", "5", baseMarketInstrument, `"x"`),
			[]string{"", "", "AAPL", ""},
			0,
			[]string{
				"instruments: Schwab sent null where an object was expected",
				"instruments: Schwab sent a number where an object was expected",
				"instruments: Schwab sent a string where an object was expected",
			},
		},
		{
			"problems, each once", instrumentAnswerOf(withKeys(baseMarketInstrument, "exchange", "", "cusip", "5"), withKeys(baseMarketInstrument, "exchange", "")),
			[]string{"AAPL", "AAPL"},
			0,
			[]string{"instruments.exchange: missing, though Schwab sends it on every record of its kind", "instruments.cusip: Schwab sent a number where a string was expected"},
		},
		{
			"a block's problems", instrumentAnswerOf(instrumentWith(withKeys(baseInstrumentFundamental, "beta", `"x"`, "dividendDate", "5", "eps", "",
				"nextDividendDate", `"soon"`, "dividendFreq", "4.0"))),
			[]string{"AAPL"},
			1,
			[]string{
				"instruments.fundamental.dividendFreq: Schwab sent the number 4.0 where a whole number was expected",
				"instruments.fundamental.eps: missing, though Schwab sends it on every record of its kind",
				"instruments.fundamental.beta: Schwab sent a string where a number was expected",
				"instruments.fundamental.dividendDate: Schwab sent a number where a date was expected",
				`instruments.fundamental.nextDividendDate: Schwab sent "soon", which is not a date`,
			},
		},
		{
			"a block of another symbol", instrumentAnswerOf(instrumentWith(withKeys(baseInstrumentFundamental, "symbol", `"MSFT"`))),
			[]string{"AAPL"},
			1,
			[]string{"instruments.fundamental.symbol: a fundamental block's symbol is not its instrument's"},
		},
		{"a block that is no object", instrumentAnswerOf(instrumentWith(`[]`), instrumentWith("null")), []string{"AAPL", "AAPL"}, 0, []string{
			"instruments.fundamental: Schwab sent an array where an object was expected",
		}},
		{
			"a bare instrument", instrumentWith(baseInstrumentFundamental),
			[]string{"AAPL"},
			1,
			[]string{"Schwab sent one instrument without the list of instruments around it; it is read as a list of one"},
		},
		{"no instrument's keys", `{"count":0}`, nil, 0, nil},
		{"a bare instrument beside a list", `{"instruments":[],"symbol":"AAPL"}`, []string{}, 0, nil},
	} {
		var a InstrumentAnswer
		if err := json.Unmarshal([]byte(tc.body), &a); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := problemStrings(gatheredProblems(reflect.ValueOf(&a).Elem())); !slices.Equal(got, tc.problems) {
			t.Errorf("%s: problems\n got %q\nwant %q", tc.name, got, tc.problems)
		}
		var symbols []string
		if a.Instruments != nil {
			symbols = []string{}
		}
		blocks := 0
		for _, m := range a.Instruments {
			symbols = append(symbols, m.Symbol)
			if m.Fundamental != nil {
				blocks++
				if m.Fundamental.problems != nil {
					t.Errorf("%s: a block keeps its problems", tc.name)
				}
			}
		}
		if !slices.Equal(symbols, tc.symbols) || (symbols == nil) != (tc.symbols == nil) || blocks != tc.blocks {
			t.Errorf("%s: symbols %q with %d blocks, want %q with %d", tc.name, symbols, blocks, tc.symbols, tc.blocks)
		}
		if string(a.Raw) != tc.body {
			t.Errorf("%s: Raw %s", tc.name, a.Raw)
		}
	}
}

// A day is read from the instruments' form, whatever its time, from a
// date alone, and from an instant, as DateOf reads it; "" is none, null
// absent, and anything else a problem.
func TestReadDay(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		day     Date
		present bool
		problem string
	}{
		{`"2024-08-12 00:00:00.0"`, "2024-08-12", true, ""},
		{`"2024-08-12 00:00:00"`, "2024-08-12", true, ""},
		{`"2024-08-12 23:59:59.123456789"`, "2024-08-12", true, ""},
		{`"2026-11-10"`, "2026-11-10", true, ""},
		{`"2026-11-10T00:00:00Z"`, "2026-11-10", true, ""},
		{`"2024-08-12T04:00:00+0000"`, "2024-08-12", true, ""},
		{`""`, "", true, ""},
		{`null`, "", false, ""},
		{``, "", false, ""},
		{`"2024-08-12 24:00:00.0"`, "", true, `day: Schwab sent "2024-08-12 24:00:00.0", which is not a date`},
		{`"2024-02-30 00:00:00.0"`, "", true, `day: Schwab sent "2024-02-30 00:00:00.0", which is not a date`},
		{`"2024-08-12 00:00:00.0Z"`, "", true, `day: Schwab sent "2024-08-12 00:00:00.0Z", which is not a date`},
		{`"2024-08-12 0:00:00.0"`, "", true, `day: Schwab sent "2024-08-12 0:00:00.0", which is not a date`},
		{`"2024-08-12  00:00:00.0"`, "", true, `day: Schwab sent "2024-08-12  00:00:00.0", which is not a date`},
		{`"soon"`, "", true, `day: Schwab sent "soon", which is not a date`},
		{`5`, "", true, "day: Schwab sent a number where a date was expected"},
		{`{}`, "", true, "day: Schwab sent an object where a date was expected"},
	} {
		var ps []Problem
		day, present := readDay(json.RawMessage(tc.raw), "day", &ps)
		var want []string
		if tc.problem != "" {
			want = []string{tc.problem}
		}
		if day != tc.day || present != tc.present || !slices.Equal(problemStrings(ps), want) {
			t.Errorf("readDay(%s) = %q, %v, %q; want %q, %v, %q", tc.raw, day, present, ps, tc.day, tc.present, want)
		}
	}
}

// The fixtures read without problems: every instrument, of each asset
// type, and AAPL's and SPY's blocks, their dates the days they name, and
// AAPL's market cap as its exponent says.
func TestInstrumentsFixtures(t *testing.T) {
	a, err := decodeOne[InstrumentAnswer](readTestdata(t, "instruments.json"))
	if err != nil || len(a.Problems) > 0 || len(a.Instruments) != 7 {
		t.Fatalf("instruments.json: %+v, %v", a, err)
	}
	var types []AssetType
	for _, m := range a.Instruments {
		types = append(types, m.AssetType)
		if m.Fundamental != nil || len(m.Problems) > 0 {
			t.Errorf("%s: %+v", m.Symbol, m)
		}
	}
	if want := []AssetType{AssetEquity, AssetETF, AssetOption, AssetIndex, AssetMutualFund, AssetFuture, AssetForex}; !slices.Equal(types, want) {
		t.Errorf("asset types %q, want %q", types, want)
	}
	f, err := decodeOne[InstrumentAnswer](readTestdata(t, "instruments_fundamental.json"))
	if err != nil || len(f.Problems) > 0 || len(f.Instruments) != 2 {
		t.Fatalf("instruments_fundamental.json: %+v, %v", f, err)
	}
	aapl, spy := f.Instruments[0].Fundamental, f.Instruments[1].Fundamental
	if aapl == nil || spy == nil {
		t.Fatal("a block is missing")
	}
	if aapl.MarketCap != 3440082741930 || aapl.SharesOutstanding != 14776353000 || aapl.DividendFreq != 4 || aapl.DividendDate != "2026-11-10" ||
		aapl.DividendPayDate != "2026-11-13" || aapl.DeclarationDate != "2026-10-30" || aapl.NextDividendDate != "2027-02-09" ||
		aapl.NextDividendPayDate != "2027-02-12" || aapl.CorpActionDate != "" || aapl.Avg1DayVolume != 53266917 {
		t.Errorf("AAPL's block: %+v", aapl)
	}
	if spy.Symbol != "SPY" || spy.GrossMarginTTM != 100 || spy.PCFRatio != 0 || spy.NextDividendDate != "2026-12-18" || f.Instruments[1].AssetType != AssetETF {
		t.Errorf("SPY's block: %+v", spy)
	}
}

// The client asks for what each method says, in Schwab's form, and reads
// the fake's answers; what Schwab would refuse is not sent.
func TestClientInstruments(t *testing.T) {
	cl, f := fixturesClient(t)
	ctx := t.Context()
	last := func() schwabtest.Request { r := f.Requests(); return r[len(r)-1] }

	a, err := cl.InstrumentsBySymbol(ctx, "AAPL", "/ES", "ZQZQZ")
	if err != nil || len(a.Problems) > 0 || len(a.Instruments) != 2 || a.Instruments[1].Symbol != "/ESZ26:XCME" || a.Instruments[0].Fundamental != nil {
		t.Fatalf("AAPL and /ES: %+v, %v", a, err)
	}
	if r := last(); r.Route != schwabtest.InstrumentsRoute || r.Query != "projection=symbol-search&symbol=AAPL%2C%2FES%2CZQZQZ" {
		t.Errorf("the request: %+v", r)
	}
	a, err = cl.InstrumentFundamentals(ctx, "SPY", "AAPL")
	if err != nil || len(a.Problems) > 0 || len(a.Instruments) != 2 || a.Instruments[0].Fundamental == nil || a.Instruments[0].Fundamental.Symbol != "SPY" {
		t.Fatalf("SPY's and AAPL's fundamentals: %+v, %v", a, err)
	}
	if r := last(); r.Query != "projection=fundamental&symbol=SPY%2CAAPL" {
		t.Errorf("the request: %+v", r)
	}
	a, err = cl.SearchInstruments(ctx, SearchDescription, "apple")
	if err != nil || len(a.Instruments) != 1 || a.Instruments[0].Symbol != "AAPL" {
		t.Errorf("apple: %+v, %v", a, err)
	}
	if r := last(); r.Query != "projection=desc-search&symbol=apple" {
		t.Errorf("the request: %+v", r)
	}
	a, err = cl.SearchInstruments(ctx, SearchSymbolRegex, "NOTHING.*")
	if err != nil || a.Instruments != nil || len(a.Problems) > 0 || string(a.Raw) != "{}" {
		t.Errorf("nothing found: %+v, %v", a, err)
	}
	var se *Error
	if _, err := cl.SearchInstruments(ctx, SearchSymbolOrDescription, "AAPL("); !errors.As(err, &se) || se.Status != http.StatusBadRequest {
		t.Errorf("a pattern that Schwab refuses: %v", err)
	}

	a, err = cl.InstrumentByCUSIP(ctx, "037833100")
	if err != nil || len(a.Problems) > 0 || len(a.Instruments) != 1 || a.Instruments[0].Symbol != "AAPL" {
		t.Errorf("AAPL by its CUSIP: %+v, %v", a, err)
	}
	if r := last(); r.Route != schwabtest.InstrumentRoute || r.Path != "/marketdata/v1/instruments/037833100" {
		t.Errorf("the request: %+v", r)
	}
	if a, err := cl.InstrumentByCUSIP(ctx, "912810TM6"); err != nil || a.Instruments != nil || a.Raw != nil {
		t.Errorf("a Treasury's CUSIP, which Schwab does not serve: %+v, %v", a, err)
	}
	if _, err := cl.InstrumentByCUSIP(ctx, "00000*@#9"); err != nil {
		t.Errorf("a private placement's CUSIP: %v", err)
	}
	if r := last(); r.Path != "/marketdata/v1/instruments/00000%2A@%239" && r.Path != "/marketdata/v1/instruments/00000*@%239" {
		t.Errorf("the request: %+v", r)
	}

	f.Override(schwabtest.InstrumentsRoute, schwabtest.TooBigBody)
	if _, err := cl.SearchInstruments(ctx, SearchSymbolRegex, "A.*.*"); !errors.Is(err, ErrResponseTooBig) {
		t.Errorf("an answer too big to send: %v", err)
	}
	f.Override(schwabtest.InstrumentRoute, schwabtest.Answer(http.StatusBadRequest,
		`{"errors":[{"status":"400","title":"Bad Request","detail":"Invalid CUSIP"}]}`, "Content-Type", "application/json"))
	if _, err := cl.InstrumentByCUSIP(ctx, "037833100"); !errors.As(err, &se) || se.Status != http.StatusBadRequest {
		t.Errorf("another 400 to a CUSIP: %v", err)
	}
	f.Override(schwabtest.InstrumentRoute, schwabtest.Answer(http.StatusNotFound, `{"errors":[{"status":404,"title":"Not Found"}]}`,
		"Content-Type", "application/json"))
	if a, err := cl.InstrumentByCUSIP(ctx, "037833100"); err != nil || a.Instruments != nil {
		t.Errorf("a 404 to a CUSIP: %+v, %v", a, err)
	}

	calls := f.APICalls()
	for name, refused := range map[string]func() error{
		"no symbol":             func() error { _, err := cl.InstrumentsBySymbol(ctx); return err },
		"an empty symbol":       func() error { _, err := cl.InstrumentFundamentals(ctx, "AAPL", " "); return err },
		"a symbol with a comma": func() error { _, err := cl.InstrumentsBySymbol(ctx, "AAPL,SPY"); return err },
		"too many symbols": func() error {
			_, err := cl.InstrumentsBySymbol(ctx, slices.Repeat([]string{"AAPL"}, MaxInstrumentSymbols+1)...)
			return err
		},
		"no pattern":              func() error { _, err := cl.SearchInstruments(ctx, SearchDescription, " "); return err },
		"another projection":      func() error { _, err := cl.SearchInstruments(ctx, "fundamental", "AAPL"); return err },
		"a short symbol pattern":  func() error { _, err := cl.SearchInstruments(ctx, SearchSymbolRegex, "AA."); return err },
		"a CUSIP of 8 characters": func() error { _, err := cl.InstrumentByCUSIP(ctx, "03783310"); return err },
		"a CUSIP with a slash":    func() error { _, err := cl.InstrumentByCUSIP(ctx, "0378/3100"); return err },
	} {
		if err := refused(); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if f.APICalls() != calls {
		t.Error("a refused request was sent")
	}
	f.Override(schwabtest.InstrumentsRoute, nil)
	if a, err := cl.SearchInstruments(ctx, SearchDescription, "GAP"); err != nil || a.Instruments != nil {
		t.Errorf("a word of 3 letters, which only symbol-regex refuses: %+v, %v", a, err)
	}
}

// notFound takes Schwab's 404, and its 400 whose error says 404 in its
// status, a string or a number, or its title, and nothing else.
func TestNotFound(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&Error{Status: 404}, true},
		{&Error{Status: 400, Body: `{"errors":[{"status":"404","title":"x"}]}`}, true},
		{&Error{Status: 400, Body: `{"errors":[{"status":404}]}`}, true},
		{&Error{Status: 400, Body: `{"errors":[{"status":"400"},{"title":" not found "}]}`}, true},
		{&Error{Status: 400, Body: `{"errors":[{"status":"400","title":"Bad Request"}]}`}, false},
		{&Error{Status: 400, Body: `<html>404</html>`}, false},
		{&Error{Status: 500, Body: `{"errors":[{"status":"404"}]}`}, false},
		{errors.New("404"), false},
	} {
		if got := notFound(tc.err); got != tc.want {
			t.Errorf("notFound(%#v) = %v", tc.err, got)
		}
	}
}
