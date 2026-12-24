package valuation

import (
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// benchCloses are a benchmark's closes of the sessions from 2026-05-18 to
// 2026-06-23, each its own: 100 and then one more each session.
func benchCloses() map[nytime.Date]float64 {
	out := map[nytime.Date]float64{}
	for i, d := range slices.Sorted(maps.Keys(vtiCloses)) {
		out[d] = float64(100 + i)
	}
	return out
}

// benchRead returns a symbol's prices as the store reads one read of them,
// P3, that asked for 2026-05-18 to 2026-06-23 and that Schwab answered at
// answered, of closes.
func benchRead(t *testing.T, answered time.Time, closes map[nytime.Date]float64) *history.ValPrices {
	t.Helper()
	return readOf(t, "P3", "2026-05-18", "2026-06-23", answered, closes)
}

// benchOf returns the benchmark of symbol whose prices v holds, of the
// asset types types.
func benchOf(symbol string, v *history.ValPrices, types ...string) *Benchmark {
	return benchmarkOf(&history.ValBenchmark{Symbol: symbol, Prices: v, AssetTypes: types})
}

// sameWhy checks that got is want, nil for none.
func sameWhy(t *testing.T, what string, got, want *Reason) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: why %+v, want %+v", what, got, want)
	}
}

// A day's close is its last session's, from the basis read, as a held
// ticker's is: a Saturday, a Sunday or a holiday takes the session before
// it, never the one after; a session that the read left out, or served
// without a close above 0, has none, whatever close a session before it
// has; and a day outside the read's served days, before the calendar, or
// of a symbol that the store has no read of, has none, each saying why, at
// either end. A $ index is written in quotes in a command, and a ticker as
// it is.
func TestBenchmarkCloses(t *testing.T) {
	t.Parallel()
	closes := benchCloses()
	closes["2026-06-10"], closes["2026-06-11"] = 0, math.NaN()
	delete(closes, "2026-06-03")
	delete(closes, "2026-06-05")
	at := nyAt(t, "2026-06-24", 7, 0)
	b := benchOf("VTI", benchRead(t, at, closes))
	if b.Symbol() != "VTI" || b.Read() != "P3" {
		t.Errorf("the benchmark is %s, read %s; want VTI, P3", b.Symbol(), b.Read())
	}
	price := func(s nytime.Date) *Price {
		return &Price{Source: priceClose, Session: s, PerUnit: closes[s], From: "P3"}
	}
	for _, c := range []struct {
		from, to               nytime.Date
		fromSession, toSession nytime.Date
	}{
		{"2026-05-23", "2026-05-25", "2026-05-22", "2026-05-22"}, // a Saturday, and Memorial Day
		{"2026-06-19", "2026-06-21", "2026-06-18", "2026-06-18"}, // Juneteenth, and a Sunday
		{"2026-05-22", "2026-06-22", "2026-05-22", "2026-06-22"},
		{"2026-05-18", "2026-06-23", "2026-05-18", "2026-06-23"}, // the read's first and last
	} {
		sp := b.Over(c.from, c.to)
		want := BenchmarkSpan{
			Start: BenchmarkClose{Day: c.from, Session: c.fromSession, Price: price(c.fromSession)},
			End:   BenchmarkClose{Day: c.to, Session: c.toSession, Price: price(c.toSession)},
		}
		if !reflect.DeepEqual(sp, want) {
			t.Errorf("over %s to %s:\n%+v\nwant\n%+v", c.from, c.to, sp, want)
		}
	}

	window := &Reason{
		Code: "no_price_read", IDs: []string{"VTI"}, Refs: []string{"P3"},
		Text: "P3, the latest read of VTI's daily prices that served candles, asked for 2026-05-18 to 2026-06-23 and was answered at " +
			"2026-06-24 07:00 EDT, so that it holds no close of a session outside those days or after then: schwabtx prices -symbols VTI, " +
			"with -from DAY for a day before 2026-05-18",
	}
	noCandle := func(s nytime.Date) *Reason {
		return &Reason{
			Code: "no_candle", IDs: []string{"VTI"}, Refs: []string{"P3"},
			Text: "P3 asked for VTI's session of " + string(s) + " and served no candle of it, as of a halt, and no other session's close stands for it",
		}
	}
	noClose := func(s nytime.Date) *Reason {
		return &Reason{
			Code: "no_candle", IDs: []string{"VTI"}, Refs: []string{"P3"},
			Text: "P3 served a candle of VTI's session of " + string(s) + " without a close above 0, and no other session's close stands for it",
		}
	}
	before := &Reason{Code: "before_calendar", Text: "no session's closes price a day before the NYSE calendar's first session, on 2000-01-03"}
	for _, c := range []struct {
		day, session nytime.Date
		want         *Reason
	}{
		{"2026-05-15", "2026-05-15", window},
		{"2026-05-17", "2026-05-15", window},
		{"2026-06-24", "2026-06-24", window}, // not closed when Schwab answered
		{"2026-06-03", "2026-06-03", noCandle("2026-06-03")},
		{"2026-06-06", "2026-06-05", noCandle("2026-06-05")}, // a Saturday after a session left out
		{"2026-06-10", "2026-06-10", noClose("2026-06-10")},
		{"2026-06-11", "2026-06-11", noClose("2026-06-11")},
		{"1999-12-31", "", before},
	} {
		good := nytime.Date("2026-06-01")
		start, end := b.Over(c.day, good), b.Over(good, c.day)
		if start.Start.Session != c.session || start.Start.Price != nil || end.End.Session != c.session || end.End.Price != nil {
			t.Errorf("%s: sessions %q and %q, prices %v and %v; want %q and no price", c.day, start.Start.Session, end.End.Session,
				start.Start.Price, end.End.Price, c.session)
		}
		sameWhy(t, string(c.day)+" at the start", start.Start.None, c.want)
		sameWhy(t, string(c.day)+" at the start, the span's", start.Why, c.want)
		sameWhy(t, string(c.day)+" at the end", end.End.None, c.want)
		sameWhy(t, string(c.day)+" at the end, the span's", end.Why, c.want)
	}
	if sp := b.Over("2026-06-03", "2026-06-15"); !reflect.DeepEqual(sp.Why, noCandle("2026-06-03")) {
		t.Errorf("a span whose start and end have none: why %+v, want the start's", sp.Why)
	}

	// A provisional close is taken, with its note, at either end.
	late := benchOf("VTI", benchRead(t, nyAt(t, "2026-06-23", 17, 0), benchCloses()))
	note := []Reason{{
		Code: "close_provisional", IDs: []string{"VTI"}, Refs: []string{"P3"},
		Text: "VTI's close of 2026-06-23, as P3 served it, may yet change: P3 was answered before Schwab settled the candle, " +
			"which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again",
	}}
	if sp := late.Over("2026-06-22", "2026-06-23"); sp.Why != nil || sp.End.Price == nil || !reflect.DeepEqual(sp.End.Notes, note) || sp.Start.Notes != nil {
		t.Errorf("a provisional end: %+v, want its close and note", sp)
	}
	if sp := late.Over("2026-06-23", "2026-06-23"); sp.Why != nil || !reflect.DeepEqual(sp.Start.Notes, note) {
		t.Errorf("a provisional start: %+v, want its close and note", sp)
	}

	// The store has no read of a symbol that served candles.
	refused := history.ValPriceRead{Ref: "P1", First: "2026-05-18", Last: "2026-06-23", Outcome: "refused", HTTPStatus: 500}
	for _, c := range []struct {
		symbol string
		v      *history.ValPrices
		want   Reason
	}{
		{"SPY", nil, Reason{
			Code: "no_price_read", IDs: []string{"SPY"},
			Text: "the store holds no read of SPY's daily prices that served candles: schwabtx prices -symbols SPY",
		}},
		{"VTI", &history.ValPrices{Reads: []history.ValPriceRead{refused}}, Reason{
			Code: "no_price_read", IDs: []string{"VTI"}, Refs: []string{"P1"},
			Text: "the store holds no read of VTI's daily prices that served candles: schwabtx prices -symbols VTI; its latest read, P1, was refused (HTTP 500)",
		}},
		{"$SPX", &history.ValPrices{}, Reason{
			Code: "no_price_read", IDs: []string{"$SPX"},
			Text: "the store holds no read of $SPX's daily prices that served candles: schwabtx prices -symbols '$SPX'",
		}},
	} {
		x := benchOf(c.symbol, c.v)
		sp := x.Over("2026-06-01", "2026-06-05")
		sameWhy(t, c.symbol+"'s start", sp.Start.None, &c.want)
		sameWhy(t, c.symbol+"'s end", sp.End.None, &c.want)
		sameWhy(t, c.symbol+"'s span", sp.Why, &c.want)
		if x.Read() != "" || sp.Start.Session != "2026-06-01" {
			t.Errorf("%s, of no read: read %q, session %q", c.symbol, x.Read(), sp.Start.Session)
		}
		sameWhy(t, c.symbol+" before the calendar", x.Over("1999-12-31", "2026-06-01").Why, before)
	}

	// A $ index is quoted wherever a command names it.
	spx := benchOf("$SPX", benchRead(t, nyAt(t, "2026-06-23", 17, 0), benchCloses()))
	for _, why := range []*Reason{spx.Over("2026-05-15", "2026-06-01").Why, &spx.Over("2026-06-22", "2026-06-23").End.Notes[0]} {
		if why == nil || !strings.Contains(why.Text, "schwabtx prices -symbols '$SPX'") || strings.Contains(why.Text, "-symbols $SPX") {
			t.Errorf("$SPX's command is not quoted: %+v", why)
		}
	}
	if commandSymbol("VTI") != "VTI" || commandSymbol("$DJI") != "'$DJI'" {
		t.Errorf("commandSymbol writes VTI as %s and $DJI as %s", commandSymbol("VTI"), commandSymbol("$DJI"))
	}
}

// A symbol that the store knows as a mutual fund has no close on any day,
// though its read holds closes, whatever else its securities are; one
// that it knows as another kind, or as none, is priced by its closes.
func TestBenchmarkFund(t *testing.T) {
	t.Parallel()
	v := benchRead(t, nyAt(t, "2026-06-24", 7, 0), benchCloses())
	fund := &Reason{
		Code: "fund_unverified", IDs: []string{"SWPPX"},
		Text: "SWPPX is a mutual fund, as Schwab's asset type of it in the store says, whose daily closes the series takes only once its trades " +
			"and anchors' marks verify them, and a benchmark rests on no account's: name an ETF or a $ index",
	}
	b := benchOf("SWPPX", v, "EQUITY", "MUTUAL_FUND")
	for _, d := range []nytime.Date{"1999-12-31", "2026-05-15", "2026-05-23", "2026-06-01", "2026-06-23", "2026-06-24"} {
		sp := b.Over(d, "2026-06-23")
		sameWhy(t, "a fund's start "+string(d), sp.Start.None, fund)
		sameWhy(t, "a fund's end", sp.End.None, fund)
		sameWhy(t, "a fund's span", sp.Why, fund)
		if sp.Start.Price != nil || sp.End.Price != nil {
			t.Errorf("a fund over %s to 2026-06-23 has closes", d)
		}
	}
	for _, types := range [][]string{nil, {"COLLECTIVE_INVESTMENT"}, {"EQUITY"}} {
		if sp := benchOf("SWPPX", v, types...).Over("2026-06-01", "2026-06-23"); sp.Why != nil || sp.Start.Price == nil || sp.End.Price == nil {
			t.Errorf("a symbol of the asset types %v over 2026-06-01 to 2026-06-23: %+v, want its closes", types, sp)
		}
	}
}

// The close of a session is the basis read's, whatever closes an older
// read served of it.
func TestBenchmarkBasisBars(t *testing.T) {
	t.Parallel()
	v := benchRead(t, nyAt(t, "2026-06-24", 7, 0), benchCloses())
	i := slices.IndexFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == "2026-06-01" })
	older := history.PriceBar{Day: "2026-06-01", Close: 50}
	v.Revisions = []history.ValBarRevision{{PriceBar: older, Read: "P1"}, {PriceBar: v.Bars[i], Read: "P3"}}
	if p := benchOf("VTI", v).Over("2026-06-01", "2026-06-02").Start.Price; p == nil || p.PerUnit != v.Bars[i].Close || p.From != "P3" {
		t.Errorf("the close of 2026-06-01 is %+v, want P3's %v", p, v.Bars[i].Close)
	}
}

// For prices taken as a held ticker's and as a benchmark's, each session's
// close, notes and reason are the same.
func TestBenchmarkAgreesWithHeldCloses(t *testing.T) {
	t.Parallel()
	closes := benchCloses()
	closes["2026-06-10"], closes["2026-06-11"] = 0, math.NaN()
	delete(closes, "2026-06-03")
	refused := history.ValPriceRead{Ref: "P1", Outcome: "refused", HTTPStatus: 429}
	for what, v := range map[string]*history.ValPrices{
		"a read":    benchRead(t, nyAt(t, "2026-06-23", 17, 0), closes),
		"no read":   {Reads: []history.ValPriceRead{refused}},
		"no prices": nil,
	} {
		var sessions []nytime.Date
		for d := nytime.Date("2026-05-11"); d <= "2026-06-26"; d = mustDays(t, d, 1) {
			if s, ok := sessionOf(d); ok && !slices.Contains(sessions, s) {
				sessions = append(sessions, s)
			}
		}
		f := &facts{in: &history.ValuationInput{Prices: map[string]*history.ValPrices{"VTI": v}}}
		ip := &instrumentPrices{}
		f.closes(ip, "VTI", sessions)
		b := benchOf("VTI", v)
		for _, s := range sessions {
			got := b.Over(s, s).Start
			o, ok := ip.sessions[s]
			if !ok {
				o = ip.otherwise
			}
			var none *Reason
			if len(o.reasons) > 0 {
				none = &o.reasons[0]
			}
			if !reflect.DeepEqual(got.Price, o.price) || !reflect.DeepEqual(got.Notes, o.notes) || !reflect.DeepEqual(got.None, none) {
				t.Errorf("%s, %s: the benchmark's close is %+v, %+v, %+v; a held ticker's %+v, %+v, %+v", what, s,
					got.Price, got.Notes, got.None, o.price, o.notes, none)
			}
		}
	}
}

// A Stacked change, which a benchmark takes as evidence of open question
// Q8, is of no one factor, and leaves a held ticker's series as it is with
// no change between the reads.
func TestHeldIgnoresStacked(t *testing.T) {
	t.Parallel()
	p1 := servedRead(t, "P1", nyAt(t, "2026-06-10", 7, 0), vtiCloses, func(nytime.Date, float64) float64 { return 50 })
	p2 := servedRead(t, "P2", nyAt(t, "2026-06-11", 7, 0), vtiCloses, func(d nytime.Date, _ float64) float64 {
		switch {
		case d < "2026-06-01":
			return 50 * 0.99 * 0.98
		case d < exDate:
			return 50 * 0.98
		}
		return 50
	})
	stacked := revised(p1, p2)
	if len(stacked.Adjustments) != 1 || !stacked.Adjustments[0].Stacked {
		t.Fatalf("P2's change of P1's closes: %+v, want one Stacked", stacked.Adjustments)
	}
	plain := *stacked
	plain.Adjustments = nil
	series := func(v *history.ValPrices) *Series {
		in := basisInput(nil, nil, map[string]*history.ValPrices{"GHI": v},
			snapshotOf(t, "S1", 1, nyAt(t, "2026-06-03", 16, 5), 0, held{"GHI", 10_000_000, 49}),
			snapshotOf(t, "S2", 1, nyAt(t, "2026-06-10", 16, 5), 0, held{"GHI", 10_000_000, 50}))
		return valued(t, in, "2026-06-03", "2026-06-09", nyAt(t, "2026-06-24", 12, 0), nil)
	}
	s := series(stacked)
	sameDays(t, "a Stacked change", s, map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-09": "rebuilt forward S1"})
	if want := series(&plain); !reflect.DeepEqual(s, want) {
		t.Errorf("a Stacked change changes a held ticker's series:\n%+v\nwant\n%+v", s, want)
	}
}

// changedRead returns the prices of symbol whose basis read, P3, answered
// at 07:00 on 2026-06-24, serves benchCloses, and whose closes changed from
// P1, answered at 07:00 on 2026-06-05, which served them to 2026-06-04, to
// P2, answered at noon on 2026-06-10, as adjustments say: one of every
// close before 2026-06-08 takes effect between 2026-06-08 and 2026-06-10.
func changedRead(t *testing.T, adjustments ...history.PriceAdjustment) *history.ValPrices {
	t.Helper()
	v := benchRead(t, nyAt(t, "2026-06-24", 7, 0), benchCloses())
	p1 := history.ValPriceRead{Ref: "P1", First: "2026-05-18", Last: "2026-06-23", AnsweredAt: nyAt(t, "2026-06-05", 7, 0).UTC(), Outcome: "answered"}
	p2 := history.ValPriceRead{Ref: "P2", First: "2026-05-18", Last: "2026-06-23", AnsweredAt: nyAt(t, "2026-06-10", 12, 0).UTC(), Outcome: "answered"}
	v.Reads = []history.ValPriceRead{p1, p2, v.Basis}
	for _, a := range adjustments {
		v.Adjustments = append(v.Adjustments, history.ValPriceAdjustment{Older: "P1", Newer: "P2", PriceAdjustment: a})
	}
	return v
}

// A change of a ticker's closes between reads that an adjustment for a
// dividend could be withholds every return of it over two sessions or
// more, before the change, across it and after it; one that raises them,
// a reverse split in the band among them, withholds only a return across
// the days that it took effect within, from 2026-06-08 to 2026-06-10, as
// its two closes are of sessions sa < sb with sa before 2026-06-10 and sb
// on or after 2026-06-08; and a split of 0.8 or less, or 1.25 or more, or
// a correction of some days, none. Of a $ index, every change of one
// factor withholds a return across it, and a Stacked change one that
// starts before its last day. No change withholds a return of one
// session.
func TestBenchmarkChanges(t *testing.T) {
	t.Parallel()
	before := history.PriceAdjustment{Before: "2026-06-08", Days: 15}
	dividend, revision, split, stacked := before, before, before, before
	dividend.Kind, dividend.Factor = "dividend", 0.99
	revision.Kind = "revision"
	split.Kind = "split"
	stacked.Kind, stacked.Stacked = "revision", true
	of := func(a history.PriceAdjustment, factor float64, p, q int) history.PriceAdjustment {
		a.Factor, a.P, a.Q = factor, p, q
		return a
	}
	spans := []struct {
		from, to nytime.Date
		what     string
	}{
		{"2026-05-18", "2026-06-05", "before"},
		{"2026-06-01", "2026-06-07", "before, to a Sunday"},
		{"2026-06-01", "2026-06-08", "across, to its first day"},
		{"2026-06-01", "2026-06-12", "across"},
		{"2026-06-08", "2026-06-09", "within"},
		{"2026-06-09", "2026-06-12", "across, from the day before its last"},
		{"2026-06-10", "2026-06-12", "after, from its last day"},
		{"2026-06-11", "2026-06-23", "after"},
		{"2026-06-09", "2026-06-09", "one session within"},
		{"2026-06-13", "2026-06-14", "a Saturday to a Sunday"},
		{"2026-05-23", "2026-05-25", "a Saturday to a holiday"},
	}
	// Which spans each rule withholds, by the order of spans.
	every := []bool{true, true, true, true, true, true, true, true, false, false, false}
	across := []bool{false, false, true, true, true, true, false, false, false, false, false}
	startsBefore := []bool{true, true, true, true, true, true, false, false, false, false, false}
	none := make([]bool, len(spans))
	for _, c := range []struct {
		what   string
		symbol string
		a      history.PriceAdjustment
		want   []bool
	}{
		{"a dividend", "VTI", dividend, every},
		{"a 50-for-49 split", "VTI", of(split, 0.98, 50, 49), every},
		{"a 6-for-5 split", "VTI", of(split, 5.0/6, 6, 5), every},
		{"a revision below 1", "VTI", of(revision, 0.97, 0, 0), every},
		{"a Stacked revision", "VTI", stacked, every},
		{"a revision above 1", "VTI", of(revision, 1.03, 0, 0), across},
		{"a 5-for-6 split", "VTI", of(split, 1.2, 5, 6), across},
		{"a 2-for-1 split", "VTI", of(split, 0.5, 2, 1), none},
		{"a 1-for-2 split", "VTI", of(split, 2, 1, 2), none},
		{"a 5-for-4 split", "VTI", of(split, 0.8, 5, 4), none},
		{"a correction", "VTI", revision, none},
		{"a dividend of an index", "$SPX", dividend, across},
		{"a 2-for-1 split of an index", "$SPX", of(split, 0.5, 2, 1), across},
		{"a revision below 1 of an index", "$SPX", of(revision, 0.97, 0, 0), across},
		{"a Stacked revision of an index", "$SPX", stacked, startsBefore},
		{"a correction of an index", "$SPX", revision, none},
	} {
		b := benchOf(c.symbol, changedRead(t, c.a))
		for i, sp := range spans {
			got := b.Over(sp.from, sp.to)
			if (got.Why != nil) != c.want[i] {
				t.Errorf("%s, a span %s it (%s to %s): why %+v, want one %v", c.what, sp.what, sp.from, sp.to, got.Why, c.want[i])
				continue
			}
			if got.Why != nil && (got.Why.Code != "adjustment_unknown" || !slices.Equal(got.Why.IDs, []string{c.symbol}) ||
				!slices.Equal(got.Why.Refs, []string{"P1", "P2"})) {
				t.Errorf("%s, a span %s it: why %+v, want adjustment_unknown of %s, P1 and P2", c.what, sp.what, got.Why, c.symbol)
			}
		}
	}
}

// Each change says what changed and what it leaves known, and a period
// that starts on the day that it names has a figure, though the newer read
// was answered on a day of no session.
func TestBenchmarkChangeTexts(t *testing.T) {
	t.Parallel()
	q8 := ", which Schwab is not known to make (open question Q8): if it is one, each read of VTI holds every dividend paid before Schwab " +
		"answered it, on days that the store does not know, so that no return from its closes is known to be a price return; none yet: open question Q8"
	across := ": a return across the days from 2026-06-08 to 2026-06-10, within which it took effect, is not known; a period that ends before " +
		"2026-06-08, or starts on or after 2026-06-10, has a figure"
	for _, c := range []struct {
		symbol string
		a      history.PriceAdjustment
		want   string
	}{
		{
			"VTI",
			history.PriceAdjustment{Kind: "dividend", Before: "2026-06-08", Factor: 0.99},
			"P2's closes of VTI before 2026-06-08 are P1's times 0.99, which is no split's ratio, as an adjustment for a dividend would be" + q8,
		},
		{
			"VTI",
			history.PriceAdjustment{Kind: "revision", Before: "2026-06-08", Stacked: true},
			"P2's closes of VTI before 2026-06-08 are P1's times more than one factor, each between 0.9 and 1, as successive adjustments for " +
				"dividends would make them" + q8,
		},
		{
			"VTI",
			history.PriceAdjustment{Kind: "revision", Stacked: true},
			"P2's closes of VTI on every day that both served are P1's times more than one factor, each between 0.9 and 1, as successive " +
				"adjustments for dividends would make them" + q8,
		},
		{
			"VTI",
			history.PriceAdjustment{Kind: "split", Before: "2026-06-08", Factor: 5.0 / 6, P: 6, Q: 5},
			"P2's closes of VTI before 2026-06-08 are P1's times 5/6, as of a 6-for-5 split, a ratio strictly between 0.8 and 1.25, which the " +
				"series takes for a split only with a row that credits it, and a benchmark has none, or as an adjustment for a dividend would be" + q8,
		},
		{
			"VTI",
			history.PriceAdjustment{Kind: "revision", Before: "2026-06-08", Factor: 1.03},
			"P2's closes of VTI before 2026-06-08 are P1's times 1.03, which is no split's ratio, and raises them, as no adjustment that Schwab " +
				"is known to make does (open question Q8)" + across,
		},
		{
			"VTI",
			history.PriceAdjustment{Kind: "split", Before: "2026-06-08", Factor: 1.2, P: 5, Q: 6},
			"P2's closes of VTI before 2026-06-08 are P1's times 6/5, as of a 5-for-6 split, a ratio strictly between 0.8 and 1.25, " +
				"which the series takes for a split only with a row that credits it, and a benchmark has none" + across,
		},
		{
			"$SPX",
			history.PriceAdjustment{Kind: "dividend", Before: "2026-06-08", Factor: 0.99},
			"P2's closes of $SPX before 2026-06-08 are P1's times 0.99, and $SPX is an index, which pays no dividends and never splits" + across,
		},
		{
			"$SPX",
			history.PriceAdjustment{Kind: "revision", Before: "2026-06-08", Stacked: true},
			"P2's closes of $SPX before 2026-06-08 are P1's times more than one factor, each between 0.9 and 1, and $SPX is an index, which " +
				"pays no dividends and never splits: a return over two sessions or more that starts before 2026-06-10 is not known; a period " +
				"that starts on or after 2026-06-10 has a figure",
		},
	} {
		got := benchOf(c.symbol, changedRead(t, c.a)).Over("2026-06-01", "2026-06-12").Why
		if got == nil || got.Text != c.want {
			t.Errorf("%s %+v:\n%+v\nwant\n%s", c.symbol, c.a, got, c.want)
		}
	}

	// P2 answered on Saturday 2026-06-13: a period that starts on it, or
	// on the Sunday, starts at Friday's close, before the change may have
	// taken effect, and one that starts on Monday 2026-06-15 has a figure.
	for _, c := range []struct {
		symbol string
		a      history.PriceAdjustment
		want   string
	}{
		{
			"VTI",
			history.PriceAdjustment{Kind: "revision", Before: "2026-06-08", Factor: 1.03},
			": a return across the days from 2026-06-08 to 2026-06-15, within which it took effect, is not known; a period that ends before " +
				"2026-06-08, or starts on or after 2026-06-15, has a figure",
		},
		{
			"$SPX",
			history.PriceAdjustment{Kind: "revision", Before: "2026-06-08", Stacked: true},
			": a return over two sessions or more that starts before 2026-06-15 is not known; a period that starts on or after 2026-06-15 " +
				"has a figure",
		},
	} {
		v := changedRead(t, c.a)
		v.Reads[1].AnsweredAt = nyAt(t, "2026-06-13", 10, 0).UTC()
		b := benchOf(c.symbol, v)
		for _, from := range []nytime.Date{"2026-06-12", "2026-06-13", "2026-06-14"} {
			if got := b.Over(from, "2026-06-23").Why; got == nil || !strings.HasSuffix(got.Text, c.want) {
				t.Errorf("%s, P2 answered on a Saturday, from %s:\n%+v\nwant one that ends\n%s", c.symbol, from, got, c.want)
			}
		}
		if got := b.Over("2026-06-15", "2026-06-23").Why; got != nil {
			t.Errorf("%s, P2 answered on a Saturday, from 2026-06-15: why %+v, want none", c.symbol, got)
		}
	}
}

// Of a span, the start's none comes first, then the end's, then the
// earliest evidence of Q8, by its first day, wherever a break lies, then
// the earliest break by its first day.
func TestBenchmarkOrder(t *testing.T) {
	t.Parallel()
	raise := history.ValPriceAdjustment{Older: "P1", Newer: "P2", PriceAdjustment: history.PriceAdjustment{
		Kind: "revision", Before: "2026-06-08", Factor: 1.03,
	}}
	later := history.ValPriceAdjustment{Older: "P2", Newer: "P3", PriceAdjustment: history.PriceAdjustment{
		Kind: "revision", Before: "2026-06-15", Factor: 1.04,
	}}
	dividend := later
	dividend.Kind, dividend.Factor = "dividend", 0.98
	early := dividend
	early.Older, early.Newer, early.Before = "P1", "P2", "2026-06-08"
	v := changedRead(t)
	closes := benchCloses()
	delete(closes, "2026-06-12")
	v.Bars = benchRead(t, nyAt(t, "2026-06-24", 7, 0), closes).Bars
	for _, c := range []struct {
		what     string
		changes  []history.ValPriceAdjustment
		from, to nytime.Date
		want     string
	}{
		{"two raises", []history.ValPriceAdjustment{later, raise}, "2026-06-01", "2026-06-22", "times 1.03"},
		{"a raise before evidence of Q8", []history.ValPriceAdjustment{raise, dividend}, "2026-06-01", "2026-06-11", "times 0.98"},
		{"two pieces of evidence", []history.ValPriceAdjustment{dividend, early}, "2026-06-15", "2026-06-22", "P2's closes of VTI before 2026-06-08"},
		{"two pieces of evidence in read order", []history.ValPriceAdjustment{early, dividend}, "2026-06-15", "2026-06-22", "P2's closes of VTI before 2026-06-08"},
		{"evidence and a start's none", []history.ValPriceAdjustment{dividend}, "2026-06-12", "2026-06-22", "served no candle"},
		{"evidence and an end's none", []history.ValPriceAdjustment{dividend}, "2026-06-01", "2026-06-12", "served no candle"},
		{"a start's none and an end's", nil, "2026-06-12", "2026-06-24", "2026-06-12"},
	} {
		v.Adjustments = c.changes
		got := benchOf("VTI", v).Over(c.from, c.to).Why
		if got == nil || !strings.Contains(got.Text, c.want) {
			t.Errorf("%s: why %+v, want the one that says %q", c.what, got, c.want)
		}
	}
}

// jumpRead returns the prices of a symbol whose basis read, P1, answered
// at answered, serves a close of before on each session before 2026-06-08
// and of jump from then on.
func jumpRead(t *testing.T, answered time.Time, before, jump float64) *history.ValPrices {
	t.Helper()
	return servedRead(t, "P1", answered, vtiCloses, func(d nytime.Date, _ float64) float64 {
		if d < "2026-06-08" {
			return before
		}
		return jump
	})
}

// A close of 0.8 or less, or 1.25 or more, times the one before it that
// the read served withholds a return across it while the read was answered
// before the close of the tenth session after it, 2026-06-23, as a split
// that Schwab had not yet applied would give; not of a $ index, which
// never splits. The ratio is of the closes as served, in decimal, and of
// the session before that the read served, though it left one out.
func TestBenchmarkJumps(t *testing.T) {
	t.Parallel()
	inLag, after := nyAt(t, "2026-06-23", 15, 30), nyAt(t, "2026-06-23", 16, 30)
	for _, c := range []struct {
		what         string
		symbol       string
		answered     time.Time
		before, jump float64
		flagged      bool
	}{
		{"0.8", "VTI", inLag, 100, 80, true},
		{"1.25", "VTI", inLag, 100, 125, true},
		{"0.5", "VTI", inLag, 100, 50, true},
		{"0.8001", "VTI", inLag, 100, 80.01, false},
		{"1.2499", "VTI", inLag, 100, 124.99, false},
		{"0.8, from 11.10 to 8.88", "VTI", inLag, 11.10, 8.88, true},
		{"1.25, from 8.88 to 11.10", "VTI", inLag, 8.88, 11.10, true},
		{"0.8 after the tenth session's close", "VTI", after, 100, 80, false},
		{"0.75 of an index", "$SPX", inLag, 100, 75, false},
	} {
		b := benchOf(c.symbol, jumpRead(t, c.answered, c.before, c.jump))
		for _, sp := range []struct {
			from, to nytime.Date
			across   bool
		}{
			{"2026-06-01", "2026-06-05", false},
			{"2026-06-01", "2026-06-07", false},
			{"2026-06-05", "2026-06-08", true},
			{"2026-06-06", "2026-06-08", true},
			{"2026-06-01", "2026-06-22", true},
			{"2026-06-08", "2026-06-22", false},
			{"2026-06-08", "2026-06-08", false},
		} {
			got := b.Over(sp.from, sp.to).Why
			if (got != nil) != (c.flagged && sp.across) {
				t.Errorf("a jump of %s, over %s to %s: why %+v, want one %v", c.what, sp.from, sp.to, got, c.flagged && sp.across)
			}
			if got != nil && (got.Code != "close_jump" || !slices.Equal(got.IDs, []string{c.symbol}) || !slices.Equal(got.Refs, []string{"P1"})) {
				t.Errorf("a jump of %s: why %+v, want close_jump of %s, P1", c.what, got, c.symbol)
			}
		}
	}
	want := "VTI's close of 2026-06-08, 80.00, is 0.8 times its close of 2026-06-05, 100.00, as P1 served them, a ratio of 0.8 or less, or 1.25 or more, as a " +
		"split's would be that Schwab had not yet applied to the closes before it: a split's shares may be credited up to five sessions after " +
		"it, and Schwab may apply it to past closes up to five sessions after the credit: schwabtx prices -symbols VTI, run after the close of " +
		"2026-06-23, reads them again"
	if got := benchOf("VTI", jumpRead(t, inLag, 100, 80)).Over("2026-06-05", "2026-06-08").Why; got == nil || got.Text != want {
		t.Errorf("a jump of 0.8:\n%+v\nwant\n%s", got, want)
	}
	// A jump before a jump: the earliest that the span crosses.
	v := jumpRead(t, inLag, 100, 80)
	for i := range v.Bars {
		if v.Bars[i].Day >= "2026-06-15" {
			v.Bars[i].Close = 40
		}
	}
	got := benchOf("VTI", v).Over("2026-06-01", "2026-06-22").Why
	if got == nil || !strings.Contains(got.Text, "close of 2026-06-08") {
		t.Errorf("two jumps: why %+v, want the earlier's", got)
	}
	if got := benchOf("VTI", v).Over("2026-06-09", "2026-06-22").Why; got == nil || !strings.Contains(got.Text, "close of 2026-06-15, 40.00") {
		t.Errorf("a span across the later jump: why %+v, want its", got)
	}
	// A jump after a session that the read left out.
	v = jumpRead(t, inLag, 100, 50)
	v.Bars = slices.DeleteFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == "2026-06-05" })
	if got := benchOf("VTI", v).Over("2026-06-04", "2026-06-08").Why; got == nil || got.Code != "close_jump" ||
		!strings.Contains(got.Text, "VTI's close of 2026-06-08, 50.00, is 0.5 times its close of 2026-06-04, 100.00") {
		t.Errorf("a jump after a session left out: why %+v, want close_jump from 2026-06-04", got)
	}
}

// What the jump misses: a 6-for-5 split that the basis read lacks, inside
// the lag, looks like an ordinary session, and a return across it is off
// by its ratio; a later read that holds it shows the change, which
// withholds every return of the symbol.
func TestBenchmarkSplitInTheBand(t *testing.T) {
	t.Parallel()
	closes := func(d nytime.Date, before float64) float64 {
		if d < "2026-06-08" {
			return before
		}
		return 100
	}
	p1 := servedRead(t, "P1", nyAt(t, "2026-06-10", 12, 0), vtiCloses, func(d nytime.Date, _ float64) float64 { return closes(d, 120) })
	sp := benchOf("VTI", p1).Over("2026-06-05", "2026-06-09")
	if sp.Why != nil || sp.Start.Price == nil || sp.End.Price == nil || sp.End.Price.PerUnit/sp.Start.Price.PerUnit != 100.0/120 {
		t.Errorf("a 6-for-5 split that the read lacks: %+v, want a figure off by its ratio", sp)
	}
	p2 := servedRead(t, "P2", nyAt(t, "2026-06-24", 7, 0), vtiCloses, func(d nytime.Date, _ float64) float64 { return closes(d, 100) })
	b := benchOf("VTI", revised(p1, p2))
	for _, s := range [][2]nytime.Date{{"2026-06-05", "2026-06-09"}, {"2026-05-18", "2026-06-01"}, {"2026-06-15", "2026-06-23"}} {
		if why := b.Over(s[0], s[1]).Why; why == nil || why.Code != "adjustment_unknown" || !strings.Contains(why.Text, "6-for-5 split") {
			t.Errorf("a later read that holds the split, over %s to %s: why %+v, want adjustment_unknown", s[0], s[1], why)
		}
	}
}

// The series holds the benchmark that its input names, and none when it
// names none, and is otherwise the same.
func TestSeriesBenchmark(t *testing.T) {
	t.Parallel()
	if benchmarkOf(nil) != nil {
		t.Error("benchmarkOf(nil) is not nil")
	}
	o := Options{From: "2026-11-02", Now: nyAt(t, "2026-11-11", 12, 0)}
	plain, err := ComputeContext(t.Context(), demoInput(t), o)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Benchmark != nil {
		t.Errorf("a series of no benchmark holds one: %+v", plain.Benchmark)
	}
	in := demoInput(t)
	in.Benchmark = &history.ValBenchmark{Symbol: "SPY", Prices: benchRead(t, nyAt(t, "2026-06-24", 7, 0), benchCloses())}
	s, err := ComputeContext(t.Context(), in, o)
	if err != nil {
		t.Fatal(err)
	}
	if s.Benchmark == nil || s.Benchmark.Symbol() != "SPY" || s.Benchmark.Read() != "P3" ||
		!reflect.DeepEqual(s.Benchmark.Over("2026-06-01", "2026-06-12"), benchmarkOf(in.Benchmark).Over("2026-06-01", "2026-06-12")) {
		t.Errorf("the series' benchmark is %+v, want SPY's of P3", s.Benchmark)
	}
	s.Benchmark = nil
	if !reflect.DeepEqual(s, plain) {
		t.Error("a benchmark changes the series")
	}
}
