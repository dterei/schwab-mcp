package schwab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// PriceHistory is one symbol's candles, from GET /marketdata/v1/pricehistory.
//
// Candles come in time order. A window without candles has none, and Empty
// set; whether Empty is ever set beside candles is not known, so go by the
// candles. PreviousClose and PreviousCloseDate come only when the query
// asks for them.
type PriceHistory struct {
	Symbol  string   `json:"symbol"`
	Empty   bool     `json:"empty"`
	Candles []Candle `json:"candles"`
	// PreviousClose is the close of the session before the first candle's;
	// nil when absent.
	PreviousClose *float64 `json:"previousClose,omitempty"`
	// PreviousCloseDate is that session's date as an instant in Unix
	// milliseconds, midnight in Chicago, which Schwab sent as an integer
	// in 2024 and is reported to send as a float since 2026; so it is a
	// float64, which holds every such instant exactly. Nil when absent.
	// PreviousCloseDay gives its date.
	PreviousCloseDate *float64 `json:"previousCloseDate,omitempty"`

	// Problems and Raw are as the package doc describes. Problems include
	// the candles', under "candles".
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes one answer of price history leniently, as the
// package doc describes. It never fails.
func (p *PriceHistory) UnmarshalJSON(b []byte) error {
	type plain PriceHistory
	var w struct {
		plain
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*p = PriceHistory(w.plain)
	ps := recordProblems(b, p, isObject, err, "problems")
	if isObject {
		need(&ps, p.Symbol != "", "symbol")
	}
	p.Problems, p.Raw = ps, copyRaw(b)
	return nil
}

// PreviousCloseDay returns the New York date of the session that
// PreviousClose closed, or "" when there is none.
func (p PriceHistory) PreviousCloseDay() Date {
	if p.PreviousCloseDate == nil {
		return ""
	}
	return sessionDay(int64(*p.PreviousCloseDate))
}

// Candle is one bar of a price history.
//
// Prices have come with up to nine decimals (split-adjusted bars of the
// 1980s) and as whole numbers; Volume is a whole number, 0 for an index on
// most days. An index's 0 is no volume.
type Candle struct {
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume float64 `json:"volume"`
	// Datetime is an instant in Unix milliseconds: a minute bar's start,
	// on its frequency's grid in New York; for a daily, weekly or monthly
	// bar, midnight in Chicago of the session, the week's Monday or the
	// month's first day, or, for the newest daily bar read on its own
	// session's evening, midnight in New York. Time and SessionDay read it.
	Datetime int64 `json:"datetime"`
}

// Time returns the candle's instant, in UTC.
func (c Candle) Time() time.Time { return time.UnixMilli(c.Datetime).UTC() }

// SessionDay returns the New York date that a daily, weekly or monthly
// candle stands for: the session, the week's Monday or the month's first
// day. Schwab stamps such a candle at midnight in Chicago, or in New York,
// so the date of its instant six hours on names it either way. For a
// minute bar, use DateInNewYork(c.Time()).
func (c Candle) SessionDay() Date { return sessionDay(c.Datetime) }

// sessionDay returns the New York date of ms, Unix milliseconds of a
// midnight in Chicago or New York, six hours on.
func sessionDay(ms int64) Date {
	return DateInNewYork(time.UnixMilli(ms).Add(6 * time.Hour))
}

// CandleFrequency is how long a candle of price history spans.
type CandleFrequency string

// The candles that Schwab serves.
const (
	Minute1     CandleFrequency = "1m"
	Minute5     CandleFrequency = "5m"
	Minute10    CandleFrequency = "10m"
	Minute15    CandleFrequency = "15m"
	Minute30    CandleFrequency = "30m"
	DailyBars   CandleFrequency = "day"
	WeeklyBars  CandleFrequency = "week"
	MonthlyBars CandleFrequency = "month"
)

// CandleFrequencies returns every candle frequency, shortest first.
func CandleFrequencies() []CandleFrequency {
	return []CandleFrequency{Minute1, Minute5, Minute10, Minute15, Minute30, DailyBars, WeeklyBars, MonthlyBars}
}

// params returns the periodType, period, frequencyType and frequency that
// ask for f, as schwab-py's helpers send them with dates, a combination
// that its live tests hold Schwab to take: the dates decide the window,
// and the period only has to be one that Schwab takes for the periodType.
func (f CandleFrequency) params() (periodType, period, frequencyType, frequency string, ok bool) {
	switch f {
	case Minute1, Minute5, Minute10, Minute15, Minute30:
		return "day", "1", "minute", string(f[:len(f)-1]), true
	case DailyBars:
		return "year", "20", "daily", "1", true
	case WeeklyBars:
		return "year", "20", "weekly", "1", true
	case MonthlyBars:
		return "year", "20", "monthly", "1", true
	}
	return "", "", "", "", false
}

// MaxCandles is about the most candles that Schwab sends in one answer:
// it is reported to cut a longer one near 40,000, keeping the newest.
const MaxCandles = 40000

// PriceHistoryQuery asks for one symbol's candles.
type PriceHistoryQuery struct {
	// Symbol is a stock's, a fund's, or an index's with its $, such as
	// $SPX. Options and futures have no history.
	Symbol    string
	Frequency CandleFrequency
	// Start and End bound the candles' instants. Both are needed, and End
	// must not come before Start. Schwab is reported to widen each to its
	// New York day, and to serve what it keeps of an older window, or
	// nothing.
	Start, End time.Time
	// ExtendedHours asks for minute bars outside the regular session,
	// which Schwab sends unless told not to; it is always sent. Daily and
	// longer candles cover the regular session either way.
	ExtendedHours bool
	// PreviousClose asks for the close of the session before the first
	// candle's.
	PreviousClose bool
}

// values returns the query parameters of q, or an error for a query that
// Schwab would refuse.
func (q PriceHistoryQuery) values() (url.Values, error) {
	periodType, period, frequencyType, frequency, ok := q.Frequency.params()
	switch {
	case q.Symbol == "":
		return nil, errors.New("a price history query needs a symbol")
	case !ok:
		names := make([]string, 0, len(CandleFrequencies()))
		for _, f := range CandleFrequencies() {
			names = append(names, string(f))
		}
		return nil, fmt.Errorf("a price history query's frequency %q is none of %v", q.Frequency, names)
	case q.Start.IsZero() || q.End.IsZero():
		return nil, errors.New("a price history query needs a start and an end")
	case q.End.Before(q.Start):
		return nil, fmt.Errorf("a price history query ends at %s, before its start, %s",
			q.End.UTC().Format(time.RFC3339), q.Start.UTC().Format(time.RFC3339))
	}
	return url.Values{
		"symbol":                {q.Symbol},
		"periodType":            {periodType},
		"period":                {period},
		"frequencyType":         {frequencyType},
		"frequency":             {frequency},
		"startDate":             {strconv.FormatInt(q.Start.UnixMilli(), 10)},
		"endDate":               {strconv.FormatInt(q.End.UnixMilli(), 10)},
		"needExtendedHoursData": {strconv.FormatBool(q.ExtendedHours)},
		"needPreviousClose":     {strconv.FormatBool(q.PreviousClose)},
	}, nil
}

// PriceHistory returns the candles that q asks for, as Schwab sends them.
// A window without candles gives an answer without them, not an error.
// An answer of about MaxCandles may have lost its oldest candles.
func (c *Client) PriceHistory(ctx context.Context, q PriceHistoryQuery) (PriceHistory, error) {
	query, err := q.values()
	if err != nil {
		return PriceHistory{}, err
	}
	r, err := c.get(ctx, "/marketdata/v1/pricehistory", query)
	if err != nil {
		return PriceHistory{}, err
	}
	return one[PriceHistory](r, "the price history")
}
