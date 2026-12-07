package schwabtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// compact returns b without the white space between its tokens.
func compact(t *testing.T, b []byte) string {
	t.Helper()
	var out bytes.Buffer
	if err := json.Compact(&out, b); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return out.String()
}

// keysOf returns the keys of the JSON object b, in order.
func keysOf(t *testing.T, b []byte) []string {
	t.Helper()
	ms, err := members(b, space(b, 0))
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	keys := make([]string, len(ms))
	for i, m := range ms {
		keys[i] = m.key
	}
	return keys
}

// quotesPath returns the path of a request for the quotes of symbols.
func quotesPath(symbols ...string) string {
	return "/marketdata/v1/quotes?" + url.Values{"symbols": {strings.Join(symbols, ",")}}.Encode()
}

// The quotes of quotes.json come back as the fixture has them, keyed by
// symbol in the order asked and each once, a future's root asking for its
// contract, and the symbols that the world has no quote of in the errors
// entry, last, as they were asked; with none known, errors is the only key.
func TestQuotesAnswer(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	fixture := Fixture(t, "quotes.json")
	keys := keysOf(t, fixture)
	rec := get(quotesPath(keys[:len(keys)-1]...) + "," + url.QueryEscape("ZQZQZ"))
	if rec.Code != http.StatusOK || compact(t, rec.Body.Bytes()) != compact(t, fixture) {
		t.Errorf("all of quotes.json: %d %s", rec.Code, rec.Body)
	}
	wantFakeHeaders(t, rec.Header(), http.StatusOK)

	for _, tc := range []struct {
		asked   []string
		keys    []string
		invalid []string
	}{
		{[]string{"SPY", "AAPL", "SPY"}, []string{"SPY", "AAPL"}, nil},
		{[]string{"/ES", "EUR/USD", "/ESZ26"}, []string{"/ESZ26", "EUR/USD"}, nil},
		{[]string{"X", " AAPL ", "aapl", "Y"}, []string{"AAPL", "errors"}, []string{"X", "aapl", "Y"}},
		{[]string{"X", "Y"}, []string{"errors"}, []string{"X", "Y"}},
		{[]string{"AAPL  261218C00200000"}, []string{"AAPL  261218C00200000"}, nil},
	} {
		rec := get(quotesPath(tc.asked...))
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: %d %s", tc.asked, rec.Code, rec.Body)
		}
		if got := keysOf(t, rec.Body.Bytes()); !slices.Equal(got, tc.keys) {
			t.Errorf("%q: the keys %q, want %q", tc.asked, got, tc.keys)
		}
		var errs struct {
			Errors struct {
				InvalidSymbols []string `json:"invalidSymbols"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &errs); err != nil || !slices.Equal(errs.Errors.InvalidSymbols, tc.invalid) {
			t.Errorf("%q: invalid %q, %v; want %q", tc.asked, errs.Errors.InvalidSymbols, err, tc.invalid)
		}
	}

	many := make([]string, MaxQuoteSymbols+1)
	for i := range many {
		many[i] = "S" + strconv.Itoa(i)
	}
	for _, path := range []string{"/marketdata/v1/quotes", quotesPath(" , "), quotesPath(many...)} {
		rec := get(path)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"detail":"a guess: `) {
			t.Errorf("%.80s: %d %s", path, rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusBadRequest)
	}
	if rec := get(quotesPath(many[:MaxQuoteSymbols]...)); rec.Code != http.StatusOK {
		t.Errorf("%d symbols: %d", MaxQuoteSymbols, rec.Code)
	}
}

// SetQuotes adds a quote, or replaces the one of its symbol, as it is
// given, values of the wrong kind and all, and refuses one without a
// symbol.
func TestSetQuotes(t *testing.T) {
	r := &recorder{TB: t}
	s, get := loggedIn(t, r)
	planted := `{"symbol":"XYZ","quote":{"lastPrice":"x"},"reference":{"product":5}}`
	s.SetQuotes(`{"symbol":"XYZ","quote":{"lastPrice":10}}`, planted)
	wantAnswer(t, get(quotesPath("XYZ")), `{"XYZ":`+planted+`}`)
	if rec := get(historyPath("XYZ", "daily", "2026-11-16", "2026-11-20", "")); !strings.Contains(rec.Body.String(), `"close":`) {
		t.Errorf("the history of a quote without a last price: %s", rec.Body)
	}
	if errs := r.took(); len(errs) > 0 {
		t.Fatalf("reported %q", errs)
	}
	for _, bad := range []string{`{"symbol":""}`, `{"symbol":5}`, `[]`, `{"quote":{}}`} {
		s.SetQuotes(bad)
		if errs := r.took(); len(errs) != 1 || !strings.Contains(errs[0], "SetQuotes") {
			t.Errorf("SetQuotes(%s): reported %q", bad, errs)
		}
	}
}

// historyPath returns the path of a request of price history of symbol at
// frequencyType, of 1, or of every minutes for minute, from the New York
// day from to the day to, with more parameters as a query.
func historyPath(symbol, frequencyType, from, to, more string) string {
	day := func(d string) string {
		t, err := time.ParseInLocation(time.DateOnly, d, nytime.NewYork())
		if err != nil {
			panic(err)
		}
		return strconv.FormatInt(t.Add(12*time.Hour).UnixMilli(), 10)
	}
	q := url.Values{"symbol": {symbol}, "frequencyType": {frequencyType}, "startDate": {day(from)}, "endDate": {day(to)}}
	p := "/marketdata/v1/pricehistory?" + q.Encode()
	if more != "" {
		p += "&" + more
	}
	return p
}

// A history is an answer of price history, read.
type history struct {
	Candles []struct {
		Open, High, Low, Close float64
		Volume                 int64
		Datetime               int64
	} `json:"candles"`
	Symbol            string   `json:"symbol"`
	Empty             bool     `json:"empty"`
	PreviousClose     *float64 `json:"previousClose"`
	PreviousCloseDate *float64 `json:"previousCloseDate"`
}

// stamps returns the New York times of h's candles, as 2006-01-02 15:04.
func (h history) stamps() []string {
	var out []string
	for _, c := range h.Candles {
		out = append(out, time.UnixMilli(c.Datetime).In(nytime.NewYork()).Format("2006-01-02 15:04"))
	}
	return out
}

// figures returns h's candles, each as its New York stamp, 2006-01-02
// 15:04, then its open, high, low, close and volume.
func (h history) figures() []string {
	var out []string
	for i, st := range h.stamps() {
		c := h.Candles[i]
		out = append(out, fmt.Sprintf("%s %v %v %v %v %d", st, c.Open, c.High, c.Low, c.Close, c.Volume))
	}
	return out
}

// historyReader returns a function that asks get for a path of price
// history and reads the answer, which must be a 200.
func historyReader(t *testing.T, get func(path string) *httptest.ResponseRecorder) func(path string) history {
	return func(path string) history {
		t.Helper()
		rec := get(path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var h history
		if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return h
	}
}

// The fake's candles are made up on the NYSE's sessions: a day's, a week's
// and a month's at 01:00 in New York, midnight in Chicago, of the session,
// the Monday and the first day, without a week or month that starts before
// the window; minute bars on their grid from 09:30 to 16:00, on an early
// close too, or, with extended hours, which they have unless asked not to,
// from 20:00 the evening before, a Sunday's or a holiday's included, to
// 20:00, or 17:00 on an early close; an index's volume 0; and the session
// before the first candle's close when asked.
func TestPriceHistoryAnswer(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	s.SetNow(func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) })
	read := historyReader(t, get)

	daily := read(historyPath("AAPL", "daily", "2026-11-20", "2026-11-27", "needPreviousClose=true"))
	if want := []string{
		"2026-11-20 01:00", "2026-11-23 01:00", "2026-11-24 01:00", "2026-11-25 01:00", "2026-11-27 01:00",
	}; !slices.Equal(daily.stamps(), want) || daily.Symbol != "AAPL" || daily.Empty {
		t.Errorf("AAPL's days: %q, %+v; want %q", daily.stamps(), daily, want)
	}
	nov19 := time.Date(2026, 11, 19, 1, 0, 0, 0, nytime.NewYork()).UnixMilli()
	if daily.PreviousClose == nil || daily.PreviousCloseDate == nil || int64(*daily.PreviousCloseDate) != nov19 {
		t.Errorf("the previous close: %v on %v, want one on 2026-11-19", daily.PreviousClose, daily.PreviousCloseDate)
	}
	for _, c := range daily.Candles {
		if c.Low > min(c.Open, c.Close) || c.High < max(c.Open, c.Close) || c.Volume <= 0 {
			t.Errorf("a candle out of shape: %+v", c)
		}
	}
	if raw := get(historyPath("AAPL", "daily", "2026-11-20", "2026-11-27", "needPreviousClose=true")).Body.String(); !strings.Contains(raw, `.0}`) {
		t.Errorf("previousCloseDate is not written as a float: %s", raw)
	}
	if h := read(historyPath("AAPL", "daily", "2026-11-20", "2026-11-27", "")); h.PreviousClose != nil || h.PreviousCloseDate != nil {
		t.Errorf("a previous close unasked: %+v", h)
	}

	weekly := read(historyPath("SPY", "weekly", "2026-11-04", "2026-11-27", ""))
	if want := []string{"2026-11-09 01:00", "2026-11-16 01:00", "2026-11-23 01:00"}; !slices.Equal(weekly.stamps(), want) {
		t.Errorf("SPY's weeks: %q, want %q", weekly.stamps(), want)
	}
	monthly := read(historyPath("SPY", "monthly", "2026-08-01", "2026-11-27", ""))
	if want := []string{"2026-08-01 01:00", "2026-09-01 01:00", "2026-10-01 01:00", "2026-11-01 01:00"}; !slices.Equal(monthly.stamps(), want) {
		t.Errorf("SPY's months: %q, want %q", monthly.stamps(), want)
	}

	regular := read(historyPath("AAPL", "minute", "2026-11-25", "2026-11-25", "frequency=5&needExtendedHoursData=false"))
	if st := regular.stamps(); len(st) != 78 || st[0] != "2026-11-25 09:30" || st[1] != "2026-11-25 09:35" || st[77] != "2026-11-25 15:55" {
		t.Errorf("5-minute bars of a regular session: %d, %q ... %q", len(st), st[:min(2, len(st))], st[max(len(st)-1, 0):])
	}
	extended := read(historyPath("AAPL", "minute", "2026-11-25", "2026-11-25", "frequency=30"))
	if st := extended.stamps(); len(st) != 48 || st[0] != "2026-11-24 20:00" || st[47] != "2026-11-25 19:30" {
		t.Errorf("30-minute bars with extended hours: %d, %q", len(st), st)
	}
	monday := read(historyPath("AAPL", "minute", "2026-11-23", "2026-11-23", "frequency=30&needPreviousClose=true"))
	nov20 := time.Date(2026, 11, 20, 1, 0, 0, 0, nytime.NewYork()).UnixMilli()
	if st := monday.stamps(); len(st) != 48 || st[0] != "2026-11-22 20:00" || st[47] != "2026-11-23 19:30" ||
		monday.PreviousCloseDate == nil || int64(*monday.PreviousCloseDate) != nov20 {
		t.Errorf("a Monday's 30-minute bars with extended hours, and the previous close: %d, %q, %v", len(st), st, monday.PreviousCloseDate)
	}
	// No bars run from Wednesday's evening into Thanksgiving, which has no
	// session; Friday's, an early close, starts on Thanksgiving's evening
	// and ends at 17:00. Without extended hours, it is 09:30 to 16:00 still.
	holiday := read(historyPath("AAPL", "minute", "2026-11-25", "2026-11-27", "frequency=1"))
	if st := holiday.stamps(); len(st) != 1440+1260 || st[0] != "2026-11-24 20:00" || st[1439] != "2026-11-25 19:59" ||
		st[1440] != "2026-11-26 20:00" || st[len(st)-1] != "2026-11-27 16:59" {
		t.Errorf("one-minute bars over Thanksgiving with extended hours: %d", len(st))
	}
	early := read(historyPath("AAPL", "minute", "2026-11-27", "2026-11-27", "frequency=1&needExtendedHoursData=false"))
	if st := early.stamps(); len(st) != 390 || st[0] != "2026-11-27 09:30" || st[389] != "2026-11-27 15:59" {
		t.Errorf("one-minute bars of an early close without extended hours: %d", len(st))
	}

	index := read(historyPath("$SPX", "daily", "2026-11-23", "2026-11-25", ""))
	if len(index.Candles) != 3 || index.Candles[0].Volume != 0 {
		t.Errorf("an index's days: %+v", index)
	}
	for _, tc := range []struct{ name, path string }{
		{"a weekend", historyPath("AAPL", "daily", "2026-11-21", "2026-11-22", "")},
		{"an unknown symbol", historyPath("ZQZQZ", "daily", "2026-11-20", "2026-11-27", "")},
		{"an option", historyPath("AAPL  261218C00200000", "daily", "2026-11-20", "2026-11-27", "")},
		{"a future's root", historyPath("/ES", "daily", "2026-11-20", "2026-11-27", "")},
		{"a window that ends before it starts", historyPath("AAPL", "daily", "2026-11-27", "2026-11-20", "")},
		{"minute bars older than Schwab keeps", historyPath("AAPL", "minute", "2026-09-01", "2026-09-30", "frequency=1")},
		{"before 2000", historyPath("AAPL", "daily", "1999-01-04", "1999-12-31", "")},
	} {
		if h := read(tc.path); len(h.Candles) != 0 || !h.Empty || h.Candles == nil {
			t.Errorf("%s: %+v, want no candles and empty", tc.name, h)
		}
	}
	// One-minute bars are kept 48 days, longer ones about nine months.
	if h := read(historyPath("AAPL", "minute", "2026-10-01", "2026-10-13", "frequency=1&needExtendedHoursData=false")); len(h.Candles) != 2*390 {
		t.Errorf("one-minute bars from 2026-10-01, which Schwab keeps from 2026-10-11: %d", len(h.Candles))
	}
	if h := read(historyPath("AAPL", "minute", "2026-10-01", "2026-10-02", "frequency=10&needExtendedHoursData=false")); len(h.Candles) != 2*39 {
		t.Errorf("ten-minute bars of two sessions: %d", len(h.Candles))
	}

	for _, path := range []string{
		"/marketdata/v1/pricehistory",
		historyPath("AAPL", "minute", "2026-11-25", "2026-11-25", "frequency=7"),
		historyPath("AAPL", "daily", "2026-11-25", "2026-11-25", "frequency=5"),
		historyPath("AAPL", "hourly", "2026-11-25", "2026-11-25", ""),
		"/marketdata/v1/pricehistory?symbol=AAPL&frequencyType=daily",
	} {
		rec := get(path)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"detail":"a guess: `) {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

// The fake's clock ends the window: no day after its date, however far
// endDate is, and no minute bar that starts after it, the one in progress
// being the newest; with extended hours, the session in progress has its
// bars only from 07:00, and the one that starts at 20:00 none yet. A bar's
// figures do not depend on the clock.
func TestPriceHistoryClock(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	read := historyReader(t, get)
	at := func(ny string) {
		t.Helper()
		now, err := time.ParseInLocation("2006-01-02 15:04:05", ny, nytime.NewYork())
		if err != nil {
			t.Fatal(err)
		}
		s.SetNow(func() time.Time { return now })
	}
	bar := func(h history, stamp string) string {
		t.Helper()
		i := slices.Index(h.stamps(), stamp)
		if i < 0 {
			t.Fatalf("no bar at %s", stamp)
		}
		b, _ := json.Marshal(h.Candles[i])
		return string(b)
	}

	at("2026-11-28 07:00:00")
	settled := read(historyPath("AAPL", "minute", "2026-11-25", "2026-11-25", "frequency=1"))

	// During Wednesday's session: Tuesday's bars whole, Wednesday's from
	// 07:00 to the bar in progress.
	at("2026-11-25 10:17:30")
	h := read(historyPath("AAPL", "minute", "2026-11-24", "2026-11-25", "frequency=1"))
	if st := h.stamps(); len(st) != 1440+198 || st[0] != "2026-11-23 20:00" || st[1439] != "2026-11-24 19:59" ||
		st[1440] != "2026-11-25 07:00" || st[len(st)-1] != "2026-11-25 10:17" {
		t.Errorf("one-minute bars during a session, with extended hours: %d", len(st))
	}
	if bar(h, "2026-11-25 08:00") != bar(settled, "2026-11-25 08:00") {
		t.Error("a bar's figures depend on the clock")
	}
	for _, tc := range []struct {
		path        string
		bars        int
		first, last string
	}{
		{historyPath("AAPL", "minute", "2026-11-25", "2026-11-25", "frequency=5"), 40, "2026-11-25 07:00", "2026-11-25 10:15"},
		{historyPath("AAPL", "minute", "2026-11-25", "2026-11-25", "frequency=1&needExtendedHoursData=false"), 48, "2026-11-25 09:30", "2026-11-25 10:17"},
		{historyPath("AAPL", "minute", "2026-11-24", "2400-01-01", "frequency=1"), 1440 + 198, "2026-11-23 20:00", "2026-11-25 10:17"},
		{historyPath("AAPL", "daily", "2026-11-20", "2400-01-01", ""), 4, "2026-11-20 01:00", "2026-11-25 01:00"},
	} {
		if st := read(tc.path).stamps(); len(st) != tc.bars || st[0] != tc.first || st[len(st)-1] != tc.last {
			t.Errorf("%s: %d bars, %q ... %q; want %d, %s ... %s", tc.path, len(st), st[:min(1, len(st))], st[max(len(st)-1, 0):],
				tc.bars, tc.first, tc.last)
		}
	}
	if h := read(historyPath("AAPL", "daily", "2026-11-30", "2026-12-04", "")); len(h.Candles) != 0 || !h.Empty {
		t.Errorf("a window after the clock: %+v", h)
	}

	// Before 07:00, and after Tuesday's session ends at 20:00, Wednesday's
	// has no bars yet.
	for _, now := range []string{"2026-11-25 05:57:00", "2026-11-24 21:00:00"} {
		at(now)
		if st := read(historyPath("AAPL", "minute", "2026-11-24", "2026-11-25", "frequency=1")).stamps(); len(st) != 1440 ||
			st[len(st)-1] != "2026-11-24 19:59" {
			t.Errorf("at %s: %d bars, the last %q", now, len(st), st[max(len(st)-1, 0):])
		}
	}
}

// With nothing set, a daily request is answered as before SetDailyBars,
// SetPriceHistoryAnswer and SetDayPhases: a stock's, a fund's and an
// index's candles made up, the day in progress among them, byte for byte
// as the fake made them then, and an option's, a future's, a future
// root's, a currency pair's and an unknown symbol's 200 without candles;
// and another symbol's bars, another kind's answer, or the phases set on
// and off again, change none of it.
func TestPriceHistoryDefaults(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	// Wednesday 2026-11-25, 10:00 in New York, during the session.
	s.SetNow(func() time.Time { return time.Date(2026, 11, 25, 15, 0, 0, 0, time.UTC) })
	empty := func(symbol string) string { return `{"candles":[],"symbol":"` + symbol + `","empty":true}` }
	want := []struct{ symbol, body string }{
		{"AAPL", `{"candles":[` +
			`{"open":240.15,"high":242.32,"low":238.71,"close":240.87,"volume":49550000,"datetime":1795154400000},` +
			`{"open":238.7,"high":240.86,"low":237.27,"close":239.42,"volume":49550000,"datetime":1795413600000},` +
			`{"open":238.09,"high":240.24,"low":236.66,"close":238.81,"volume":49550000,"datetime":1795500000000},` +
			`{"open":237.44,"high":239.58,"low":236.02,"close":238.15,"volume":49550000,"datetime":1795586400000}],` +
			`"symbol":"AAPL","empty":false,"previousClose":241.21,"previousCloseDate":1795068000000.0}`},
		{"SWPPX", `{"candles":[` +
			`{"open":15.87,"high":16.02,"low":15.77,"close":15.92,"volume":44690000,"datetime":1795154400000},` +
			`{"open":15.99,"high":16.14,"low":15.89,"close":16.04,"volume":44690000,"datetime":1795413600000},` +
			`{"open":16.04,"high":16.19,"low":15.94,"close":16.09,"volume":44690000,"datetime":1795500000000},` +
			`{"open":16.09,"high":16.24,"low":15.99,"close":16.14,"volume":44690000,"datetime":1795586400000}],` +
			`"symbol":"SWPPX","empty":false,"previousClose":15.88,"previousCloseDate":1795068000000.0}`},
		{"$SPX", `{"candles":[` +
			`{"open":7066.62,"high":7130.41,"low":7024.22,"close":7087.88,"volume":0,"datetime":1795154400000},` +
			`{"open":7087.26,"high":7151.24,"low":7044.74,"close":7108.59,"volume":0,"datetime":1795413600000},` +
			`{"open":7099.14,"high":7163.22,"low":7056.55,"close":7120.5,"volume":0,"datetime":1795500000000},` +
			`{"open":7113.28,"high":7177.49,"low":7070.6,"close":7134.68,"volume":0,"datetime":1795586400000}],` +
			`"symbol":"$SPX","empty":false,"previousClose":7086.26,"previousCloseDate":1795068000000.0}`},
		{"AAPL  261218C00200000", empty("AAPL  261218C00200000")},
		{"/ESZ26", empty("/ESZ26")},
		{"/ES", empty("/ES")},
		{"EUR/USD", empty("EUR/USD")},
		{"ZQZQZ", empty("ZQZQZ")},
	}
	check := func(when string) {
		t.Helper()
		for _, w := range want {
			rec := get(historyPath(w.symbol, "daily", "2026-11-20", "2026-11-27", "needPreviousClose=true"))
			if rec.Code != http.StatusOK || rec.Body.String() != w.body {
				t.Errorf("%s, %s: %d %s\nwant 200 %s", when, w.symbol, rec.Code, rec.Body, w.body)
			}
			wantFakeHeaders(t, rec.Header(), http.StatusOK)
		}
	}
	check("with nothing set")
	s.SetDailyBars("SPY", DailyBar{Day: "2026-11-24", Open: 1, High: 1, Low: 1, Close: 1, Volume: 1})
	s.SetPriceHistoryAnswer("BOND", HistoryNotFound)
	s.SetDayPhases(true)
	s.SetDayPhases(false)
	check("with other settings")
}

// SetDailyBars makes the fake serve exactly the bars set as a symbol's
// daily candles, in order of day: those of the days asked, however old,
// up to the date of the clock, a day without a session among them, each
// stamped at midnight in Chicago, for a symbol that the world does not
// quote as for one whose made-up candles they replace, and whatever its
// kind's answer; needPreviousClose gives the close of the latest bar
// before the first, if there is one. Weekly bars are not made from them;
// a second call replaces them, a call without bars leaves none, and bad
// bars are refused and change nothing.
func TestSetDailyBars(t *testing.T) {
	r := &recorder{TB: t}
	s, get := loggedIn(t, r)
	s.LoadFixtures()
	// Wednesday 2026-11-25, 10:00 in New York, during the session.
	s.SetNow(func() time.Time { return time.Date(2026, 11, 25, 15, 0, 0, 0, time.UTC) })
	read := historyReader(t, get)
	weekly := historyPath("AAPL", "weekly", "2026-11-16", "2026-11-27", "")
	madeUp := read(weekly).figures()

	bars := []DailyBar{
		{Day: "2026-11-24", Open: 10.5, High: 11, Low: 10.25, Close: 10.75, Volume: 1200},
		{Day: "2026-11-26", Open: 12, High: 12, Low: 12, Close: 12, Volume: 1},
		{Day: "2026-11-20", Open: 9.5, High: 10.25, Low: 9.25, Close: 10, Volume: 1000},
		{Day: "1999-12-31", Open: 1.5, High: 1.5, Low: 1.5, Close: 1.5, Volume: 7},
		{Day: "2026-11-22", Open: 10, High: 10, Low: 10, Close: 10, Volume: 0},
		{Day: "2026-11-25", Open: 10.75, High: 11.5, Low: 10.5, Close: 11.25, Volume: 900},
		{Day: "2026-11-19", Open: 9, High: 9.875, Low: 9, Close: 9.75, Volume: 800},
	}
	s.SetDailyBars("XYZ", bars...)
	s.SetDailyBars("AAPL", bars...)
	bars[0].Close = 99 // the fake keeps a copy of its own
	s.SetPriceHistoryAnswer(UnknownSymbol, HistoryNotFound)
	want := []string{
		"2026-11-20 01:00 9.5 10.25 9.25 10 1000",
		"2026-11-22 01:00 10 10 10 10 0",
		"2026-11-24 01:00 10.5 11 10.25 10.75 1200",
		"2026-11-25 01:00 10.75 11.5 10.5 11.25 900",
	}
	nov19 := time.Date(2026, 11, 19, 1, 0, 0, 0, nytime.NewYork()).UnixMilli()
	for _, symbol := range []string{"XYZ", "AAPL"} {
		h := read(historyPath(symbol, "daily", "2026-11-20", "2400-01-01", "needPreviousClose=true"))
		if got := h.figures(); !slices.Equal(got, want) || h.Empty {
			t.Errorf("%s's bars: %q, want %q", symbol, got, want)
		}
		if h.PreviousClose == nil || *h.PreviousClose != 9.75 || h.PreviousCloseDate == nil || int64(*h.PreviousCloseDate) != nov19 {
			t.Errorf("%s's previous close: %v on %v, want 9.75 on 2026-11-19", symbol, h.PreviousClose, h.PreviousCloseDate)
		}
	}
	if h := read(historyPath("XYZ", "daily", "1999-12-01", "2000-01-04", "")); !slices.Equal(h.figures(), []string{"1999-12-31 01:00 1.5 1.5 1.5 1.5 7"}) {
		t.Errorf("the bar of 1999: %q", h.figures())
	}
	if h := read(historyPath("XYZ", "daily", "1999-12-31", "2026-11-19", "needPreviousClose=true")); len(h.Candles) != 2 || h.PreviousClose != nil {
		t.Errorf("from the first bar, which has none before it: %q, the previous close %v", h.figures(), h.PreviousClose)
	}
	if got := read(weekly).figures(); !slices.Equal(got, madeUp) {
		t.Errorf("AAPL's weeks with bars set: %q, want %q, as made up", got, madeUp)
	}
	if rec := get(historyPath("XYZ", "weekly", "2026-11-16", "2026-11-27", "")); rec.Code != http.StatusNotFound {
		t.Errorf("the weeks of XYZ, which the world does not quote: %d %s, want the 404 of its kind", rec.Code, rec.Body)
	}

	replaced := []string{"2026-11-24 01:00 5.25 5.5 5 5.375 2400"}
	s.SetDailyBars("XYZ", DailyBar{Day: "2026-11-24", Open: 5.25, High: 5.5, Low: 5, Close: 5.375, Volume: 2400})
	xyz := historyPath("XYZ", "daily", "2026-11-20", "2026-11-27", "")
	if got := read(xyz).figures(); !slices.Equal(got, replaced) {
		t.Errorf("XYZ's bars set again: %q, want %q", got, replaced)
	}
	if errs := r.took(); len(errs) > 0 {
		t.Fatalf("reported %q", errs)
	}
	for _, tc := range []struct {
		symbol string
		bars   []DailyBar
		want   string
	}{
		{"", []DailyBar{{Day: "2026-11-24"}}, "no symbol"},
		{"XYZ", []DailyBar{{Day: "2026-11-31"}}, `"2026-11-31": not a date`},
		{"XYZ", []DailyBar{{Day: "2026-11-24"}, {Day: "2026-11-20"}, {Day: "2026-11-24"}}, "two bars of 2026-11-24"},
		{"XYZ", []DailyBar{{Day: "2026-11-24", Close: math.NaN()}}, "JSON cannot hold"},
		{"XYZ", []DailyBar{{Day: "2026-11-24", High: math.Inf(1)}}, "JSON cannot hold"},
	} {
		wantReported(t, r, tc.want, func() { s.SetDailyBars(tc.symbol, tc.bars...) })
	}
	if got := read(xyz).figures(); !slices.Equal(got, replaced) {
		t.Errorf("XYZ's bars after bad ones: %q, want %q", got, replaced)
	}
	s.SetDailyBars("XYZ")
	if h := read(xyz); len(h.Candles) != 0 || !h.Empty || h.Candles == nil {
		t.Errorf("XYZ without bars: %+v, want no candles and empty", h)
	}
}

// SetPriceHistoryAnswer gives each kind of symbol, its quote's
// assetMainType, "" for a quote without one, or UnknownSymbol, the answer
// set, at every frequency: candles made up from the quote's last price, or
// from 100 for a symbol that the world does not quote; 200 without
// candles; or a 400 or a 404 in the Market Data API's form, whose detail
// says it is a guess and names the kind. A request that the fake refuses
// for its query is refused for that first, a future's root is an
// UnknownSymbol, a kind that is not set keeps its default, and an answer
// that is none of the four is refused.
func TestSetPriceHistoryAnswer(t *testing.T) {
	r := &recorder{TB: t}
	s, get := loggedIn(t, r)
	s.LoadFixtures()
	s.SetQuotes(`{"symbol":"NOTYPE","quote":{"lastPrice":10}}`)
	s.SetNow(func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) })
	read := historyReader(t, get)
	path := func(symbol, frequencyType, more string) string {
		return historyPath(symbol, frequencyType, "2026-11-23", "2026-11-25", more)
	}

	s.SetPriceHistoryAnswer("OPTION", HistoryCandles)
	s.SetPriceHistoryAnswer(UnknownSymbol, HistoryCandles)
	s.SetPriceHistoryAnswer("MUTUAL_FUND", HistoryEmpty)
	s.SetPriceHistoryAnswer("FUTURE", HistoryBadRequest)
	s.SetPriceHistoryAnswer("", HistoryNotFound)
	if errs := r.took(); len(errs) > 0 {
		t.Fatalf("reported %q", errs)
	}
	for _, tc := range []struct {
		symbol string
		last   float64
	}{{"AAPL  261218C00200000", 35.1}, {"ZQZQZ", 100}, {"/ES", 100}, {"AAPL", 234.7}} {
		h := read(path(tc.symbol, "daily", ""))
		near := len(h.Candles) == 3 && !h.Empty
		for _, c := range h.Candles {
			near = near && math.Abs(c.Close/tc.last-1) <= 0.031
		}
		if !near {
			t.Errorf("%s: %q, want three days' candles within 3%% of %v", tc.symbol, h.figures(), tc.last)
		}
	}
	for _, symbol := range []string{"SWPPX", "EUR/USD"} {
		if h := read(path(symbol, "daily", "needPreviousClose=true")); len(h.Candles) != 0 || !h.Empty || h.Candles == nil || h.PreviousClose != nil {
			t.Errorf("%s: %+v, want no candles and empty", symbol, h)
		}
	}
	errorAnswers := []struct {
		path      string
		status    int
		title     string
		kind      string
		parameter string
	}{
		{path("/ESZ26", "daily", ""), http.StatusBadRequest, "Bad Request", "a symbol of assetMainType FUTURE", "symbol"},
		{path("/ESZ26", "minute", "frequency=30"), http.StatusBadRequest, "Bad Request", "a symbol of assetMainType FUTURE", "symbol"},
		{path("NOTYPE", "daily", ""), http.StatusNotFound, "Not Found", "a symbol without an assetMainType", "symbol"},
		{path("NOTYPE", "weekly", ""), http.StatusNotFound, "Not Found", "a symbol without an assetMainType", "symbol"},
		{path("NOTYPE", "daily", "frequency=5"), http.StatusBadRequest, "Bad Request", "valid values for frequency", "frequency"},
	}
	for _, tc := range errorAnswers {
		rec := get(tc.path)
		status, title, detail, parameter := marketErrorOf(t, rec.Body.Bytes())
		if rec.Code != tc.status || status != strconv.Itoa(tc.status) || title != tc.title || parameter != tc.parameter ||
			!strings.HasPrefix(detail, "a guess: ") || !strings.Contains(detail, tc.kind) {
			t.Errorf("%s: %d %s, want %d about %s", tc.path, rec.Code, rec.Body, tc.status, tc.kind)
		}
		wantFakeHeaders(t, rec.Header(), tc.status)
	}

	s.SetPriceHistoryAnswer(UnknownSymbol, HistoryNotFound)
	for _, symbol := range []string{"ZQZQZ", "/ES"} {
		rec := get(path(symbol, "daily", ""))
		status, _, detail, _ := marketErrorOf(t, rec.Body.Bytes())
		if rec.Code != http.StatusNotFound || status != "404" || !strings.Contains(detail, "a symbol it does not know") {
			t.Errorf("%s, an UnknownSymbol set to 404: %d %s", symbol, rec.Code, rec.Body)
		}
	}
	wantReported(t, r, "SetPriceHistoryAnswer", func() { s.SetPriceHistoryAnswer("OPTION", HistoryNotFound+1) })
	if h := read(path("AAPL  261218C00200000", "daily", "")); len(h.Candles) != 3 {
		t.Errorf("an option after a refused answer: %q, want its candles still", h.figures())
	}
}

// With SetDayPhases on, a day's candle, made up or set, is not served
// before its session's close, neither before the open nor during the
// session; from the close until 06:00 in New York the next calendar day
// it is stamped at midnight in New York, with 88.6% of its volume, rounded
// down, and the same prices, an early close's from 13:00 and a Friday's
// until Saturday's 06:00; and from then on it is as without the phases.
// Weekly and minute bars are as without them, and SetDayPhases(false)
// turns them off.
func TestDayPhases(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	s.SetDailyBars("XYZ",
		DailyBar{Day: "2026-11-24", Open: 10, High: 10.5, Low: 9.5, Close: 10.25, Volume: 1000},
		DailyBar{Day: "2026-11-25", Open: 10.25, High: 11, Low: 10, Close: 10.75, Volume: 1999})
	read := historyReader(t, get)
	at := func(ny string) {
		t.Helper()
		now, err := time.ParseInLocation("2006-01-02 15:04:05", ny, nytime.NewYork())
		if err != nil {
			t.Fatal(err)
		}
		s.SetNow(func() time.Time { return now })
	}
	aapl := historyPath("AAPL", "daily", "2026-11-23", "2026-11-27", "")
	at("2026-11-28 12:00:00")
	settled := read(aapl)
	if st := settled.stamps(); len(st) != 4 || st[2] != "2026-11-25 01:00" {
		t.Fatalf("AAPL's settled days: %q", st)
	}

	s.SetDayPhases(true)
	for _, tc := range []struct {
		now     string
		days    int // how many of the settled candles are served
		evening int // which of them is stamped at midnight in New York, or -1
	}{
		{"2026-11-25 05:57:00", 2, 1},  // Tuesday's evening ends at 06:00 on Wednesday
		{"2026-11-25 09:00:57", 2, -1}, // before Wednesday's open
		{"2026-11-25 10:17:30", 2, -1}, // during Wednesday's session
		{"2026-11-25 15:59:59", 2, -1},
		{"2026-11-25 16:00:00", 3, 2}, // Wednesday's close
		{"2026-11-25 21:03:22", 3, 2},
		{"2026-11-26 05:59:59", 3, 2},
		{"2026-11-26 06:00:00", 3, -1}, // Thanksgiving's morning
		{"2026-11-27 12:59:59", 3, -1}, // during Friday's session, an early close
		{"2026-11-27 13:00:00", 4, 3},
		{"2026-11-28 05:59:59", 4, 3}, // Friday's evening ends at 06:00 on Saturday
		{"2026-11-28 06:00:00", 4, -1},
	} {
		at(tc.now)
		want := slices.Clone(settled.Candles[:tc.days])
		if tc.evening >= 0 {
			c := &want[tc.evening]
			c.Datetime -= time.Hour.Milliseconds()
			c.Volume = c.Volume * 886 / 1000
		}
		if got := read(aapl); !slices.Equal(got.Candles, want) || got.Empty {
			t.Errorf("at %s: %q, want %q", tc.now, got.figures(), history{Candles: want}.figures())
		}
	}

	xyz := historyPath("XYZ", "daily", "2026-11-23", "2026-11-27", "")
	at("2026-11-25 10:17:30")
	if got, want := read(xyz).figures(), []string{"2026-11-24 01:00 10 10.5 9.5 10.25 1000"}; !slices.Equal(got, want) {
		t.Errorf("set bars during the session: %q, want %q", got, want)
	}
	at("2026-11-25 16:03:22")
	if got, want := read(xyz).figures(), []string{
		"2026-11-24 01:00 10 10.5 9.5 10.25 1000", "2026-11-25 00:00 10.25 11 10 10.75 1771",
	}; !slices.Equal(got, want) {
		t.Errorf("set bars on the evening: %q, want %q", got, want)
	}

	at("2026-11-25 10:17:30")
	for _, p := range []string{
		historyPath("AAPL", "weekly", "2026-11-23", "2026-11-27", ""),
		historyPath("AAPL", "minute", "2026-11-25", "2026-11-25", "frequency=30"),
	} {
		on := get(p).Body.String()
		s.SetDayPhases(false)
		off := get(p).Body.String()
		s.SetDayPhases(true)
		if on != off {
			t.Errorf("%s with the phases on: %s, and off: %s", p, on, off)
		}
	}
	s.SetDayPhases(false)
	if st := read(aapl).stamps(); len(st) != 3 || st[2] != "2026-11-25 01:00" {
		t.Errorf("during Wednesday's session with the phases off: %q, want its candle", st)
	}
}
