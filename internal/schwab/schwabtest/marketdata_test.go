package schwabtest

import (
	"bytes"
	"encoding/json"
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
