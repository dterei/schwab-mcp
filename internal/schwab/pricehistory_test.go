package schwab

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// A query of price history asks for its frequency by a period type that
// Schwab takes with dates, sends its window in Unix milliseconds and both
// flags, and is refused without a symbol, a frequency of Schwab's, or a
// window whose end is not before its start.
func TestPriceHistoryQueryValues(t *testing.T) {
	start := time.Date(2026, 11, 2, 14, 30, 0, 0, time.UTC)
	end := start.Add(72 * time.Hour)
	for _, tc := range []struct {
		every                                CandleFrequency
		periodType, frequencyType, frequency string
	}{
		{Minute1, "day", "minute", "1"},
		{Minute5, "day", "minute", "5"},
		{Minute10, "day", "minute", "10"},
		{Minute15, "day", "minute", "15"},
		{Minute30, "day", "minute", "30"},
		{DailyBars, "year", "daily", "1"},
		{WeeklyBars, "year", "weekly", "1"},
		{MonthlyBars, "year", "monthly", "1"},
	} {
		q, err := PriceHistoryQuery{Symbol: "$SPX", Frequency: tc.every, Start: start, End: end, PreviousClose: true}.values()
		want := url.Values{
			"symbol": {"$SPX"}, "periodType": {tc.periodType}, "frequencyType": {tc.frequencyType}, "frequency": {tc.frequency},
			"startDate": {"1793629800000"}, "endDate": {"1793889000000"}, "needExtendedHoursData": {"false"},
			"needPreviousClose": {"true"},
		}
		want["period"] = map[bool][]string{true: {"1"}, false: {"20"}}[tc.periodType == "day"]
		if err != nil || q.Encode() != want.Encode() {
			t.Errorf("%s: %s, %v; want %s", tc.every, q.Encode(), err, want.Encode())
		}
	}
	if len(CandleFrequencies()) != 8 {
		t.Errorf("CandleFrequencies() = %q", CandleFrequencies())
	}
	q, _ := PriceHistoryQuery{Symbol: "SPY", Frequency: DailyBars, Start: start, End: start, ExtendedHours: true}.values()
	if q.Get("needExtendedHoursData") != "true" || q.Get("needPreviousClose") != "false" || q.Get("startDate") != q.Get("endDate") {
		t.Errorf("a window of one instant, with extended hours: %s", q.Encode())
	}
	for _, tc := range []struct {
		q    PriceHistoryQuery
		want string
	}{
		{PriceHistoryQuery{Frequency: DailyBars, Start: start, End: end}, "needs a symbol"},
		{PriceHistoryQuery{Symbol: "SPY", Frequency: "2h", Start: start, End: end}, `frequency "2h" is none of`},
		{PriceHistoryQuery{Symbol: "SPY", Start: start, End: end}, `frequency "" is none of`},
		{PriceHistoryQuery{Symbol: "SPY", Frequency: DailyBars, End: end}, "needs a start and an end"},
		{PriceHistoryQuery{Symbol: "SPY", Frequency: DailyBars, Start: start}, "needs a start and an end"},
		{PriceHistoryQuery{Symbol: "SPY", Frequency: DailyBars, Start: end, End: start}, "before its start"},
	} {
		if q, err := tc.q.values(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %s, %v; want an error that says %q", tc.q, q.Encode(), err, tc.want)
		}
	}
}

// A candle's instant is in UTC, and its session day is the New York date
// that a day's, a week's or a month's candle stands for, whether Schwab
// stamped it at midnight in Chicago or in New York; the previous close's
// day is read the same way, and is "" when there is none.
func TestCandleDays(t *testing.T) {
	for _, tc := range []struct {
		at   time.Time
		want Date
	}{
		// Midnight in Chicago and in New York, in standard time and in
		// daylight time.
		{time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC), "2026-11-20"},
		{time.Date(2026, 11, 20, 5, 0, 0, 0, time.UTC), "2026-11-20"},
		{time.Date(2026, 7, 1, 5, 0, 0, 0, time.UTC), "2026-07-01"},
		{time.Date(2026, 7, 1, 4, 0, 0, 0, time.UTC), "2026-07-01"},
		// The Monday after the change to daylight time.
		{time.Date(2026, 3, 9, 5, 0, 0, 0, time.UTC), "2026-03-09"},
	} {
		c := Candle{Datetime: tc.at.UnixMilli()}
		if got := c.SessionDay(); got != tc.want || !c.Time().Equal(tc.at) || c.Time().Location() != time.UTC {
			t.Errorf("%v: %q, %v; want %q", tc.at, got, c.Time(), tc.want)
		}
		ms := float64(tc.at.UnixMilli())
		if got := (PriceHistory{PreviousCloseDate: &ms}).PreviousCloseDay(); got != tc.want {
			t.Errorf("a previous close on %v: %q, want %q", tc.at, got, tc.want)
		}
	}
	if got := (PriceHistory{}).PreviousCloseDay(); got != "" {
		t.Errorf("no previous close: %q", got)
	}
}

// pricehistory.json reads as its days, with the previous close's, though
// its date comes as a float.
func TestPriceHistoryFixture(t *testing.T) {
	ph, err := decodeOne[PriceHistory](readTestdata(t, "pricehistory.json"))
	if err != nil || len(ph.Problems) > 0 || ph.Symbol != "AAPL" || ph.Empty || ph.PreviousClose == nil || *ph.PreviousClose != 227.55 {
		t.Fatalf("%+v, %v", ph, err)
	}
	var days []Date
	for _, c := range ph.Candles {
		days = append(days, c.SessionDay())
	}
	if want := []Date{"2026-11-18", "2026-11-19", "2026-11-20", "2026-11-23", "2026-11-24"}; !slices.Equal(days, want) {
		t.Errorf("days %q, want %q", days, want)
	}
	if got := ph.PreviousCloseDay(); got != "2026-11-17" {
		t.Errorf("the previous close's day: %q", got)
	}
}

// PriceHistory reads the fake's candles: days by session, minute bars of
// the regular session or with extended hours, the previous close when
// asked; an empty window, and a symbol with no history, give an answer
// without candles, not an error.
func TestClientPriceHistory(t *testing.T) {
	cl, f := fixturesClient(t)
	f.SetNow(func() time.Time { return testNow })
	ny := newYork()
	monday, friday := time.Date(2026, 9, 28, 0, 0, 0, 0, ny), time.Date(2026, 10, 2, 23, 0, 0, 0, ny)
	ph, err := cl.PriceHistory(t.Context(), PriceHistoryQuery{Symbol: "AAPL", Frequency: DailyBars, Start: monday, End: friday, PreviousClose: true})
	if err != nil || len(ph.Problems) > 0 || len(ph.Candles) != 5 || ph.Candles[0].SessionDay() != "2026-09-28" ||
		ph.Candles[4].SessionDay() != "2026-10-02" || ph.PreviousCloseDay() != "2026-09-25" || ph.PreviousClose == nil {
		t.Fatalf("AAPL's days: %+v, %v", ph, err)
	}
	if r := f.Requests(); r[len(r)-1].Route != schwabtest.PriceHistoryRoute {
		t.Errorf("the request: %+v", r[len(r)-1])
	}
	day := time.Date(2026, 10, 7, 0, 0, 0, 0, ny)
	for _, tc := range []struct {
		extended bool
		bars     int
		first    string
	}{{false, 78, "09:30"}, {true, 288, "20:00"}} {
		ph, err := cl.PriceHistory(t.Context(), PriceHistoryQuery{
			Symbol: "SPY", Frequency: Minute5, Start: day, End: day.Add(23 * time.Hour), ExtendedHours: tc.extended,
		})
		if err != nil || len(ph.Problems) > 0 || len(ph.Candles) != tc.bars || ph.Candles[0].Time().In(ny).Format("15:04") != tc.first ||
			ph.PreviousClose != nil {
			t.Errorf("5-minute bars, extended %v: %d, %v", tc.extended, len(ph.Candles), err)
		}
	}
	for _, tc := range []struct{ name, symbol string }{{"a weekend", "AAPL"}, {"an unknown symbol", "ZQZQZ"}} {
		start := time.Date(2026, 10, 3, 0, 0, 0, 0, ny)
		if tc.symbol == "ZQZQZ" {
			start = monday
		}
		ph, err := cl.PriceHistory(t.Context(), PriceHistoryQuery{Symbol: tc.symbol, Frequency: DailyBars, Start: start, End: start.Add(47 * time.Hour)})
		if err != nil || len(ph.Problems) > 0 || len(ph.Candles) != 0 || !ph.Empty || ph.Symbol != tc.symbol {
			t.Errorf("%s: %+v, %v", tc.name, ph, err)
		}
	}
	calls := f.APICalls()
	if _, err := cl.PriceHistory(t.Context(), PriceHistoryQuery{Symbol: "AAPL", Frequency: "2h", Start: monday, End: friday}); err == nil {
		t.Error("a frequency of no candles was taken")
	}
	if f.APICalls() != calls {
		t.Error("a refused query was sent")
	}
}
