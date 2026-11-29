package schwabtest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// instrumentsPath returns the path of a search of instruments.
func instrumentsPath(symbol, projection string) string {
	return "/marketdata/v1/instruments?" + url.Values{"symbol": {symbol}, "projection": {projection}}.Encode()
}

// foundOf returns the symbols of an answer of instruments, in order, and
// which of them carry a fundamental block.
func foundOf(t *testing.T, body []byte) (symbols, blocks []string) {
	t.Helper()
	var a struct {
		Instruments []struct {
			Symbol      string          `json:"symbol"`
			Fundamental json.RawMessage `json:"fundamental"`
		} `json:"instruments"`
	}
	if err := json.Unmarshal(body, &a); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	for _, in := range a.Instruments {
		symbols = append(symbols, in.Symbol)
		if in.Fundamental != nil {
			blocks = append(blocks, in.Symbol)
		}
	}
	return symbols, blocks
}

// The fixtures' instruments come back as instruments.json has them, for
// the request its entry names, and those of instruments_fundamental.json
// with their blocks for theirs; each search finds what Schwab is reported
// to find, in the world's order, or, by symbols, in the order asked; and an
// answer without one is {}.
func TestInstrumentsAnswer(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	for _, name := range []string{"instruments.json", "instruments_fundamental.json"} {
		i := slices.IndexFunc(Index(), func(e Entry) bool { return e.File == name })
		rec := get(Index()[i].Request.Path + "?" + Index()[i].Request.Query)
		if rec.Code != http.StatusOK || compact(t, rec.Body.Bytes()) != compact(t, Fixture(t, name)) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusOK)
	}

	for _, tc := range []struct {
		symbol, projection string
		found, blocks      []string
	}{
		{"SPY,AAPL,SPY,aapl", "symbol-search", []string{"SPY", "AAPL"}, nil},
		{"SPY, AAPL ,ZQZQZ", "fundamental", []string{"SPY", "AAPL"}, []string{"SPY", "AAPL"}},
		{"$SPX,SWPPX", "fundamental", []string{"$SPX", "SWPPX"}, nil},
		{"/ES", "symbol-search", []string{"/ESZ26:XCME"}, nil},
		{"/ESZ26,/E,ZQZQZ", "symbol-search", nil, nil},
		{"AAPL  261218C00200000", "symbol-search", []string{"AAPL  261218C00200000"}, nil},
		{"AAPL.*", "symbol-regex", []string{"AAPL", "AAPL  261218C00200000"}, nil},
		{"AAPL", "symbol-regex", []string{"AAPL"}, nil},
		{".*S&P 500.*", "symbol-regex", nil, nil},
		{"apple", "desc-search", []string{"AAPL"}, nil},
		{"index", "desc-search", []string{"$SPX", "SWPPX", "/ESZ26:XCME"}, nil},
		{"Apple Inc", "desc-search", nil, nil},
		{".*S&P 500.*", "desc-regex", []string{"SPY", "$SPX", "SWPPX", "/ESZ26:XCME"}, nil},
		{"apple inc", "desc-regex", nil, nil},
		{"SPY|.*Spot", "search", []string{"SPY", "EUR/USD"}, nil},
	} {
		rec := get(instrumentsPath(tc.symbol, tc.projection))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %q: %d %s", tc.projection, tc.symbol, rec.Code, rec.Body)
		}
		if tc.found == nil {
			if rec.Body.String() != "{}" {
				t.Errorf("%s %q: %s, want {}", tc.projection, tc.symbol, rec.Body)
			}
			continue
		}
		found, blocks := foundOf(t, rec.Body.Bytes())
		if !slices.Equal(found, tc.found) || !slices.Equal(blocks, tc.blocks) {
			t.Errorf("%s %q: found %q with blocks %q, want %q with %q", tc.projection, tc.symbol, found, blocks, tc.found, tc.blocks)
		}
	}
}

// What Schwab refuses gets its 400, its words where a client's tests keep
// them, and a guess that says so where nothing does.
func TestInstrumentsRefused(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	for _, tc := range []struct{ path, parameter, detail string }{
		{"/marketdata/v1/instruments?projection=symbol-search", "symbol", "Symbol cannot be null or empty."},
		{instrumentsPath(" ", "symbol-search"), "symbol", "Symbol cannot be null or empty."},
		{
			instrumentsPath("AAPL", "symbols"), "projection",
			"Projection has to be one of following: symbol-search,symbol-regex,desc-search,desc-regex,search,fundamental",
		},
		{
			"/marketdata/v1/instruments?symbol=AAPL", "projection",
			"Projection has to be one of following: symbol-search,symbol-regex,desc-search,desc-regex,search,fundamental",
		},
		{instrumentsPath("A", "symbol-regex"), "symbol", "Symbol length should be atleast : 3"},
		{instrumentsPath("AA.", "symbol-regex"), "symbol", "Symbol length should be atleast : 4"},
		{instrumentsPath("AAPL(", "symbol-regex"), "symbol", "a guess: Schwab's answer to a pattern that is no regular expression is not recorded"},
		{instrumentsPath("AAPL)|(SPY", "symbol-regex"), "symbol", "a guess: Schwab's answer to a pattern that is no regular expression is not recorded"},
		{instrumentsPath("X)|(.*", "desc-regex"), "symbol", "a guess: Schwab's answer to a pattern that is no regular expression is not recorded"},
		{instrumentsPath("X)|(.*", "search"), "symbol", "a guess: Schwab's answer to a pattern that is no regular expression is not recorded"},
	} {
		rec := get(tc.path)
		var e struct {
			Errors []struct {
				Status, Title, Detail string
				Source                struct{ Parameter string }
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || rec.Code != http.StatusBadRequest || len(e.Errors) != 1 ||
			e.Errors[0].Status != "400" || e.Errors[0].Detail != tc.detail || e.Errors[0].Source.Parameter != tc.parameter {
			t.Errorf("%s: %d %s", tc.path, rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusBadRequest)
	}
	// The floor is symbol-regex's alone.
	if rec := get(instrumentsPath("GAP", "desc-search")); rec.Code != http.StatusOK || rec.Body.String() != "{}" {
		t.Errorf("a word of 3 letters: %d %s", rec.Code, rec.Body)
	}
}

// A CUSIP finds its instrument, without its block, as an answer of one;
// any other gets 400 with an error whose status is "404", in words that
// say they are a guess and do not quote it.
func TestInstrumentByCUSIP(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	rec := get("/marketdata/v1/instruments/037833100")
	if found, blocks := foundOf(t, rec.Body.Bytes()); rec.Code != http.StatusOK || !slices.Equal(found, []string{"AAPL"}) || blocks != nil {
		t.Errorf("AAPL's CUSIP: %d %s", rec.Code, rec.Body)
	}
	wantFakeHeaders(t, rec.Header(), http.StatusOK)
	for _, cusip := range []string{"912810TM6", "037833CU2", "37833100", "037833100x", "78462f103"} {
		rec := get("/marketdata/v1/instruments/" + cusip)
		var e struct {
			Errors []struct{ Status, Title, Detail string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || rec.Code != http.StatusBadRequest || len(e.Errors) != 1 ||
			e.Errors[0].Status != "404" || e.Errors[0].Title != "Not Found" || !strings.HasPrefix(e.Errors[0].Detail, "a guess: ") ||
			strings.Contains(rec.Body.String(), cusip) {
			t.Errorf("%s: %d %s", cusip, rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusBadRequest)
	}
}

// SetInstruments adds an instrument, or replaces the one of its symbol, as
// it is given, values of the wrong kind and all, and its block for the
// fundamental projection alone; it refuses one without a symbol.
func TestSetInstruments(t *testing.T) {
	r := &recorder{TB: t}
	s, get := loggedIn(t, r)
	planted := `{"fundamental":{"symbol":"XYZ","high52":"x"},"cusip":5,"symbol":"XYZ","description":"XYZ CORP","assetType":"EQUITY"}`
	s.SetInstruments(`{"symbol":"XYZ","description":"OLD"}`, planted, `{"symbol":"/ZNH27:XCBT","assetType":"FUTURE"}`)
	wantAnswer(t, get(instrumentsPath("XYZ", "fundamental")), `{"instruments":[`+planted+`]}`)
	wantAnswer(t, get(instrumentsPath("XYZ,/ZN", "symbol-search")),
		`{"instruments":[{"cusip":5,"symbol":"XYZ","description":"XYZ CORP","assetType":"EQUITY"},{"symbol":"/ZNH27:XCBT","assetType":"FUTURE"}]}`)
	wantAnswer(t, get(instrumentsPath("old", "desc-search")), `{}`)
	if errs := r.took(); len(errs) > 0 {
		t.Fatalf("reported %q", errs)
	}
	for _, bad := range []string{`{"symbol":""}`, `{"symbol":5}`, `[]`, `{"cusip":"037833100"}`} {
		s.SetInstruments(bad)
		if errs := r.took(); len(errs) != 1 || !strings.Contains(errs[0], "SetInstruments") {
			t.Errorf("SetInstruments(%s): reported %q", bad, errs)
		}
	}
}
