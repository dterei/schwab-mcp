package history

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// candle is a candle of a test's answer: of day's session, closing at
// close, its open at close, its high a dollar over it and its low a dollar
// under, with volume, and stamped at stamp, or when stamp is 0 at midnight
// in Chicago, as Schwab stamps a settled daily candle.
type candle struct {
	day    nytime.Date
	close  float64
	volume int64
	stamp  int64
}

// chicago returns the stamp of a settled daily candle of day: midnight in
// Chicago, which is 01:00 in New York.
func chicago(day nytime.Date) int64 { return midnight(day).Add(time.Hour).UnixMilli() }

// candlesJSON returns an answer of symbol's price history that holds cs,
// as Schwab writes one.
func candlesJSON(symbol string, cs ...candle) string {
	var parts []string
	for _, c := range cs {
		stamp := c.stamp
		if stamp == 0 {
			stamp = chicago(c.day)
		}
		parts = append(parts, fmt.Sprintf(`{"open":%v,"high":%v,"low":%v,"close":%v,"volume":%d,"datetime":%d}`,
			c.close, c.close+1, c.close-1, c.close, c.volume, stamp))
	}
	return fmt.Sprintf(`{"symbol":%q,"empty":%t,"candles":[%s]}`, symbol, len(cs) == 0, strings.Join(parts, ","))
}

// priceRead returns a read of symbol's daily candles of the days from first
// to last, sent a second before answered, whose window runs from the start
// of first to the end of last in New York, and whose answer is body, with
// its Raw.
func priceRead(t *testing.T, symbol string, first, last nytime.Date, answered time.Time, body string) PriceHistoryRead {
	t.Helper()
	var a schwab.PriceHistory
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	return PriceHistoryRead{
		Read:  Read{SentAt: answered.Add(-time.Second), AnsweredAt: answered},
		First: first, Last: last,
		Query: schwab.PriceHistoryQuery{
			Symbol: symbol, Frequency: schwab.DailyBars, Start: midnight(first), End: midnight(nextDay(last)).Add(-time.Millisecond),
		},
		Answer: &a,
	}
}

// recordPrices records r in s, and fails the test if it is refused.
func recordPrices(t *testing.T, s *Store, r PriceHistoryRead) PricesRecorded {
	t.Helper()
	rec, err := s.RecordPriceHistory(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// A read of price history keeps each candle of the days asked for whose
// session had closed when Schwab answered, keyed by its session's day: a
// neighbour's candle and one of a session still open are counted and not
// kept; the same figures again write nothing; a candle read on its
// session's evening, stamped at midnight in New York, is provisional, and
// a later read's, stamped again and with more volume, is kept beside
// it. A day that a later read left out is recorded absent; a corrected
// close is a revision, and a split refetch one split, against the previous
// answered read. An empty answer leaves out every day, and keeps the basis
// where it was. A figure that Schwab sent as null is kept as none, and the
// same again is the same. A refused read and a failed one are recorded
// with their status and their error masked, and keep nothing; a read of
// what is no ticker, of another frequency, of days outside its window or
// without its answer is refused, and nothing is recorded. A later read of
// fewer days is the basis alone: the view holds only its days, and it
// records absent only days inside them. An index's candle of volume 0,
// stamped again overnight and the same in every figure, is kept beside the
// evening's, and the view takes its new stamp. A store that holds these
// reads alone holds evidence, as Evidence counts it, and so is not as a
// new one.
func TestRecordPriceHistory(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	ny := nytime.NewYork()
	at := func(day, hour int) time.Time { return time.Date(2026, time.November, day, hour, 0, 0, 0, ny) }
	const mon, fri = nytime.Date("2026-11-02"), nytime.Date("2026-11-06")
	week := func(closes ...float64) []candle {
		var cs []candle
		for i, c := range closes {
			cs = append(cs, candle{day: nytime.Date(fmt.Sprintf("2026-11-%02d", 2+i)), close: c, volume: 1000})
		}
		return cs
	}
	bars := func() int64 { return storeInt(t, s, "SELECT count(*) FROM price_bar") }
	check := func(what string, got, want PricesRecorded) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: recorded %+v\nwant %+v", what, got, want)
		}
	}

	// Friday before the close: Thursday's candle and the week's before it
	// are kept, a neighbour's and Friday's are not.
	friday := week(10, 11, 12, 13, 14)
	first := append([]candle{{day: "2026-10-30", close: 9, volume: 1000}}, friday...)
	check("before the close", recordPrices(t, s, priceRead(t, "XYZ", mon, fri, at(6, 15), candlesJSON("XYZ", first...))),
		PricesRecorded{Ref: "P1", New: 4, Unclosed: 1, Outside: 1, First: mon, Last: "2026-11-05"})

	// Friday evening: Friday's candle, stamped at midnight in New York, is
	// new and provisional, and nothing else is written.
	evening := week(10, 11, 12, 13, 14)
	evening[4].stamp, evening[4].volume = midnight(fri).UnixMilli(), 800
	check("in the evening", recordPrices(t, s, priceRead(t, "XYZ", mon, fri, at(6, 18), candlesJSON("XYZ", evening...))),
		PricesRecorded{Ref: "P2", New: 1, Same: 4, Provisional: 1, First: mon, Last: fri})
	if n := bars(); n != 5 {
		t.Errorf("the store holds %d candles, want 5", n)
	}

	// Monday: Friday's candle restamped with its whole volume, Wednesday's
	// close corrected, and Tuesday left out.
	monday := week(10, 11, 12.5, 13, 14)
	monday[4].volume = 1200
	monday = slices.Delete(monday, 1, 2)
	check("on Monday", recordPrices(t, s, priceRead(t, "XYZ", mon, fri, at(9, 10), candlesJSON("XYZ", monday...))),
		PricesRecorded{
			Ref: "P3", Same: 2, Changed: 2, Absent: 1, First: mon, Last: fri,
			Adjustments: []PriceAdjustment{{Kind: "revision", Before: "2026-11-05", Days: 1}},
		})

	// A 2-for-1 split from Friday: every close before it is halved, and
	// Tuesday's is served again.
	split := week(5, 5.5, 6.25, 6.5, 14)
	split[4].volume = 1200
	check("after a split", recordPrices(t, s, priceRead(t, "XYZ", mon, fri, at(10, 10), candlesJSON("XYZ", split...))),
		PricesRecorded{
			Ref: "P4", Same: 1, Changed: 4, First: mon, Last: fri,
			Adjustments: []PriceAdjustment{{Kind: "split", Before: fri, Factor: 0.5, P: 2, Q: 1, Days: 3}},
		})
	if n := bars(); n != 11 {
		t.Errorf("the store holds %d candles, want 11", n)
	}

	// An empty answer leaves out every day; the split read stays the basis.
	check("an empty answer", recordPrices(t, s, priceRead(t, "XYZ", mon, fri, at(11, 10), candlesJSON("XYZ"))),
		PricesRecorded{Ref: "P5", Absent: 5})
	if got := storeRows(t, s, "SELECT day, close, basis_read, first_served_by FROM prices WHERE symbol = 'XYZ' ORDER BY day"); fmt.Sprint(got) !=
		"[[2026-11-02 5 P4 P4] [2026-11-03 5.5 P4 P4] [2026-11-04 6.25 P4 P4] [2026-11-05 6.5 P4 P4] [2026-11-06 14 P4 P3]]" {
		t.Errorf("the prices are %v", got)
	}
	if got := storeRows(t, s, "SELECT day, read_id FROM price_absent ORDER BY read_id, day"); fmt.Sprint(got) !=
		"[[2026-11-03 3] [2026-11-02 5] [2026-11-03 5] [2026-11-04 5] [2026-11-05 5] [2026-11-06 5]]" {
		t.Errorf("the absences are %v", got)
	}

	// A close sent as null is kept as none, and is the same as none.
	null := strings.Replace(candlesJSON("ABC", week(20)...), `"close":20`, `"close":null`, 1)
	check("a null close", recordPrices(t, s, priceRead(t, "ABC", mon, mon, at(3, 10), null)),
		PricesRecorded{Ref: "P6", New: 1, First: mon, Last: mon})
	check("a null close again", recordPrices(t, s, priceRead(t, "ABC", mon, mon, at(4, 10), null)),
		PricesRecorded{Ref: "P7", Same: 1, First: mon, Last: mon})
	if got := storeRows(t, s, "SELECT open, close IS NULL, volume, raw IS NOT NULL, json_array_length(problems) FROM price_bar b JOIN price_read r ON r.price_read_id = b.read_id WHERE b.symbol = 'ABC'"); fmt.Sprint(got) != "[[20 1 1000 1 1]]" {
		t.Errorf("the candle with a null close is %v", got)
	}

	// A refusal and a failure keep their status and their error, masked.
	refused := priceRead(t, "QRS", mon, fri, at(9, 11), candlesJSON("QRS"))
	refused.Answer, refused.Err = nil, &schwab.Error{Status: 400, CorrelID: "c-1", Message: "no history for account " + individual}
	check("a refusal", recordPrices(t, s, refused), PricesRecorded{Ref: "P8"})
	failed := refused
	failed.Err = errors.New("reading QRS for 1234 5678: connection reset")
	check("a failure", recordPrices(t, s, failed), PricesRecorded{Ref: "P9"})
	if got := storeRows(t, s, `SELECT r.outcome, r.http_status, r.correlation_id, r.error, r.empty, r.digest IS NULL, v.candles
		FROM price_read r JOIN price_reads v ON v.ref = 'P' || r.price_read_id WHERE r.symbol = 'QRS' ORDER BY r.price_read_id`); fmt.Sprint(got) !=
		"[[refused 400 c-1 HTTP 400 from Schwab: no history for account ...135 (correlation ID c-1) NULL 1 0] [failed NULL NULL reading QRS for ...678: connection reset NULL 1 0]]" {
		t.Errorf("the refused and failed reads are %v", got)
	}

	// What the store does not record.
	reads := storeInt(t, s, "SELECT count(*) FROM price_read")
	good := priceRead(t, "XYZ", mon, fri, at(12, 10), candlesJSON("XYZ", friday...))
	for _, c := range []struct {
		change func(*PriceHistoryRead)
		want   string
	}{
		{func(r *PriceHistoryRead) { r.Query.Symbol = "037833100" }, `"...100" is neither a ticker nor a $ index`},
		{func(r *PriceHistoryRead) { r.Query.Symbol = "XYZ   261218C00050000" }, "neither a ticker nor a $ index"},
		{func(r *PriceHistoryRead) { r.Query.Symbol = "/ESZ26" }, "neither a ticker nor a $ index"},
		{func(r *PriceHistoryRead) { r.Query.Symbol = individual }, `"...135" is neither a ticker nor a $ index`},
		{func(r *PriceHistoryRead) { r.Query.Symbol = "" }, `"" is neither a ticker nor a $ index`},
		{func(r *PriceHistoryRead) { r.Query.Frequency = schwab.WeeklyBars }, `the store keeps daily candles, not "week"`},
		{func(r *PriceHistoryRead) { r.Query.Start = time.Time{} }, "its query has no window"},
		{func(r *PriceHistoryRead) { r.Query.End = r.Query.Start.Add(-time.Second) }, "ends before it starts"},
		{func(r *PriceHistoryRead) { r.First, r.Last = r.Last, r.First }, "are not days in order"},
		{func(r *PriceHistoryRead) { r.Last = "2026-11-6" }, "are not days in order"},
		{func(r *PriceHistoryRead) { r.First = "2026-10-30" }, "are not inside its window's, 2026-11-02 to 2026-11-06"},
		{func(r *PriceHistoryRead) { r.Answer = nil }, "it has no answer with its raw JSON"},
		{func(r *PriceHistoryRead) { a := *r.Answer; a.Raw = nil; r.Answer = &a }, "it has no answer with its raw JSON"},
		{func(r *PriceHistoryRead) { r.SentAt = r.AnsweredAt.Add(time.Second) }, "before it was sent"},
	} {
		r := good
		c.change(&r)
		if _, err := s.RecordPriceHistory(t.Context(), r); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("recording a read of %q: %v, want %q", r.Query.Symbol, err, c.want)
		}
	}
	if n := storeInt(t, s, "SELECT count(*) FROM price_read"); n != reads {
		t.Errorf("the refusals recorded %d reads", n-reads)
	}
	index := good
	index.Query.Symbol, index.Answer = "$SPX", nil
	index.Err = &schwab.Error{Status: 404}
	check("an index", recordPrices(t, s, index), PricesRecorded{Ref: "P10"})

	// A later read of fewer days, after a 2-for-1 split, is the basis
	// alone: the view holds its days, at its halved closes, and none before
	// them, which it did not ask for and so does not leave out; a read of
	// those days without Thursday leaves out Thursday alone.
	const wed = nytime.Date("2026-11-04")
	check("a read of the week", recordPrices(t, s, priceRead(t, "NRW", mon, fri, at(9, 12), candlesJSON("NRW", week(10, 12, 14, 16, 18)...))),
		PricesRecorded{Ref: "P11", New: 5, First: mon, Last: fri})
	halved := week(10, 12, 7, 8, 18)[2:]
	check("a read from Wednesday after a split", recordPrices(t, s, priceRead(t, "NRW", wed, fri, at(10, 12), candlesJSON("NRW", halved...))),
		PricesRecorded{
			Ref: "P12", Same: 1, Changed: 2, First: wed, Last: fri,
			Adjustments: []PriceAdjustment{{Kind: "split", Before: fri, Factor: 0.5, P: 2, Q: 1, Days: 2}},
		})
	view := func() string {
		return fmt.Sprint(storeRows(t, s, "SELECT day, close, basis_read FROM prices WHERE symbol = 'NRW' ORDER BY day"))
	}
	if got := view(); got != "[[2026-11-04 7 P12] [2026-11-05 8 P12] [2026-11-06 18 P12]]" {
		t.Errorf("the prices after a read from Wednesday are %s", got)
	}
	check("a read from Wednesday without Thursday", recordPrices(t, s, priceRead(t, "NRW", wed, fri, at(11, 12), candlesJSON("NRW", halved[0], halved[2]))),
		PricesRecorded{Ref: "P13", Same: 2, Absent: 1, First: wed, Last: fri})
	if got := view(); got != "[[2026-11-04 7 P13] [2026-11-06 18 P13]]" {
		t.Errorf("the prices after a read without Thursday are %s", got)
	}
	if got := storeRows(t, s, "SELECT day, read_id FROM price_absent WHERE symbol = 'NRW'"); fmt.Sprint(got) != "[[2026-11-05 13]]" {
		t.Errorf("the absences of the reads from Wednesday are %v", got)
	}

	// An index's candle, of volume 0, stamped again overnight and changed
	// in nothing else, is kept beside the evening's, and settled: the view
	// takes its stamp.
	check("an index in the evening", recordPrices(t, s, priceRead(t, "$SPX", fri, fri, at(6, 18),
		candlesJSON("$SPX", candle{day: fri, close: 6000, stamp: midnight(fri).UnixMilli()}))),
		PricesRecorded{Ref: "P14", New: 1, Provisional: 1, First: fri, Last: fri})
	check("an index the next morning", recordPrices(t, s, priceRead(t, "$SPX", fri, fri, at(7, 10), candlesJSON("$SPX", candle{day: fri, close: 6000}))),
		PricesRecorded{Ref: "P15", Changed: 1, First: fri, Last: fri})
	if got := storeRows(t, s, "SELECT stamp_ms, volume FROM prices WHERE symbol = '$SPX'"); fmt.Sprint(got) != fmt.Sprintf("[[%d 0]]", chicago(fri)) {
		t.Errorf("the index's price is %v, want its stamp %d", got, chicago(fri))
	}

	// The store holds no evidence but these reads, and is no new store.
	if c, err := s.Evidence(t.Context()); err != nil || c != (Counts{PriceReads: 15}) {
		t.Errorf("the store's evidence is %+v, %v; want its 15 price reads alone", c, err)
	}
}

// A candle may yet change when it is stamped at midnight in New York,
// whenever it was read, and when it was read before 06:00 in New York on
// the calendar day after its session, a Saturday for a Friday's, though it
// is stamped at midnight in Chicago: Schwab has been seen to stamp it again
// by 05:57, and not just when. From 06:00 that day it is settled.
func TestPriceBarProvisional(t *testing.T) {
	t.Parallel()
	ny := nytime.NewYork()
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, time.November, day, hour, minute, 0, 0, ny)
	}
	const thu, fri = nytime.Date("2026-11-05"), nytime.Date("2026-11-06")
	for _, tc := range []struct {
		name     string
		bar      PriceBar
		answered time.Time
		want     bool
	}{
		{"stamped at midnight in New York, read a week later", PriceBar{Day: thu, Stamp: midnight(thu).UnixMilli()}, at(12, 10, 0), true},
		{"stamped in Chicago, read at 05:58 the next day", PriceBar{Day: thu, Stamp: chicago(thu)}, at(6, 5, 58), true},
		{"stamped in Chicago, read at 06:00 the next day", PriceBar{Day: thu, Stamp: chicago(thu)}, at(6, 6, 0), false},
		{"a Friday's, read at 05:59 on Saturday", PriceBar{Day: fri, Stamp: chicago(fri)}, at(7, 5, 59), true},
		{"a Friday's, read at 06:00 on Saturday", PriceBar{Day: fri, Stamp: chicago(fri)}, at(7, 6, 0), false},
	} {
		if got := tc.bar.Provisional(tc.answered); got != tc.want {
			t.Errorf("%s: provisional %v, want %v", tc.name, got, tc.want)
		}
	}
}

// An answer gives the store its candles of the days asked for, in order of
// day; its digest; its symbol only when it is not the one asked for; and
// its raw JSON only when it has problems, or a key that the records do not
// read. A figure that is null, absent or no number is NaN, and so is a
// volume that is no whole number, which is a problem; a second candle of a
// day is a problem, and not kept; a candle without its datetime has no day,
// and is outside the days asked for.
func TestPriceAnswer(t *testing.T) {
	t.Parallel()
	answered := time.Date(2026, time.November, 9, 10, 0, 0, 0, nytime.NewYork())
	read := func(symbol, body string) priceAnswer {
		t.Helper()
		p, err := readPriceAnswer(priceRead(t, symbol, "2026-11-02", "2026-11-06", answered, body))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	week := []candle{{day: "2026-11-04", close: 12, volume: 3}, {day: "2026-11-02", close: 10, volume: 1}}
	clean := candlesJSON("XYZ", week...)
	p := read("XYZ", clean)
	if p.raw.Valid || p.symbol.Valid || len(p.problems) > 0 || p.digest != sha256.Sum256([]byte(clean)) || p.empty {
		t.Errorf("a clean answer: raw %v, symbol %v, problems %v, digest %x, empty %v", p.raw.Valid, p.symbol, p.problems, p.digest, p.empty)
	}
	if got := fmt.Sprint(p.kept); got != fmt.Sprintf("[{2026-11-02 10 11 9 10 1 %d} {2026-11-04 12 13 11 12 3 %d}]", chicago("2026-11-02"), chicago("2026-11-04")) {
		t.Errorf("a clean answer keeps %s", got)
	}
	if p := read("XYZ.B", strings.Replace(clean, `"XYZ"`, `"XYZ/B"`, 1)); p.symbol.String != "XYZ/B" || p.raw.Valid {
		t.Errorf("an answer of another symbol: %v, raw %v", p.symbol, p.raw.Valid)
	}
	if p := read("XYZ", strings.Replace(clean, `"volume":3,`, `"volume":3,"vwap":12.1,`, 1)); !p.raw.Valid || len(p.problems) > 0 {
		t.Errorf("an answer with a key the records do not read: raw %v, problems %v", p.raw.Valid, p.problems)
	}

	odd := candlesJSON("XYZ",
		candle{day: "2026-11-02", close: 10, volume: 1},
		candle{day: "2026-11-02", close: 10.5, volume: 1, stamp: midnight("2026-11-02").UnixMilli()},
		candle{day: "2026-11-03", close: 11, volume: 2},
		candle{day: "2026-11-04", close: 12, volume: 3},
		candle{day: "2026-11-05", close: 13, volume: 4})
	odd = strings.Replace(odd, `"close":11,`, `"close":"11",`, 1)
	odd = strings.Replace(odd, `"volume":3,`, `"volume":3.5,`, 1)
	odd = strings.Replace(odd, fmt.Sprintf(`,"datetime":%d`, chicago("2026-11-05")), "", 1)
	p = read("XYZ", odd)
	if got := fmt.Sprint(p.kept); got != fmt.Sprintf("[{2026-11-02 10 11 9 10 1 %d} {2026-11-03 11 12 10 NaN 2 %d} {2026-11-04 12 13 11 12 NaN %d}]",
		chicago("2026-11-02"), chicago("2026-11-03"), chicago("2026-11-04")) {
		t.Errorf("an odd answer keeps %s", got)
	}
	var problems []string
	for _, x := range p.problems {
		problems = append(problems, x.String())
	}
	if want := []string{
		"candles.close: Schwab sent a string where a number was expected",
		"candles.datetime: missing, though Schwab sends it on every record of its kind",
		"candles: a second candle of 2026-11-02, which the store does not keep",
		"candles.volume: 2026-11-04's volume, 3.5, is not a whole number; the store keeps none",
	}; !slices.Equal(problems, want) {
		t.Errorf("an odd answer's problems are %q\nwant %q", problems, want)
	}
	if !p.raw.Valid || p.outside != 1 || !p.served["2026-11-02"] || p.served["2026-11-05"] {
		t.Errorf("an odd answer: raw %v, outside %d, served %v", p.raw.Valid, p.outside, p.served)
	}
}

// CompareCloses tells a split, a dividend-like factor and a revision apart
// on the days that both reads hold a close of, whatever their order: one
// factor on every common day up to one that did not change is a split
// when it is q/p of p and q up to 50, a dividend when it is no such ratio
// between 0.9 and 1, and else a revision of that factor; any other change,
// and every change after such a run, is a revision without one. Closes
// that differ only by Schwab's rounding are one factor; closes further
// apart than 1e-5 are not. A revision without one is Stacked when its days
// are every common day before a day, in two or more runs of one factor, as
// two or three adjustments for dividends between the reads give: not of a
// correction of the first common day alone, which is one run, nor of runs
// whose last factor, or one's over the next's, is not between 0.9 and 1,
// nor when a common day before its last changed day did not change.
func TestCompareCloses(t *testing.T) {
	t.Parallel()
	days := []nytime.Date{"2026-11-02", "2026-11-03", "2026-11-04", "2026-11-05", "2026-11-06"}
	bars := func(closes ...float64) []PriceBar {
		var out []PriceBar
		for i, c := range closes {
			if !math.IsInf(c, -1) { // -Inf leaves the day out
				out = append(out, PriceBar{Day: days[i], Close: c, Volume: float64(i)})
			}
		}
		return out
	}
	gone := math.Inf(-1)
	nan := math.NaN()
	for _, c := range []struct {
		name       string
		old, young []PriceBar
		want       []PriceAdjustment
	}{
		{"nothing changed", bars(10, 20, 30), []PriceBar{{Day: days[0], Close: 10, Volume: 7}, {Day: days[1], Close: 20}}, nil},
		{
			"a 2-for-1 split", bars(10, 20, 30, 40), bars(5, 10, 15, 40),
			[]PriceAdjustment{{Kind: "split", Before: days[3], Factor: 0.5, P: 2, Q: 1, Days: 3}},
		},
		{
			"a split on every common day, bounded by the newer read's next day", bars(10, 20, 30), bars(5, 10, 15, 41),
			[]PriceAdjustment{{Kind: "split", Before: days[3], Factor: 0.5, P: 2, Q: 1, Days: 3}},
		},
		{
			"a split on every day the newer read holds", bars(10, 20, 30), bars(5, 10, 15),
			[]PriceAdjustment{{Kind: "split", Before: "", Factor: 0.5, P: 2, Q: 1, Days: 3}},
		},
		{
			"a 3-for-2 split, rounded", bars(30.01, 45.37, 60.5, 61), bars(20.006667, 30.246667, 40.333333, 61),
			[]PriceAdjustment{{Kind: "split", Before: days[3], Factor: 2.0 / 3, P: 3, Q: 2, Days: 3}},
		},
		{
			"a 1-for-10 reverse split", bars(1.5, 1.25, 2), bars(15, 12.5, 2),
			[]PriceAdjustment{{Kind: "split", Before: days[2], Factor: 10, P: 1, Q: 10, Days: 2}},
		},
		{
			"a 7-for-3 split", bars(70, 140, 9), bars(30, 60, 9),
			[]PriceAdjustment{{Kind: "split", Before: days[2], Factor: 3.0 / 7, P: 7, Q: 3, Days: 2}},
		},
		{
			"51-for-1 is no split", bars(51, 102, 9), bars(1, 2, 9),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Factor: 1.0 / 51, Days: 2}},
		},
		{
			"a dividend-like factor", bars(50, 100, 70, 80), bars(49.86, 99.72, 70, 80),
			[]PriceAdjustment{{Kind: "dividend", Before: days[2], Factor: 0.9972, Days: 2}},
		},
		{
			"one factor of no kind", bars(50, 100, 70), bars(53.5, 107, 70),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Factor: 1.07, Days: 2}},
		},
		{
			"a correction", bars(10, 20, 30, 40), bars(10, 21, 30, 40),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Days: 1}},
		},
		{
			"a split, then a correction", bars(10, 20, 30, 40, 50), bars(5, 10, 30, 41, 50),
			[]PriceAdjustment{{Kind: "split", Before: days[2], Factor: 0.5, P: 2, Q: 1, Days: 2}, {Kind: "revision", Before: days[4], Days: 1}},
		},
		{
			"a split that a correction breaks", bars(10, 20, 30, 40), bars(5, 12, 15, 40),
			[]PriceAdjustment{{Kind: "revision", Before: days[3], Days: 3}},
		},
		{
			"factors 2e-5 apart", bars(10, 20, 30), bars(5, 10.0002, 30),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Days: 2}},
		},
		{
			"days without a close in both are not compared", bars(nan, 20, 30, 40), bars(7, gone, 15, 40),
			[]PriceAdjustment{{Kind: "split", Before: days[3], Factor: 0.5, P: 2, Q: 1, Days: 1}},
		},
		{
			"an old close of 0", bars(0, 20, 30), bars(5, 10, 30),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Days: 2}},
		},
		{
			"two dividends' adjustments", bars(100, 100, 100, 100, 100), bars(97.02, 97.02, 99, 100, 100),
			[]PriceAdjustment{{Kind: "revision", Before: days[3], Days: 3, Stacked: true}},
		},
		{
			"three dividends' adjustments", bars(100, 100, 100, 100, 100), bars(96.5349, 98.505, 99.5, 100, 100),
			[]PriceAdjustment{{Kind: "revision", Before: days[3], Days: 3, Stacked: true}},
		},
		{
			"two dividends' adjustments of every day", bars(100, 100, 100, 100, 100), bars(97.02, 97.02, 99, 99, 99),
			[]PriceAdjustment{{Kind: "revision", Before: "", Days: 5, Stacked: true}},
		},
		{
			"a correction of the first common day alone", bars(100, 100, 100, 100), bars(99, 100, 100, 100),
			[]PriceAdjustment{{Kind: "dividend", Before: days[1], Factor: 0.99, Days: 1}},
		},
		{
			"two runs, the earlier over the later above 1", bars(100, 100, 100, 100), bars(99, 98, 100, 100),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Days: 2}},
		},
		{
			"two runs, the earlier over the later below 0.9", bars(100, 100, 100, 100), bars(85, 99, 100, 100),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Days: 2}},
		},
		{
			"two runs, the later above 1", bars(100, 100, 100, 100), bars(98, 101, 100, 100),
			[]PriceAdjustment{{Kind: "revision", Before: days[2], Days: 2}},
		},
		{
			"changed days after an unchanged one", bars(100, 100, 100, 100, 100), bars(98.01, 99, 100, 99, 100),
			[]PriceAdjustment{{Kind: "revision", Before: days[4], Days: 3}},
		},
	} {
		backward := slices.Clone(c.young)
		slices.Reverse(backward)
		for _, young := range [][]PriceBar{c.young, backward} {
			got := CompareCloses(c.old, young)
			ok := len(got) == len(c.want)
			for i := 0; ok && i < len(got); i++ {
				g, w := got[i], c.want[i]
				ok = g.Kind == w.Kind && g.Before == w.Before && g.P == w.P && g.Q == w.Q && g.Days == w.Days && g.Stacked == w.Stacked &&
					(w.Factor == 0 && g.Factor == 0 || math.Abs(g.Factor/w.Factor-1) < 1e-6)
			}
			if !ok {
				t.Errorf("%s: %+v\nwant %+v", c.name, got, c.want)
			}
		}
	}
	// One run, which CompareCloses gives as an adjustment of one factor, is
	// not Stacked.
	if stacked([]commonDay{{factor: 0.98, changed: true}, {factor: 0.98, changed: true, at: 1}}) {
		t.Error("one run of 0.98 is Stacked")
	}
}

// The prices view gives each symbol one basis (Appendix A of the design):
// a refetch that changes nothing writes no candle; after a 2-for-1 split
// of S00, every close of S00 before the split is halved in the view, which
// takes the read with the split as S00's basis and names it the first to
// serve the halved figures, and the split day's close is as the first read
// served it; a day that S01's latest read left out is gone from the view;
// S02, read twice alike, takes its second read as its basis, whatever a
// read answered before that one but recorded after, a refused read or an
// empty answer hold. With -history.volume it holds 30 symbols of every
// weekday from 2000-01-03 to 2026-11-27, 210,600 candles, as Appendix A
// does, and logs how long the reads and the view took.
func TestPricesViewOneBasis(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	ny := nytime.NewYork()
	symbols, from, to := 3, time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC), time.Date(2026, time.November, 13, 0, 0, 0, 0, time.UTC)
	if *volume {
		symbols, from, to = 30, time.Date(2000, time.January, 3, 0, 0, 0, 0, time.UTC), time.Date(2026, time.November, 27, 0, 0, 0, 0, time.UTC)
	}
	var days []nytime.Date
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			days = append(days, nytime.Date(d.Format(time.DateOnly)))
		}
	}
	first, last := days[0], days[len(days)-1]
	after := func(n int) time.Time {
		return midnight(nextDay(last)).Add(time.Duration(n)*24*time.Hour + 10*time.Hour).In(ny)
	}
	r := rand.New(rand.NewPCG(1, 2))
	base := make([][]candle, symbols)
	names := make([]string, symbols)
	for i := range base {
		names[i] = fmt.Sprintf("S%02d", i)
		for _, d := range days {
			base[i] = append(base[i], candle{day: d, close: math.Round((10+r.Float64()*100)*100) / 100, volume: 1})
		}
	}
	read := func(i int, answered time.Time, cs []candle) PricesRecorded {
		return recordPrices(t, s, priceRead(t, names[i], first, last, answered, candlesJSON(names[i], cs...)))
	}

	start := time.Now()
	for i := range base {
		if rec := read(i, after(0), base[i]); rec.New != len(days) {
			t.Fatalf("the first read of %s: %+v", names[i], rec)
		}
	}
	t.Logf("the first reads of %d candles took %v", symbols*len(days), time.Since(start).Round(time.Millisecond))
	stored := storeInt(t, s, "SELECT count(*) FROM price_bar")
	second := make([]string, symbols)
	for i := range base {
		rec := read(i, after(1), base[i])
		if rec.Same != len(days) || rec.New+rec.Changed+rec.Absent > 0 {
			t.Errorf("an unchanged refetch of %s: %+v", names[i], rec)
		}
		second[i] = rec.Ref
	}
	if n := storeInt(t, s, "SELECT count(*) FROM price_bar"); n != stored || n != int64(symbols*len(days)) {
		t.Errorf("the store holds %d candles after the refetch and %d before, want %d", n, stored, symbols*len(days))
	}

	k := len(days) - 3 // S00 splits 2-for-1 on its third day from the end
	split := slices.Clone(base[0])
	for j := range split[:k] {
		split[j].close /= 2
	}
	rec := read(0, after(2), split)
	if rec.Changed != k || len(rec.Adjustments) != 1 || rec.Adjustments[0] != (PriceAdjustment{Kind: "split", Before: days[k], Factor: 0.5, P: 2, Q: 1, Days: k}) {
		t.Errorf("the split read of S00: %+v", rec)
	}
	splitRef := rec.Ref
	j := len(days) / 2 // S01's latest read leaves out a day in the middle
	if rec := read(1, after(2), slices.Delete(slices.Clone(base[1]), j, j+1)); rec.Absent != 1 || rec.Same != len(days)-1 {
		t.Errorf("the read of S01 without %s: %+v", days[j], rec)
	}
	// S02: a read answered between its first two but recorded after them,
	// with other closes; a refusal; and an empty answer.
	other := slices.Clone(base[2])
	for j := range other {
		other[j].close++
	}
	if rec := read(2, after(0).Add(time.Hour), other); rec.Changed != len(days) {
		t.Errorf("a late read of S02: %+v", rec)
	}
	refused := priceRead(t, names[2], first, last, after(3), candlesJSON(names[2]))
	refused.Answer, refused.Err = nil, &schwab.Error{Status: 400}
	recordPrices(t, s, refused)
	if rec := read(2, after(4), nil); rec.Absent != len(days) {
		t.Errorf("an empty answer of S02: %+v", rec)
	}

	start = time.Now()
	rows := storeRows(t, s, "SELECT symbol, day, close, basis_read, basis_at, first_served_by FROM prices ORDER BY symbol, day")
	t.Logf("the whole view, %d rows, took %v", len(rows), time.Since(start).Round(time.Millisecond))
	if len(rows) != symbols*len(days)-1 {
		t.Errorf("the view holds %d rows, want %d", len(rows), symbols*len(days)-1)
	}
	firstRef := func(i int) string { return fmt.Sprintf("P%d", i+1) }
	bases := map[string]map[string]bool{}
	for _, row := range rows {
		if bases[row[0]] == nil {
			bases[row[0]] = map[string]bool{}
		}
		bases[row[0]][row[3]+" "+row[4]] = true
	}
	for i, name := range names {
		want := second[i] + " " + instant(after(1))
		switch i {
		case 0:
			want = splitRef + " " + instant(after(2))
		case 1:
			want = fmt.Sprintf("P%d", 2*symbols+2) + " " + instant(after(2))
		}
		if len(bases[name]) != 1 || !bases[name][want] {
			t.Errorf("%s's bases are %v, want %s", name, bases[name], want)
		}
	}
	at := func(i, j int) []string {
		for _, row := range rows {
			if row[0] == names[i] && row[1] == string(days[j]) {
				return row
			}
		}
		return nil
	}
	text := func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
	if got, want := fmt.Sprint(at(0, k-1)), fmt.Sprint([]any{"S00", days[k-1], text(base[0][k-1].close / 2), splitRef, instant(after(2)), splitRef}); got != want {
		t.Errorf("S00 before its split: %s, want %s", got, want)
	}
	if got, want := fmt.Sprint(at(0, k)), fmt.Sprint([]any{"S00", days[k], text(base[0][k].close), splitRef, instant(after(2)), firstRef(0)}); got != want {
		t.Errorf("S00 on its split's day: %s, want %s", got, want)
	}
	if got := at(1, j); got != nil {
		t.Errorf("S01's day left out is in the view: %v", got)
	}
	if got, want := fmt.Sprint(at(2, 0)), fmt.Sprint([]any{"S02", days[0], text(base[2][0].close), second[2], instant(after(1)), firstRef(2)}); got != want {
		t.Errorf("S02's first day: %s, want %s", got, want)
	}
}

// inOrder fails the test unless got is want, line for line.
func inOrder(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// PriceWants reads, as of one read, what the store's positions and rows
// name: each ticker that a position of any snapshot, a counted row's
// security leg or that of a file row waiting for you names, with the
// latest of the accounts' latest snapshots that holds it, its latest row
// and split, and each account's counted shares of it, a row of a quantity
// off the grid among them; how many options, options on futures and
// securities known only by their CUSIP they name; the store's earliest
// needed day; and each symbol's basis, latest and earliest-starting reads,
// by when Schwab answered them, so that a read answered earlier and
// recorded later is neither. From those it asks and leaves each symbol as
// wantPrices says, and it refuses a symbol that is no ticker and a first
// day before the NYSE's calendar.
func TestPriceWants(t *testing.T) {
	t.Parallel()
	s := openStoreAt(t, readerCopy(t))
	// ...398's History of July 2026, inside its API rows' days, holds a buy
	// that no API row is, which waits for you; that of September and
	// October, after them, a buy of a quantity off the grid and a split.
	importFiles(t, s, ImportOptions{Account: options, Completeness: "complete"},
		exportName("20260801-090000", "json"), historyJSON("07/01/2026", "07/31/2026", nil,
			csvRow{"07/20/2026", "Buy", "SPYG", "SPDR PORTFOLIO S&P 500 GROWTH ETF", "2", "$80.00", "", "-$160.00"}),
		exportName("20261101-090000", "json"), historyJSON("09/01/2026", "10/31/2026", nil,
			csvRow{"10/05/2026", "Stock Split", "META", "META PLATFORMS INC", "1", "", "", ""},
			csvRow{"09/15/2026", "Buy", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "1.2345678", "$300.00", "", "-$370.37"}))
	ny := nytime.NewYork()
	at := func(day, hour int) time.Time { return time.Date(2026, time.November, day, hour, 0, 0, 0, ny) }
	const first, last = nytime.Date("2023-06-02"), nytime.Date("2026-11-06")
	refused := func(symbol string, status int) PriceHistoryRead {
		r := priceRead(t, symbol, first, last, at(9, 18), candlesJSON(symbol))
		r.Answer, r.Err = nil, &schwab.Error{Status: status}
		return r
	}
	for _, r := range []PriceHistoryRead{
		priceRead(t, "META", first, last, at(9, 18), candlesJSON("META", candle{day: last, close: 600})),
		priceRead(t, "AAPL", "2020-01-02", last, at(9, 12), candlesJSON("AAPL", candle{day: "2026-11-05", close: 230}, candle{day: last, close: 231})),
		priceRead(t, "AAPL", first, "2026-11-05", at(8, 12), candlesJSON("AAPL", candle{day: "2026-11-05", close: 230})),
		refused("SWVXX", 400),
		priceRead(t, "BND", first, last, at(9, 18), candlesJSON("BND")),
		refused("XYZ", 503),
		refused("VBR", 429),
		priceRead(t, "SPY", first, last, at(9, 18), candlesJSON("SPY", candle{day: last, close: 680})),
	} {
		recordPrices(t, s, r)
	}

	var f priceFacts
	if err := s.withRead(t.Context(), func(r *rtx) error {
		var err error
		f, err = readPriceFacts(r)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if f.needed != "2023-06-12" {
		t.Errorf("the earliest needed day is %q, want ...135's first counted row's and API day, 2023-06-12", f.needed)
	}
	var got []string
	for _, id := range slices.Sorted(maps.Keys(f.held)) {
		h := f.held[id]
		got = append(got, fmt.Sprintf("%s %q %q %q %v %v", id, h.snapshot, h.lastRow, h.lastEvent, h.net, h.inexact))
	}
	inOrder(t, "the tickers named", got, []string{
		`AAPL "S1" "2025-06-02" "" map[1:3000000] map[]`,
		`BND "" "2024-04-04" "" map[1:37800] map[]`,
		`META "" "2026-10-05" "2026-10-05" map[2:0] map[]`,
		`SPYG "" "2026-07-20" "" map[] map[]`,
		`SWVXX "S1" "" "" map[] map[]`,
		`VBR "" "2024-03-15" "" map[1:-451300] map[]`,
		`VTI "S1" "2026-09-15" "" map[2:0] map[2:true]`,
		`XYZ "" "2025-03-03" "" map[2:10000000 3:2000000] map[]`,
	})
	if got, want := fmt.Sprint(f.unpriced), "map[2:map[XYZ250221P00040000:true XYZ260918C00050000:true] 4:map[/ESH25_P5050:XCME:true] "+
		"6:map[00507V109:true]]"; got != want {
		t.Errorf("the instruments not priced are %s, want %s", got, want)
	}
	got = nil
	for _, symbol := range slices.Sorted(maps.Keys(f.reads)) {
		rs := f.reads[symbol]
		ref := func(r *priceReadRow) string {
			if r == nil {
				return "-"
			}
			return r.ref
		}
		got = append(got, fmt.Sprintf("%s %s %s %q", symbol, ref(rs.basis), ref(rs.latest), rs.earliest))
	}
	inOrder(t, "the reads", got, []string{
		`AAPL P2 P2 "2020-01-02"`, `BND - P5 ""`, `META P1 P1 "2023-06-02"`, `SPY P8 P8 "2023-06-02"`, `SWVXX - P4 ""`,
		`VBR - P7 ""`, `XYZ - P6 ""`,
	})

	wants := func(q PriceWantsQuery) []string {
		t.Helper()
		w, err := s.PriceWants(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range w.Asked {
			out = append(out, fmt.Sprintf("asked %s from %s, basis %q at %s: %s", x.Symbol, x.First, x.Basis, instant(x.BasisAt), x.Why))
		}
		for _, x := range w.NotAsked {
			out = append(out, fmt.Sprintf("not %s %q, basis %q: %s", x.Symbol, x.First, x.Basis, x.Why))
		}
		return append(out, fmt.Sprint(w.Unpriced))
	}
	inOrder(t, "what is asked", wants(PriceWantsQuery{}), []string{
		`asked AAPL from 2020-01-02, basis "P2" at 2026-11-09T17:00:00.000Z: held in S1, its account's latest snapshot`,
		`asked SPYG from 2023-06-02, basis "" at 0001-01-01T00:00:00.000Z: not read yet`,
		`asked VBR from 2023-06-02, basis "" at 0001-01-01T00:00:00.000Z: its last read, P7, was refused (HTTP 429)`,
		`asked VTI from 2023-06-02, basis "" at 0001-01-01T00:00:00.000Z: not read yet`,
		`asked XYZ from 2023-06-02, basis "" at 0001-01-01T00:00:00.000Z: its last read, P6, failed (HTTP 503)`,
		`not BND "", basis "": Schwab served no candles at P5; asked again when a new row or snapshot names it`,
		`not META "", basis "P1": not held since P1 (2026-11-06)`,
		`not SPY "", basis "P8": no row or position names it; -symbols asks for it`,
		`not SWVXX "", basis "": refused at P4 (HTTP 400); asked again when a new row or snapshot names it`,
		`[{option 2} {future_option 1} {cusip 1}]`,
	})
	got = wants(PriceWantsQuery{Symbols: []string{"SWVXX", "$SPX"}, From: "2020-01-01"})
	for _, want := range []string{
		`asked $SPX from 2020-01-01, basis "" at 0001-01-01T00:00:00.000Z: named by -symbols`,
		`asked SWVXX from 2020-01-01, basis "" at 0001-01-01T00:00:00.000Z: named by -symbols`,
		`asked META from 2020-01-01, basis "P1" at 2026-11-09T23:00:00.000Z: its window now starts on 2020-01-01, before P1's, which starts on 2023-06-02`,
		`asked AAPL from 2020-01-01, basis "P2" at 2026-11-09T17:00:00.000Z: its window now starts on 2020-01-01, before P2's, which starts on 2020-01-02`,
	} {
		if !slices.Contains(got, want) {
			t.Errorf("with -symbols and -from, no %q in:\n%s", want, strings.Join(got, "\n"))
		}
	}

	for _, q := range []PriceWantsQuery{{Symbols: []string{individual}}, {Symbols: []string{"XYZ   260619P00045000"}}, {From: "1999-12-31"}, {From: "2026-13-01"}} {
		if _, err := s.PriceWants(t.Context(), q); err == nil || strings.Contains(err.Error(), individual) {
			t.Errorf("PriceWants(%+v): %v, want it refused, its number masked", q, err)
		}
	}
}

// wantPrices starts every window 10 days before the store's earliest
// needed day, not before the NYSE's calendar, or on -from or a symbol's
// earliest read with candles when earlier, and asks a symbol that -symbols
// names, that no read has kept candles of, whose window starts before its
// basis read's, or that may be held after its basis read: in an account's
// latest snapshot, a split or a row dated after the read's last day less
// 10 days, or counted rows of it that do not net to 0 or have a quantity
// off the grid. A symbol whose latest read Schwab refused for it, or
// answered without candles, is asked again only on a snapshot taken, or a
// row dated, since that read; a 401, 403 or 429 is no such refusal. Every
// symbol not asked says why, and the instruments not priced are counted in
// the order of their kinds.
func TestWantPrices(t *testing.T) {
	t.Parallel()
	const answered = "2026-11-09T23:00:00.000Z" // 18:00 in New York on the read's last day
	basis := &priceReadRow{ref: "P1", first: "2026-01-02", last: "2026-11-09", answeredAt: answered, outcome: "answered", candles: 200}
	latest := func(outcome string, status int64, candles int) *symbolReads {
		r := &priceReadRow{ref: "P2", first: "2026-01-02", last: "2026-11-09", answeredAt: answered, outcome: outcome, status: status, candles: candles}
		if candles > 0 {
			return &symbolReads{basis: r, latest: r, earliest: r.first}
		}
		return &symbolReads{latest: r}
	}
	held := func(snapshotAt string, lastRow, lastEvent nytime.Date, net map[int64]int64, inexact ...int64) *heldTicker {
		h := &heldTicker{snapshotAt: snapshotAt, lastRow: lastRow, lastEvent: lastEvent, net: map[int64]int64{}, inexact: map[int64]bool{}}
		if snapshotAt != "" {
			h.snapshot = "S5"
		}
		maps.Copy(h.net, net)
		for _, a := range inexact {
			h.net[a] += 0
			h.inexact[a] = true
		}
		return h
	}
	withBasis := &symbolReads{basis: basis, latest: basis, earliest: basis.first}
	later, earlier := "2026-11-10T02:00:00.000Z", "2026-11-07T02:00:00.000Z"
	for _, tc := range []struct {
		name   string
		needed nytime.Date
		from   nytime.Date
		named  bool
		h      *heldTicker
		rs     *symbolReads
		want   string
	}{
		{"never read", "2026-01-12", "", false, held("", "2026-05-01", "", map[int64]int64{1: 1}), nil, "asked from 2026-01-02: not read yet"},
		{"before the calendar", "2000-01-05", "", false, held("", "2000-02-01", "", nil), nil, "asked from 2000-01-01: not read yet"},
		{"-from earlier", "2026-01-12", "2025-03-03", false, held("", "", "", nil), nil, "asked from 2025-03-03: not read yet"},
		{"-from later", "2026-01-12", "2026-02-02", false, held("", "", "", nil), nil, "asked from 2026-01-02: not read yet"},
		{"named, though refused", "2026-01-12", "", true, held(later, "", "", nil), latest("refused", 400, 0), "asked from 2026-01-02: named by -symbols"},
		{"named only", "2026-01-12", "", true, nil, nil, "asked from 2026-01-02: named by -symbols"},
		{
			"named, with nothing to start from", "", "", true, nil, nil,
			"not: no day to start from: the store holds no coverage, snapshot or counted row; give -from",
		},
		{"read, and named by nothing", "2026-01-12", "", false, nil, withBasis, "not: no row or position names it; -symbols asks for it"},
		{
			"refused, and held since", "2026-01-12", "", false, held(later, "", "", map[int64]int64{1: 1}), latest("refused", 400, 0),
			"asked from 2026-01-02: refused at P2 (HTTP 400), and held in S5, its account's latest snapshot",
		},
		{
			"refused, and held only before", "2026-01-12", "", false, held(earlier, "2026-10-30", "", map[int64]int64{1: 1}),
			latest("refused", 400, 0), "not: refused at P2 (HTTP 400); asked again when a new row or snapshot names it",
		},
		{
			"refused, and a row since", "2026-01-12", "", false, held("", "2026-10-31", "", nil), latest("refused", 404, 0),
			"asked from 2026-01-02: refused at P2 (HTTP 404), and a row of 2026-10-31",
		},
		{
			"served nothing, and a split since", "2026-01-12", "", false, held("", "2026-11-03", "2026-11-03", nil), latest("answered", 0, 0),
			"asked from 2026-01-02: Schwab served no candles at P2, and a split or share event of 2026-11-03",
		},
		{
			"served nothing", "2026-01-12", "", false, held("", "2026-01-05", "", map[int64]int64{2: 3}), latest("answered", 0, 0),
			"not: Schwab served no candles at P2; asked again when a new row or snapshot names it",
		},
		{"rate limited", "2026-01-12", "", false, held("", "", "", nil), latest("refused", 429, 0), "asked from 2026-01-02: its last read, P2, was refused (HTTP 429)"},
		{"failed", "2026-01-12", "", false, held("", "", "", nil), latest("failed", 0, 0), "asked from 2026-01-02: its last read, P2, failed"},
		{"failed at Schwab", "2026-01-12", "", false, held("", "", "", nil), latest("failed", 502, 0), "asked from 2026-01-02: its last read, P2, failed (HTTP 502)"},
		{
			"turned away by the network after a basis", "2026-01-12", "", false, held(earlier, "", "", nil),
			&symbolReads{basis: basis, latest: latest("refused", 403, 0).latest, earliest: basis.first},
			"asked from 2026-01-02: held in S5, its account's latest snapshot",
		},
		{
			"a window that starts earlier", "2026-01-12", "2025-12-01", false, held("", "", "", nil), withBasis,
			"asked from 2025-12-01: its window now starts on 2025-12-01, before P1's, which starts on 2026-01-02",
		},
		{
			"a window that never shrinks", "2026-06-12", "", false, held(earlier, "", "", nil), withBasis,
			"asked from 2026-01-02: held in S5, its account's latest snapshot",
		},
		{"a split since", "2026-01-12", "", false, held("", "2026-11-02", "2026-11-02", nil), withBasis, "asked from 2026-01-02: a split or share event of 2026-11-02"},
		{"a row since", "2026-01-12", "", false, held("", "2026-10-31", "", nil), withBasis, "asked from 2026-01-02: a row of 2026-10-31"},
		{"a row just before", "2026-01-12", "", false, held("", "2026-10-30", "", map[int64]int64{1: 0}), withBasis, "not: not held since P1 (2026-11-09)"},
		{
			"rows that do not net", "2026-01-12", "", false, held("", "2026-03-02", "", map[int64]int64{1: 0, 2: 1_500_000}), withBasis,
			"asked from 2026-01-02: its counted rows in A2 net to 1.5 shares",
		},
		{
			"a quantity off the grid", "2026-01-12", "", false, held("", "2026-03-02", "", map[int64]int64{2: 1}, 1), withBasis,
			"asked from 2026-01-02: a counted row of it in A1 has a quantity that the store could not read exactly",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := priceFacts{needed: tc.needed, held: map[string]*heldTicker{}, reads: map[string]*symbolReads{}}
			if tc.h != nil {
				f.held["XYZ"] = tc.h
			}
			if tc.rs != nil {
				f.reads["XYZ"] = tc.rs
			}
			q := PriceWantsQuery{From: tc.from}
			if tc.named {
				q.Symbols = []string{"XYZ"}
			}
			w := wantPrices(f, q)
			var got []string
			for _, x := range w.Asked {
				got = append(got, fmt.Sprintf("asked from %s: %s", x.First, x.Why))
			}
			for _, x := range w.NotAsked {
				got = append(got, "not: "+x.Why)
			}
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	f := priceFacts{unpriced: map[instrumentKind]map[string]bool{
		kindUnknown: {"?": true}, kindBond: {"912810RZ3": true}, kindOption: {"XYZ260619P00045000": true, "XYZ260918C00050000": true},
	}}
	if got := fmt.Sprint(wantPrices(f, PriceWantsQuery{}).Unpriced); got != "[{option 2} {bond 1} {unknown 1}]" {
		t.Errorf("the instruments not priced: %s", got)
	}
}
