package mcpserver

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// get_price_history reads one symbol's candles between two New York
// dates. Each page asks Schwab for the whole window again, so that the
// summary is the same on every page, and starts after the cursor's bar.

// intervals are the bar sizes that get_price_history takes, shortest
// first, as schwab.CandleFrequency names them.
var intervals = []string{"1m", "5m", "10m", "15m", "30m", "day", "week", "month"}

// intervalDays are, for each interval, the days that from goes back from
// to when left out, and the most days that one call may ask for, to keep
// a call to a few pages: about 2,000 bars or fewer.
var intervalDays = map[string]struct{ dflt, max int }{
	"1m": {0, 5}, "5m": {4, 30}, "10m": {4, 60}, "15m": {4, 90}, "30m": {4, 180},
	"day": {91, 3660}, "week": {365, 7320}, "month": {1826, 18300},
}

// getPriceHistoryDef is get_price_history's definition.
var getPriceHistoryDef = toolDef{
	name:  "get_price_history",
	title: "Schwab price history",
	description: "One symbol's bars, oldest first, between two New York dates: open, high, low, close and volume, with a " +
		"summary of the whole window on every page (first and last day, open, high, low, close, the close before the " +
		"window, the change and the volume). A day's bar is the regular session. Stocks, funds and indexes ($SPX); " +
		"Schwab has no history of options or futures. Schwab keeps 1-minute bars about 48 days and 5- to 30-minute bars " +
		"about 9 months. Paged: pass next_cursor back as cursor.",
	slot: true,
	args: map[string]argRule{
		"symbol": {desc: "One symbol, in any case, such as SPY, or an index with its $, such as $SPX.", minLen: new(1), maxLen: new(quoteSymbolMax)},
		"interval": {
			desc: "The bar: 1m, 5m, 10m, 15m or 30m minutes, or day (the default), week (stamped on its Monday) or " +
				"month (on its first day).",
			enum: intervals,
		},
		"from": {desc: "The first New York date, YYYY-MM-DD; when left out, to's day for 1m, 4 days before to for the other " +
			"minute bars, 91 days for day, 365 for week and 1826 for month. One call asks for at most 5 days of 1m bars, " +
			"30 of 5m, 60 of 10m, 90 of 15m, 180 of 30m, 3660 of day, 7320 of week and 18300 of month."},
		"to":             {desc: "The last New York date, YYYY-MM-DD, included; today when left out, or when later than today."},
		"extended_hours": {desc: "Minute bars from 04:00 to 20:00 New York time, not only 09:30 to 16:00. Day, week and month bars are the regular session either way."},
		"limit": {
			desc: "The most bars of a page, 1 to 500; 200 when left out. A page also stops at about 20,000 bytes.",
			min:  new(1.0), max: new(500.0),
		},
	},
}

// getPriceHistoryIn is get_price_history's arguments.
type getPriceHistoryIn struct {
	Symbol        string `json:"symbol"`
	Interval      string `json:"interval,omitempty"`
	From          string `json:"from,omitempty"`
	To            string `json:"to,omitempty"`
	ExtendedHours bool   `json:"extended_hours,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	Cursor        string `json:"cursor,omitempty"`
}

// getPriceHistoryOut is get_price_history's answer.
type getPriceHistoryOut struct {
	envelope
	page
	Symbol        Ident        `json:"symbol"` // as asked, upper-cased
	Interval      Ident        `json:"interval"`
	From          Date         `json:"from"` // the days asked, after the defaults
	To            Date         `json:"to"`
	ExtendedHours bool         `json:"extended_hours"`
	Summary       priceSummary `json:"summary"`
	Bars          []priceBar   `json:"bars"` // this page's, oldest first
}

// priceSummary is a summary of every bar of the window, the same on every
// page.
type priceSummary struct {
	Bars  int   `json:"bars"`
	First *Date `json:"first"` // the first bar's day, or null for none
	Last  *Date `json:"last"`
	// Open is the first bar's open, Close the last bar's close, and High
	// and Low the window's.
	Open  lookup.Price `json:"open"`
	High  lookup.Price `json:"high"`
	Low   lookup.Price `json:"low"`
	Close lookup.Price `json:"close"`
	// PrevClose is the close of the session before the first bar's, and
	// PrevCloseDate its day; null when Schwab sent none.
	PrevClose     lookup.Price `json:"prev_close"`
	PrevCloseDate *Date        `json:"prev_close_date"`
	// Change is Close less PrevClose, or less Open when there is no
	// PrevClose, as ChangeFrom says: prev_close or first_open.
	Change     lookup.Price `json:"change"`
	ChangeFrom *Ident       `json:"change_from"`
	ChangePct  Num          `json:"change_pct"` // in percent
	Volume     lookup.Qty   `json:"volume"`     // the bars' sum; null for an index, whose bars have none
}

// A priceBar is one bar.
type priceBar struct {
	// Time is a minute bar's start; Date is a longer bar's session day, the
	// week's Monday or the month's first day. Each is left out of the other
	// kind of bar.
	Time   *Instant     `json:"time,omitempty"`
	Date   *Date        `json:"date,omitempty"`
	Open   lookup.Price `json:"open"`
	High   lookup.Price `json:"high"`
	Low    lookup.Price `json:"low"`
	Close  lookup.Price `json:"close"`
	Volume lookup.Qty   `json:"volume"` // null for an index's bar
}

// priceArgs are get_price_history's canonical arguments, whose digest a
// cursor holds.
type priceArgs struct {
	Symbol        string `json:"symbol"`
	Interval      string `json:"interval"`
	From          string `json:"from"`
	To            string `json:"to"`
	ExtendedHours bool   `json:"extended_hours"`
}

// priceKey is where a page of get_price_history ended: the last bar sent,
// by its Unix milliseconds.
type priceKey struct {
	At int64 `json:"t"`
}

// priceArgsOf checks in, get_price_history's arguments beyond the cursor,
// and applies their defaults. Its errors never quote a value.
func (c *call) priceArgsOf(in getPriceHistoryIn) (priceArgs, error) {
	symbols, err := c.quoteSymbolsOf([]string{in.Symbol})
	if err != nil {
		return priceArgs{}, c.failf(codeBadArgument, "symbol must have a letter, hold only letters, digits, spaces and "+
			"$ / . _ -, and no run of 8 or more digits.")
	}
	a := priceArgs{Symbol: symbols[0], Interval: cmp.Or(in.Interval, "day"), ExtendedHours: in.ExtendedHours}
	days, ok := intervalDays[a.Interval]
	if !ok {
		return a, c.failf(codeBadArgument, "interval takes one of %s.", Ident(strings.Join(intervals, ", ")))
	}
	if a.Interval == "day" || a.Interval == "week" || a.Interval == "month" {
		a.ExtendedHours = false
	}
	today := nytime.DateOf(c.now)
	to := today
	if in.To != "" {
		if _, ok := dayOf(nytime.Date(in.To)); !ok {
			return a, c.failf(codeBadArgument, "to takes a New York date, YYYY-MM-DD.")
		}
		to = min(nytime.Date(in.To), today)
	}
	from := addDays(to, -days.dflt)
	if in.From != "" {
		if _, ok := dayOf(nytime.Date(in.From)); !ok {
			return a, c.failf(codeBadArgument, "from takes a New York date, YYYY-MM-DD.")
		}
		from = nytime.Date(in.From)
	}
	switch {
	case from > to:
		return a, c.failf(codeBadArgument, "from comes after to, or after today when to is later or left out; "+
			"from takes the first day asked, to the last.")
	case daysFrom(from, to)+1 > days.max:
		return a, c.failf(codeBadArgument, "from: one call asks for at most %d days of %s bars; ask for fewer days, or "+
			"a longer interval.", days.max, Ident(a.Interval))
	}
	a.From, a.To = string(from), string(to)
	return a, nil
}

// getPriceHistory answers get_price_history: the window's candles, asked
// of Schwab in one request, summed up, and a page of them.
func getPriceHistory(ctx context.Context, c *call, in getPriceHistoryIn) (getPriceHistoryOut, error) {
	args, err := c.priceArgsOf(in)
	if err != nil {
		return getPriceHistoryOut{}, err
	}
	var after *priceKey
	if in.Cursor != "" {
		after = new(priceKey)
		if err := c.readCursor(in.Cursor, args, after); err != nil {
			return getPriceHistoryOut{}, err
		}
	}
	from, to := nytime.Date(args.From), nytime.Date(args.To)
	q := schwab.PriceHistoryQuery{
		Symbol: args.Symbol, Frequency: schwab.CandleFrequency(args.Interval),
		Start: midnight(from), End: midnight(addDays(to, 1)).Add(-1),
		ExtendedHours: args.ExtendedHours, PreviousClose: true,
	}
	h, err := ask(ctx, c, func(cl *schwab.Client) (schwab.PriceHistory, error) { return cl.PriceHistory(ctx, q) })
	if err != nil {
		return getPriceHistoryOut{}, marketError(c, err)
	}

	minutes := strings.HasSuffix(args.Interval, "m")
	index := strings.HasPrefix(args.Symbol, "$")
	out := getPriceHistoryOut{
		envelope: envelope{Source: sourceSchwab}, page: page{Complete: true},
		Symbol: Ident(args.Symbol), Interval: Ident(args.Interval), From: Date(args.From), To: Date(args.To),
		ExtendedHours: args.ExtendedHours, Summary: c.priceSummaryOf(h, minutes, index), Bars: []priceBar{},
	}
	if len(h.Problems) > 0 {
		c.warnProblems("the price history", [][]schwab.Problem{h.Problems}, "a figure that could not be read is null")
	}
	switch {
	case len(h.Candles) == 0:
		c.warn("no_bars", "Schwab sent no bars of %s for these days: it keeps 1-minute bars about 48 days and 5- to "+
			"30-minute bars about 9 months, and has none for an option, a future or a symbol it does not know.", Ident(args.Symbol))
	case len(h.Candles) >= schwab.MaxCandles-1000:
		out.Complete = false
		c.warn("partial", "Schwab sent %d bars, about its most, so the oldest of the window may be missing; ask for fewer days.",
			len(h.Candles))
	}

	start := 0
	if after != nil {
		start = len(h.Candles)
		for i, k := range h.Candles {
			if k.Datetime > after.At {
				start = i
				break
			}
		}
	}
	bars := make([]priceBar, len(h.Candles)-start)
	sizes := make([]int, len(bars))
	for i := range bars {
		bars[i] = c.priceBarOf(h, start+i, minutes, index)
		b, err := encode(bars[i])
		if err != nil {
			return getPriceHistoryOut{}, err
		}
		sizes[i] = len(b)
	}
	out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
	fixed, err := encode(out)
	if err != nil {
		return getPriceHistoryOut{}, err
	}
	n := c.pageRows(len(fixed), sizes, cmp.Or(in.Limit, 200))
	out.Bars = append(out.Bars, bars[:n]...)
	if n < len(bars) {
		if out.NextCursor, err = c.newCursor(args, priceKey{At: h.Candles[start+n-1].Datetime}); err != nil {
			return getPriceHistoryOut{}, err
		}
	}
	return out, nil
}

// The key paths of a candle's figures.
const (
	candleOpenPath   = "candles.open"
	candleHighPath   = "candles.high"
	candleLowPath    = "candles.low"
	candleClosePath  = "candles.close"
	candleVolumePath = "candles.volume"
)

// candlePrice returns v, a candle's price at path, or none when it is
// unread, or 0, which is no price.
func candlePrice(h schwab.PriceHistory, path string, v float64) lookup.Price {
	if v == 0 || unread(h.Problems, path, v) {
		return lookup.Price{}
	}
	return lookup.PriceOf(v)
}

// priceBarOf returns candle i of h as a bar.
func (c *call) priceBarOf(h schwab.PriceHistory, i int, minutes, index bool) priceBar {
	k := h.Candles[i]
	b := priceBar{
		Open: candlePrice(h, candleOpenPath, k.Open), High: candlePrice(h, candleHighPath, k.High),
		Low: candlePrice(h, candleLowPath, k.Low), Close: candlePrice(h, candleClosePath, k.Close),
	}
	if !index && !unread(h.Problems, candleVolumePath, k.Volume) {
		b.Volume = lookup.QtyOf(k.Volume)
	}
	if minutes {
		b.Time = instantPtr(k.Time())
	} else {
		b.Date = datePtr(k.SessionDay())
	}
	return b
}

// priceSummaryOf sums up every candle of h.
func (c *call) priceSummaryOf(h schwab.PriceHistory, minutes, index bool) priceSummary {
	s := priceSummary{Bars: len(h.Candles)}
	if h.PreviousClose != nil && *h.PreviousClose != 0 {
		s.PrevClose = lookup.PriceOf(*h.PreviousClose)
		s.PrevCloseDate = datePtr(h.PreviousCloseDay())
	}
	if len(h.Candles) == 0 {
		return s
	}
	day := func(k schwab.Candle) *Date {
		if minutes {
			return datePtr(schwab.DateInNewYork(k.Time()))
		}
		return datePtr(k.SessionDay())
	}
	first, last := h.Candles[0], h.Candles[len(h.Candles)-1]
	s.First, s.Last = day(first), day(last)
	s.Open = candlePrice(h, candleOpenPath, first.Open)
	s.Close = candlePrice(h, candleClosePath, last.Close)
	var high, low, volume float64
	highOK, lowOK, volumeOK := true, true, !index
	for i, k := range h.Candles {
		if candlePrice(h, candleHighPath, k.High) == (lookup.Price{}) {
			highOK = false
		} else if i == 0 || k.High > high {
			high = k.High
		}
		if candlePrice(h, candleLowPath, k.Low) == (lookup.Price{}) {
			lowOK = false
		} else if i == 0 || k.Low < low {
			low = k.Low
		}
		if unread(h.Problems, candleVolumePath, k.Volume) {
			volumeOK = false
		}
		volume += k.Volume
	}
	if highOK {
		s.High = lookup.PriceOf(high)
	}
	if lowOK {
		s.Low = lookup.PriceOf(low)
	}
	if volumeOK {
		s.Volume = lookup.QtyOf(volume)
	}
	base, from := 0.0, ""
	switch {
	case s.Close == (lookup.Price{}):
	case h.PreviousClose != nil && *h.PreviousClose != 0:
		base, from = *h.PreviousClose, "prev_close"
	case s.Open != (lookup.Price{}):
		base, from = first.Open, "first_open"
	}
	if from != "" {
		s.Change = lookup.PriceOf(last.Close - base)
		s.ChangeFrom = new(Ident(from))
		// To 4 decimals, as Schwab's own percentages hold no more of worth.
		s.ChangePct = NumValue(math.Round((last.Close-base)/base*100*1e4) / 1e4)
	}
	return s
}
