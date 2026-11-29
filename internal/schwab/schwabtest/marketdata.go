package schwabtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// MaxQuoteSymbols is the most symbols that the fake quotes in one request,
// as Schwab's spec says: "Search combination should not exceed 500".
const MaxQuoteSymbols = 500

// MaxCandles is the most candles that the fake sends in one answer of
// price history, keeping the newest, as Schwab is reported to cut an
// answer near 40,000.
const MaxCandles = 40000

// A quote is one symbol's quote, as the fake serves it.
type quote struct {
	symbol    string // its key and symbol
	product   string // a future's root, such as /ES, which asks for it too
	assetType string // its assetMainType, which decides whether it has candles
	json      string
	last      float64 // quote.lastPrice, or 100, which the fake's candles start from
}

// readQuote reads body, a JSON object, as the fake serves a quote: its
// symbol, a string that is not empty, is needed; its assetMainType, a
// future's reference.product and its quote.lastPrice are read if they are
// there, and passed over if they are of another JSON type, so that a test
// can plant a quote that the client finds problems in.
func readQuote(body string) (*quote, error) {
	if !isObject(body) {
		return nil, errors.New("a quote is not a JSON object")
	}
	var probe struct {
		Symbol        json.RawMessage `json:"symbol"`
		AssetMainType json.RawMessage `json:"assetMainType"`
		Reference     json.RawMessage `json:"reference"`
		Quote         json.RawMessage `json:"quote"`
	}
	if err := json.Unmarshal([]byte(body), &probe); err != nil {
		return nil, fmt.Errorf("a quote does not decode: %w", err)
	}
	symbol, _ := jsonText(probe.Symbol)
	if symbol == "" {
		return nil, errors.New("a quote has no symbol")
	}
	q := &quote{symbol: symbol, json: body, last: 100}
	q.assetType, _ = jsonText(probe.AssetMainType)
	var reference struct {
		Product json.RawMessage `json:"product"`
	}
	if json.Unmarshal(probe.Reference, &reference) == nil {
		q.product, _ = jsonText(reference.Product)
	}
	var figures struct {
		LastPrice json.RawMessage `json:"lastPrice"`
	}
	if json.Unmarshal(probe.Quote, &figures) == nil {
		if last, err := strconv.ParseFloat(string(figures.LastPrice), 64); err == nil && last > 0 && !math.IsInf(last, 0) {
			q.last = last
		}
	}
	return q, nil
}

// setQuotes adds quotes to the world, each replacing the quote of its
// symbol, if there is one. It needs the lock.
func (s *Server) setQuotes(bodies ...string) error {
	for _, b := range bodies {
		q, err := readQuote(b)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(s.quotes, func(x *quote) bool { return x.symbol == q.symbol }); i >= 0 {
			s.quotes[i] = q
		} else {
			s.quotes = append(s.quotes, q)
		}
	}
	return nil
}

// SetQuotes adds quotes to the world, each a JSON object with a symbol,
// which replaces the quote of that symbol, if there is one. The fake
// serves each as it is given, under its symbol, and the price history of
// a stock, fund or index, or of a quote without an assetMainType, starts
// from its quote.lastPrice.
func (s *Server) SetQuotes(quotes ...string) {
	s.t.Helper()
	s.mu.Lock()
	err := s.setQuotes(quotes...)
	s.mu.Unlock()
	if err != nil {
		s.t.Errorf("schwabtest: SetQuotes: %v", err)
	}
}

// quoteFor returns the quote that symbol asks for: the one of that symbol,
// or else the one whose product it is, as a future's root asks for its
// contract; or nil. It needs the lock.
func (s *Server) quoteFor(symbol string) *quote {
	for _, q := range s.quotes {
		if q.symbol == symbol {
			return q
		}
	}
	for _, q := range s.quotes {
		if q.product != "" && q.product == symbol {
			return q
		}
	}
	return nil
}

// badRequest returns a 400 in the Market Data API's form of error, about
// parameter, whose detail is what, which says that it is a guess. It needs
// the lock.
func (s *Server) badRequest(parameter, what string) answer {
	body := map[string]any{"errors": []any{map[string]any{
		"id": s.uuid(), "status": "400", "title": "Bad Request",
		"detail": "a guess: " + what, "source": map[string]any{"parameter": parameter},
	}}}
	b, err := json.Marshal(body)
	if err != nil {
		panic("schwabtest: encoding an error: " + err.Error())
	}
	return s.built(http.StatusBadRequest, b)
}

// quotesAnswer answers GET /marketdata/v1/quotes: the quote of each symbol
// asked that the world has, in the order asked and each once, under its
// symbol; and, last, an errors entry that lists the others as Schwab's
// does, as they were asked. With no quote, errors is the only key. It
// needs the lock.
func (s *Server) quotesAnswer(q url.Values) answer {
	var asked []string
	for p := range strings.SplitSeq(q.Get("symbols"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			asked = append(asked, p)
		}
	}
	switch {
	case len(asked) == 0:
		return s.badRequest("symbols", "Schwab's answer to a request for quotes without symbols is not recorded")
	case len(asked) > MaxQuoteSymbols:
		return s.badRequest("symbols", "Search combination should not exceed 500.")
	}
	var members [][]byte
	var invalid []string
	sent := map[string]bool{}
	for _, a := range asked {
		qt := s.quoteFor(a)
		switch {
		case qt == nil:
			invalid = append(invalid, a)
		case !sent[qt.symbol]:
			sent[qt.symbol] = true
			key, _ := json.Marshal(qt.symbol)
			members = append(members, slices.Concat(key, []byte(":"), []byte(qt.json)))
		}
	}
	if len(invalid) > 0 {
		list, _ := json.Marshal(invalid)
		members = append(members, slices.Concat([]byte(`"errors":{"invalidSymbols":`), list, []byte("}")))
	}
	return s.built(http.StatusOK, slices.Concat([]byte("{"), bytes.Join(members, []byte(",")), []byte("}")))
}

// A barSize is a frequency of candles, as a request of price history asks
// for it.
type barSize struct {
	minutes int    // 1, 5, 10, 15 or 30 for minute bars; 0 for longer ones
	long    string // daily, weekly or monthly
}

// barSizeOf returns the bar size that q asks for, or what is wrong with q.
func barSizeOf(q url.Values) (barSize, string) {
	frequency := q.Get("frequency")
	if frequency == "" {
		frequency = "1"
	}
	switch ft := q.Get("frequencyType"); ft {
	case "minute":
		n, err := strconv.Atoi(frequency)
		if err != nil || !slices.Contains([]int{1, 5, 10, 15, 30}, n) {
			return barSize{}, "valid values for frequency are 1, 5, 10, 15 and 30"
		}
		return barSize{minutes: n}, ""
	case "daily", "weekly", "monthly":
		if frequency != "1" {
			return barSize{}, "valid values for frequency are 1"
		}
		return barSize{long: ft}, ""
	case "":
		return barSize{}, "the fake needs a frequencyType"
	default:
		return barSize{}, "valid values for frequencyType are minute, daily, weekly and monthly"
	}
}

// millisParam reads q's parameter name as Unix milliseconds.
func millisParam(q url.Values, name string) (time.Time, bool) {
	ms, err := strconv.ParseInt(q.Get(name), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

// The days that Schwab is reported to keep minute bars for: about 48 days
// of one-minute bars, and about nine months of longer ones.
const (
	oneMinuteDays   = 48
	fewMinutesDays  = 270
	earliestSession = nytime.Date("2000-01-03")
)

// priceHistoryAnswer answers GET /marketdata/v1/pricehistory with candles
// that the fake makes up for a symbol of the world's quotes, from its last
// price: for each session of the NYSE between startDate's New York day and
// endDate's, both needed here, at the frequency asked. The window ends at
// the fake's clock: no day after its date has a candle, and no minute bar
// starts after it, the newest being the one in progress, as Schwab's is,
// though with a finished bar's figures. Minute bars cover 09:30 to 16:00,
// on an early close too, or, with needExtendedHoursData, which is true
// unless sent false, the hours that minuteHours gives; and only the days
// that Schwab keeps by the fake's clock. A day's, a week's and a month's
// candle are stamped at midnight in Chicago of the session, of the week's
// Monday and of the month's first day, and a week or month that starts
// before startDate's day is left out. An option, a future, a currency
// pair, another symbol, or a window without sessions, has no candles, as
// Schwab answers an empty window. needPreviousClose adds the close of the
// session before the first candle's. It needs the lock.
func (s *Server) priceHistoryAnswer(q url.Values) answer {
	symbol := q.Get("symbol")
	if symbol == "" {
		return s.badRequest("symbol", "Schwab's answer to a request of price history without a symbol is not recorded")
	}
	size, bad := barSizeOf(q)
	if bad != "" {
		return s.badRequest("frequency", bad)
	}
	start, okStart := millisParam(q, "startDate")
	end, okEnd := millisParam(q, "endDate")
	if !okStart || !okEnd {
		return s.badRequest("startDate", "the fake serves only windows with a startDate and an endDate")
	}
	// Schwab serves nothing after now, so the window ends at the clock,
	// which also bounds the work of an endDate far in the future.
	now := s.now()
	if end.After(now) {
		end = now
	}
	from, to := nytime.DateOf(start), nytime.DateOf(end)
	// Compared as instants, which order a date of any year.
	inOrder := !start.After(end) || from == to
	if size.minutes > 0 {
		days := oneMinuteDays
		if size.minutes > 1 {
			days = fewMinutesDays
		}
		if kept := nytime.DateOf(now.AddDate(0, 0, -days)); from < kept {
			from = kept
		}
	}
	from = max(from, earliestSession)
	var candles []candle
	qt := s.quoteFor(symbol)
	if qt != nil && qt.symbol == symbol && hasCandles(qt.assetType) && inOrder && from <= to {
		sessions, err := nyse.Between(from, to)
		if err != nil {
			return s.badRequest("startDate", err.Error())
		}
		candles = makeCandles(qt, sessions, size, q.Get("needExtendedHoursData") != "false", from, now)
		if len(candles) > MaxCandles {
			candles = candles[len(candles)-MaxCandles:]
		}
	}
	var b bytes.Buffer
	b.WriteString(`{"candles":[`)
	for i, c := range candles {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"open":%s,"high":%s,"low":%s,"close":%s,"volume":%d,"datetime":%d}`,
			price(c.open), price(c.high), price(c.low), price(c.close), c.volume, c.at.UnixMilli())
	}
	key, _ := json.Marshal(symbol)
	fmt.Fprintf(&b, `],"symbol":%s,"empty":%t`, key, len(candles) == 0)
	if q.Get("needPreviousClose") == "true" && len(candles) > 0 {
		// The session before the first candle's, which every candle's
		// stamp is after the close of.
		if previous, err := nyse.LastClosed(candles[0].at); err == nil {
			fmt.Fprintf(&b, `,"previousClose":%s,"previousCloseDate":%d.0`,
				price(dayClose(qt, previous.Date)), chicagoMidnight(previous.Date).UnixMilli())
		}
	}
	b.WriteByte('}')
	return s.built(http.StatusOK, b.Bytes())
}

// hasCandles reports whether a quote of assetType has price history: a
// stock's, a fund's and an index's do, as does a quote without an
// assetMainType, which a test may set.
func hasCandles(assetType string) bool {
	return slices.Contains([]string{"", "EQUITY", "INDEX", "MUTUAL_FUND"}, assetType)
}

// A candle is one bar that the fake makes up.
type candle struct {
	at                     time.Time
	open, high, low, close float64
	volume                 int64
}

// price writes p, a price that cents rounded, as JSON.
func price(p float64) string { return strconv.FormatFloat(p, 'f', -1, 64) }

// cents rounds p to a cent.
func cents(p float64) float64 { return math.Round(p*100) / 100 }

// seed returns a number of symbol's own, so that each symbol's prices
// differ.
func seed(symbol string) float64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(symbol))
	return float64(h.Sum32()%1000) / 1000
}

// dayClose returns the close that the fake gives qt's symbol on the
// session of d: its last price, moved by a wave of a few percent over the
// days.
func dayClose(qt *quote, d nytime.Date) float64 {
	t, _ := time.Parse(time.DateOnly, string(d))
	n := float64(t.Unix() / 86400)
	return cents(qt.last * (1 + 0.03*math.Sin(n/9+seed(qt.symbol)*6)))
}

// chicagoMidnight returns midnight in Chicago at the start of d, which is
// 01:00 in New York, where Schwab stamps a day's candle.
func chicagoMidnight(d nytime.Date) time.Time {
	t, _ := time.ParseInLocation(time.DateOnly, string(d), nytime.NewYork())
	return t.Add(time.Hour)
}

// minuteHours returns the hours of sn's minute bars: 09:30 to 16:00, on
// an early close too, as Schwab keeps them; or, extended, as Schwab served
// them in 2026, round the clock from 20:00 the evening before, a Sunday's
// or a holiday's included, to 20:00, or to 17:00 on an early close. Bars
// start from first, on its grid, and end before end. Of the session in
// progress at now, which with extended hours starts at 20:00 the evening
// before, Schwab serves only the bars from 07:00, and served is then 07:00;
// otherwise it is first.
func minuteHours(sn nyse.Session, extended bool, now time.Time) (first, end, served time.Time) {
	if !extended {
		return sn.Open, sn.Open.Add(390 * time.Minute), sn.Open
	}
	ny := nytime.NewYork()
	y, m, d := sn.Open.In(ny).Date()
	first, end = time.Date(y, m, d-1, 20, 0, 0, 0, ny), sn.Close.Add(4*time.Hour)
	if !now.Before(first) && now.Before(end) {
		return first, end, time.Date(y, m, d, 7, 0, 0, 0, ny)
	}
	return first, end, first
}

// makeCandles makes qt's candles over sessions, in time order, leaving out
// a week or a month that starts before from, and minute bars that the
// fake's clock, now, does not serve: those that start after it, and those
// of the session in progress that minuteHours leaves out. A bar's figures
// depend on its time alone, not on now.
func makeCandles(qt *quote, sessions []nyse.Session, size barSize, extended bool, from nytime.Date, now time.Time) []candle {
	isIndex := strings.HasPrefix(qt.symbol, "$")
	volume := func(v int64) int64 {
		if isIndex {
			return 0
		}
		return v
	}
	var out []candle
	if size.minutes > 0 {
		step := time.Duration(size.minutes) * time.Minute
		for _, sn := range sessions {
			first, end, served := minuteHours(sn, extended, now)
			last := dayClose(qt, sn.Date)
			prev := cents(last * 0.995)
			bars := int(end.Sub(first) / step)
			for i := range bars {
				at := first.Add(time.Duration(i) * step)
				if at.Before(served) || at.After(now) {
					continue
				}
				f := float64(i) / float64(max(bars-1, 1))
				o := cents(prev + (last-prev)*f)
				c := cents(prev + (last-prev)*(f+1/float64(max(bars, 1))))
				out = append(out, candle{
					at: at, open: o, close: c,
					high: cents(math.Max(o, c) + 0.05), low: cents(math.Min(o, c) - 0.05),
					volume: volume(int64(1000 * size.minutes * (1 + i%7))),
				})
			}
		}
		return out
	}
	// A day's, week's or month's candle, from the sessions it holds.
	group := func(sn nyse.Session) nytime.Date {
		switch size.long {
		case "weekly":
			t, _ := time.Parse(time.DateOnly, string(sn.Date))
			return nytime.Date(t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7)).Format(time.DateOnly))
		case "monthly":
			return sn.Date[:8] + "01"
		}
		return sn.Date
	}
	for _, sn := range sessions {
		if group(sn) < from {
			continue
		}
		c := dayClose(qt, sn.Date)
		o := cents(c * 0.997)
		day := candle{
			at: chicagoMidnight(group(sn)), open: o, close: c,
			high: cents(math.Max(o, c) * 1.006), low: cents(math.Min(o, c) * 0.994),
			volume: volume(40_000_000 + int64(seed(qt.symbol)*1e7)),
		}
		if n := len(out); n > 0 && out[n-1].at.Equal(day.at) {
			last := &out[n-1]
			last.close, last.high, last.low = day.close, math.Max(last.high, day.high), math.Min(last.low, day.low)
			last.volume += day.volume
			continue
		}
		out = append(out, day)
	}
	return out
}
