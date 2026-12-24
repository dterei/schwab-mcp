package perf

import (
	"context"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// A fakeBenchmark is VTI's closes, as P4 served them, by day: a day's
// close is the one closes gives it, of a session of that day, with the
// notes that notes gives it, and a day of none has none, for the reason
// that nones gives, or else no_candle. A return over (from, to] has the
// reason of its start's none, else its end's, else that of the first day
// of breaks in (from, to]. It keeps the spans that it is asked for.
type fakeBenchmark struct {
	closes map[nytime.Date]float64
	notes  map[nytime.Date][]valuation.Reason
	nones  map[nytime.Date]valuation.Reason
	breaks map[nytime.Date]valuation.Reason
	asked  []returns.Span
}

func (b *fakeBenchmark) Symbol() string { return "VTI" }

func (b *fakeBenchmark) Read() string { return "P4" }

func (b *fakeBenchmark) Over(from, to nytime.Date) valuation.BenchmarkSpan {
	b.asked = append(b.asked, returns.Span{From: from, To: to})
	sp := valuation.BenchmarkSpan{Start: b.closeOn(from), End: b.closeOn(to)}
	switch {
	case sp.Start.None != nil:
		sp.Why = sp.Start.None
	case sp.End.None != nil:
		sp.Why = sp.End.None
	default:
		for _, d := range slices.Sorted(maps.Keys(b.breaks)) {
			if from < d && d <= to {
				sp.Why = new(b.breaks[d])
				break
			}
		}
	}
	return sp
}

func (b *fakeBenchmark) closeOn(d nytime.Date) valuation.BenchmarkClose {
	c := valuation.BenchmarkClose{Day: d, Session: d}
	x, ok := b.closes[d]
	r, none := b.nones[d]
	switch {
	case none:
		c.None = &r
	case !ok:
		c.None = new(reason("no_candle", fmt.Sprintf("P4 served no candle of VTI's session of %s", d)))
	default:
		c.Price, c.Notes = &valuation.Price{Source: "close", Session: d, PerUnit: x, From: "P4"}, b.notes[d]
	}
	return c
}

// reason returns a reason of VTI's closes of P4.
func reason(code, text string) valuation.Reason {
	return valuation.Reason{Code: code, IDs: []string{"VTI"}, Refs: []string{"P4"}, Text: text}
}

// provisional returns the note of VTI's close of d that P4 read before
// Schwab settled it.
func provisional(d nytime.Date) valuation.Reason {
	return reason("close_provisional", fmt.Sprintf("VTI's close of %s, as P4 served it, may yet change", d))
}

// benched returns the report over p of one account, A1, whose input, and
// the total's, is in, over in's days when p is nil, beside b, checking
// each row as check does and the period's benchmark as checkPeriod does,
// and that a benchmark is beside each row and the period exactly when b is
// not nil.
func benched(t *testing.T, in valuation.ReturnsInput, p *Period, b benchmark) Report {
	t.Helper()
	if p == nil {
		p = new(asked(in.From, in.To))
	}
	rep, err := of(context.Background(), &inputs{of: map[int64]valuation.ReturnsInput{1: in, 0: in}}, []account{{1, label}}, *p, b)
	if err != nil {
		t.Fatalf("of: %v", err)
	}
	for _, r := range append(slices.Clone(rep.Accounts), rep.Total) {
		check(t, r)
		if (b == nil) != (r.Benchmark == nil) {
			t.Errorf("%s: a benchmark asked %v, beside the row %+v", ref(r.AccountID), b != nil, r.Benchmark)
		}
	}
	checkPeriod(t, rep)
	if (b == nil) != (rep.Benchmark == nil) {
		t.Errorf("a benchmark asked %v, of the period %+v", b != nil, rep.Benchmark)
	}
	return rep
}

// benchText writes w as the tests compare it: its figure as Pct writes
// it, or the code and text of its none; and its rate a year, or its none.
func benchText(w BenchmarkReturn) string {
	if w.None != nil {
		return whyText(w.None)
	}
	s := pct(*w.Cumulative) + ", a year "
	if w.Annual != nil {
		return s + pct(*w.Annual)
	}
	return s + whyText(w.AnnualNone)
}

// checkBenchmark fails the test unless the benchmark beside r keeps the
// rules that every row's keeps: each figure nil exactly when the Why
// beside it is set; its rate a year none for the same reason as its
// figure, when that is none; the time-weighted return's own Why, in both,
// when that has none; a rate a year none for the span, under_a_year or
// held_nothing, exactly when the time-weighted return's is, for the same
// reason, when both have a figure; notes only beside a figure, each a
// close's; and texts that hold no run of 8 digits. A benchmark's texts are
// the valuation's, which may name schwabtx prices and a $ index.
func checkBenchmark(t *testing.T, r Result) {
	t.Helper()
	tw, b, id := r.TWR, r.Benchmark.Price, ref(r.AccountID)
	span := func(w *Why) bool { return w != nil && w.Code != TooLarge }
	switch {
	case (b.Cumulative == nil) != (b.None != nil), (b.Annual == nil) != (b.AnnualNone != nil):
		t.Errorf("%s: a benchmark figure and its none: %+v", id, b)
	case b.None != nil && *b.AnnualNone != *b.None:
		t.Errorf("%s: a benchmark figure with no number has a rate a year: %+v", id, b)
	case tw.None != nil && (b.None == nil || *b.None != *tw.None):
		t.Errorf("%s: beside a time-weighted return of %s, the benchmark has %s", id, whyText(tw.None), benchText(b))
	case tw.None == nil && b.None == nil && (span(tw.AnnualNone) || span(b.AnnualNone)) &&
		(tw.AnnualNone == nil || b.AnnualNone == nil || *tw.AnnualNone != *b.AnnualNone):
		t.Errorf("%s: a rate a year of the time-weighted return, %s, and of the benchmark, %s", id, twText(tw), benchText(b))
	case b.None != nil && len(r.Benchmark.Notes) > 0:
		t.Errorf("%s: notes of a benchmark figure with no number: %+v", id, r.Benchmark.Notes)
	}
	for _, w := range []*Why{b.None, b.AnnualNone} {
		if w != nil && digits8.MatchString(w.Text) {
			t.Errorf("%s: %s: %q holds a run of 8 digits or more", id, w.Code, w.Text)
		}
	}
	for _, n := range r.Benchmark.Notes {
		if n.Code != "close_provisional" || digits8.MatchString(n.Text) {
			t.Errorf("%s: a benchmark's note: %+v", id, n)
		}
	}
}

// checkPeriod fails the test unless the benchmark of rep's period, when
// there is one, keeps the rules that every period's keeps: each figure nil
// exactly when the Why beside it is set; its rate a year none for the same
// reason as its figure, when that is none; over a period of no days no
// closes, and the period's no_days, and over one of days both closes; a
// figure that is the close of the last day over that of the first, less
// 1, exactly; a rate a year never none for held_nothing; and texts that
// hold no run of 8 digits.
func checkPeriod(t *testing.T, rep Report) {
	t.Helper()
	b := rep.Benchmark
	if b == nil {
		return
	}
	p, w := rep.Period, b.Price
	none := p.From == p.To
	switch {
	case (w.Cumulative == nil) != (w.None != nil), (w.Annual == nil) != (w.AnnualNone != nil):
		t.Errorf("the period's benchmark figure and its none: %+v", w)
	case w.None != nil && *w.AnnualNone != *w.None:
		t.Errorf("the period's benchmark figure with no number has a rate a year: %+v", w)
	case (b.Start == nil) != none || (b.End == nil) != none, none && (w.None == nil || w.None.Code != NoDays):
		t.Errorf("the period's benchmark from %s to %s: closes %+v and %+v, %s", p.From, p.To, b.Start, b.End, benchText(w))
	case w.Cumulative != nil && (b.Start.Price == nil || b.End.Price == nil || *w.Cumulative != b.End.Price.PerUnit/b.Start.Price.PerUnit-1):
		t.Errorf("the period's benchmark figure %s, of closes %+v and %+v", benchText(w), b.Start, b.End)
	case w.AnnualNone != nil && w.AnnualNone.Code == HeldNothing:
		t.Errorf("the period's benchmark has held_nothing: %+v", w)
	}
	texts := []string{}
	for _, x := range []*Why{w.None, w.AnnualNone} {
		if x != nil {
			texts = append(texts, x.Text)
		}
	}
	for _, c := range []*valuation.BenchmarkClose{b.Start, b.End} {
		if c == nil {
			continue
		}
		if c.None != nil {
			texts = append(texts, c.None.Text)
		}
		for _, n := range c.Notes {
			texts = append(texts, n.Text)
		}
	}
	for _, text := range texts {
		if digits8.MatchString(text) {
			t.Errorf("the period's benchmark: %q holds a run of 8 digits or more", text)
		}
	}
}

// The period's benchmark figure is the close of its last day over that of
// its first, less 1, from the closes that the benchmark gives, with its
// symbol, its read and both closes, and the notes of each close on its own
// end; it is given though every row is refused, as it rests on no account;
// a rate a year is given over 365 days or more, a year being 365 days, so
// that 10% over 366 days is 9.971359% a year. It has none for the reason of
// its start's close, then of its end's, then of a break between them, each
// the valuation's, as it is given; too_large past 1e7; and, over a period
// of no days, the period's no_days, without a close asked for. Beside a row
// that held something on each of the period's days, the benchmark is the
// period's figure, bit for bit.
func TestPeriodBenchmark(t *testing.T) {
	t.Parallel()
	noRead := reason("no_price_read", "the store holds no read of VTI's daily prices that served candles: schwabtx prices -symbols VTI")
	halt := reason("no_candle", "P4 asked for VTI's session of 2026-11-10 and served no candle of it, as of a halt")
	jump := reason("close_jump", "VTI's close of 2026-11-03 is 0.5 times its close of 2026-11-02, as P4 served them: schwabtx prices "+
		"-symbols VTI, run after the close of 2026-11-17, reads them again")
	refused := inputOf([]returns.Value{v("2026-10-26", 1000), v("2026-11-10", 1100)}, nil)
	refused.Refused, refused.GainCents = []valuation.Refusal{{Code: "period_end_missing", Text: "refused", Fix: "none"}}, nil
	under := "a year under_a_year (over 15 days: a rate a year needs 365 days or more)"
	for _, tc := range []struct {
		name       string
		from, to   nytime.Date
		start, end float64 // the closes of from and to, 0 for none
		b          fakeBenchmark
		in         *valuation.ReturnsInput
		want       string
	}{
		{name: "a gain", from: "2026-10-26", to: "2026-11-10", start: 305.10, end: 313.00, want: "2.589315, " + under},
		{name: "a loss", from: "2026-10-26", to: "2026-11-10", start: 100, end: 90.5, want: "-9.5, " + under},
		{name: "every row refused", from: "2026-10-26", to: "2026-11-10", start: 100, end: 90.5, in: &refused, want: "-9.5, " + under},
		{
			name: "364 days", from: "2025-01-01", to: "2025-12-31", start: 100, end: 110,
			want: "10, a year under_a_year (over 364 days: a rate a year needs 365 days or more)",
		},
		{name: "365 days", from: "2025-01-01", to: "2026-01-01", start: 100, end: 110, want: "10, a year 10"},
		{name: "366 days", from: "2025-01-01", to: "2026-01-02", start: 100, end: 110, want: "10, a year 9.971359"},
		{
			name: "no close at the start", from: "2026-10-26", to: "2026-11-10", start: 305.10, end: 313.00,
			b: fakeBenchmark{nones: map[nytime.Date]valuation.Reason{"2026-10-26": noRead}}, want: whyText(&Why{noRead.Code, noRead.Text}),
		},
		{
			name: "no close at the end", from: "2026-10-26", to: "2026-11-10", start: 305.10, end: 313.00,
			b: fakeBenchmark{nones: map[nytime.Date]valuation.Reason{"2026-11-10": halt}}, want: whyText(&Why{halt.Code, halt.Text}),
		},
		{
			name: "no close at either end", from: "2026-10-26", to: "2026-11-10",
			b:    fakeBenchmark{nones: map[nytime.Date]valuation.Reason{"2026-10-26": noRead, "2026-11-10": halt}},
			want: whyText(&Why{noRead.Code, noRead.Text}),
		},
		{
			name: "a break between the closes", from: "2026-10-26", to: "2026-11-10", start: 305.10, end: 313.00,
			b: fakeBenchmark{breaks: map[nytime.Date]valuation.Reason{"2026-11-03": jump}}, want: whyText(&Why{jump.Code, jump.Text}),
		},
		{
			name: "no close at the end, and a break", from: "2026-10-26", to: "2026-11-10", start: 305.10,
			b:    fakeBenchmark{breaks: map[nytime.Date]valuation.Reason{"2026-11-03": jump}},
			want: "no_candle (P4 served no candle of VTI's session of 2026-11-10)",
		},
		{
			name: "past 1e7", from: "2026-10-26", to: "2026-11-10", start: 0.0001, end: 2000,
			want: "too_large (the figures are too large for a rate)",
		},
	} {
		b := tc.b
		b.closes = map[nytime.Date]float64{}
		if tc.start != 0 {
			b.closes[tc.from] = tc.start
		}
		if tc.end != 0 {
			b.closes[tc.to] = tc.end
		}
		in := inputOf([]returns.Value{v(tc.from, 1000), v(tc.to, 1100)}, nil)
		if tc.in != nil {
			in = *tc.in
		}
		rep := benched(t, in, nil, &b)
		got := rep.Benchmark
		if text := benchText(got.Price); text != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, text, tc.want)
		}
		if got.Symbol != "VTI" || got.Read != "P4" || got.Start.Day != tc.from || got.End.Day != tc.to {
			t.Errorf("%s: %s of %s, from %s to %s", tc.name, got.Symbol, got.Read, got.Start.Day, got.End.Day)
		}
		// Each row's span, and then the period's.
		span := returns.Span{From: tc.from, To: tc.to}
		want := []returns.Span{span, span, span}
		if tc.in != nil {
			want = want[2:]
		}
		if !slices.Equal(b.asked, want) {
			t.Errorf("%s: asked for %v, want %v", tc.name, b.asked, want)
		}
		if row := rep.Accounts[0].Benchmark.Price; tc.in == nil && got.Price.Cumulative != nil &&
			(row.Cumulative == nil || *row.Cumulative != *got.Price.Cumulative) {
			t.Errorf("%s: beside a row of every day, %s, against the period's %s", tc.name, benchText(row), benchText(got.Price))
		}
	}

	// The notes of each close are on its own end, and none of them on the
	// row's own days.
	b := &fakeBenchmark{
		closes: map[nytime.Date]float64{"2026-10-26": 305.10, "2026-11-10": 313.00},
		notes:  map[nytime.Date][]valuation.Reason{"2026-10-26": {provisional("2026-10-26")}, "2026-11-10": {provisional("2026-11-10")}},
	}
	rep := benched(t, inputOf([]returns.Value{v("2026-10-26", 1000), v("2026-11-10", 1100)}, nil), nil, b)
	if !reflect.DeepEqual(rep.Benchmark.Start.Notes, []valuation.Reason{provisional("2026-10-26")}) ||
		!reflect.DeepEqual(rep.Benchmark.End.Notes, []valuation.Reason{provisional("2026-11-10")}) {
		t.Errorf("notes: start %+v, end %+v", rep.Benchmark.Start.Notes, rep.Benchmark.End.Notes)
	}
	for _, r := range []Result{rep.Accounts[0], rep.Total} {
		if len(r.StartNotes)+len(r.EndNotes) > 0 {
			t.Errorf("notes: %s's own %+v and %+v", ref(r.AccountID), r.StartNotes, r.EndNotes)
		}
	}

	// Over a period of no days, the period's no_days, and no close.
	for _, tc := range noDaysCases() {
		b := &fakeBenchmark{closes: map[nytime.Date]float64{"2026-10-26": 305.10, "2026-11-10": 313.00}}
		rep := benched(t, tc.in, &tc.p, b)
		w, want := rep.Benchmark.Price, benchmarkNoDaysWhy(tc.p, []string{"A1"})
		if w.None == nil || *w.None != want || strings.Contains(want.Text, "flows") || len(b.asked) > 0 {
			t.Errorf("%s: %s, asked for %v, want %s", tc.name, benchText(w), b.asked, whyText(&want))
		}
	}
}

// The period's benchmark figure, the close of its last day over that of
// its first, less 1, is the time-weighted return that the engine chains
// day by day over one value a calendar day, the close of its last session,
// with no flows: of 50 series of closes of two decimals drawn at random,
// over 1 to 1,000 days, each is the same as Pct writes it, and within
// 1e-12 of it, relative to its growth, though it may differ in its last
// bits.
func TestBenchmarkOracle(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(2026, 12))
	round := func(x float64) float64 { return max(0.01, math.Round(x*100)/100) }
	for range 50 {
		n := 1 + rng.IntN(1000)
		day := time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, rng.IntN(3000))
		values := make([]returns.Value, 0, n+1)
		c := round(1 + 500*rng.Float64())
		for i := range n + 1 {
			if i > 0 && day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
				c = round(c * (1 + 0.02*rng.NormFloat64()))
			}
			values = append(values, v(nytime.Date(day.Format(time.DateOnly)), c))
			day = day.AddDate(0, 0, 1)
		}
		first, last := values[0], values[n]
		b := &fakeBenchmark{closes: map[nytime.Date]float64{first.Day: first.Amount, last.Day: last.Amount}}
		got := periodBenchmark(b, asked(first.Day, last.Day), Why{}).Price
		tw, err := returns.TimeWeighted(values, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Cumulative == nil || pct(*got.Cumulative) != pct(tw.Return) || math.Abs(*got.Cumulative-tw.Return) > 1e-12*(1+tw.Return) {
			t.Errorf("from %s over %d days: %s, against the engine's %v", first.Day, n, benchText(got), tw.Return)
		}
	}
}

// Beside a row, the benchmark is over the runs of days that the row's
// time-weighted return counts, each from the close of its first day to
// that of its last, and chained: from the day before a first deposit, to
// the day the account emptied, and with no growth on days it held
// nothing, whatever the closes, and the breaks, between its runs; its rate
// a year is by the row's rules over the row's days, under_a_year under 365
// of them, else held_nothing beside a row that held nothing on some of
// them; it is exact beside a row that is approximate; it has none for the
// first reason of a run, in order, which ends it; and its notes are those
// of the closes it rests on, each once, of no other close of the period,
// and apart from the row's own, as the period's are apart from the rows'.
func TestRowBenchmark(t *testing.T) {
	t.Parallel()
	halt := reason("no_candle", "P4 asked for VTI's session of 2025-05-22 and served no candle of it, as of a halt")
	later := reason("no_candle", "P4 asked for VTI's session of 2026-02-05 and served no candle of it, as of a halt")
	raise := reason("adjustment_unknown", "P5's closes of VTI before 2025-06-02 are P4's times 1.03")
	early := reason("no_price_read", "P4 asked for 2025-04-13 to 2026-02-05")
	inception := inputOf([]returns.Value{v("2026-03-01", 0), v("2026-03-05", 0), v("2026-03-06", 1000), v("2026-03-10", 1010)},
		[]returns.Flow{f("2026-03-06", 1000)})
	through := inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", 1100), v("2026-03-03", 0), v("2026-03-04", 0)},
		[]returns.Flow{f("2026-03-03", -1100)})
	// Up to to, of an account emptied on 2025-04-12 that held nothing until
	// a deposit on 2025-05-23: 40 of its days.
	idleTo := func(to nytime.Date) valuation.ReturnsInput {
		return inputOf([]returns.Value{
			v("2025-01-01", 1000), v("2025-04-11", 1100), v("2025-04-12", 0), v("2025-05-22", 0), v("2025-05-23", 500), v(to, 550),
		}, []returns.Flow{f("2025-04-12", -1100), f("2025-05-23", 500)})
	}
	idle := idleTo("2026-02-05")
	runs := map[nytime.Date]float64{"2025-01-01": 100, "2025-04-12": 110, "2025-05-22": 200, "2026-02-05": 210}
	idleRuns := []returns.Span{{From: "2025-01-01", To: "2025-04-12"}, {From: "2025-05-22", To: "2026-02-05"}}
	year := func(to nytime.Date) valuation.ReturnsInput {
		return inputOf([]returns.Value{v("2025-01-01", 1000), v(to, 1100)}, nil)
	}
	for _, tc := range []struct {
		name  string
		in    valuation.ReturnsInput
		b     *fakeBenchmark
		want  string
		asked []returns.Span
	}{
		{
			"an inception", inception, &fakeBenchmark{closes: map[nytime.Date]float64{"2026-03-01": 50, "2026-03-05": 100, "2026-03-10": 110}},
			"10, a year under_a_year (over 5 days: a rate a year needs 365 days or more)",
			[]returns.Span{{From: "2026-03-05", To: "2026-03-10"}},
		},
		{
			"a through", through, &fakeBenchmark{closes: map[nytime.Date]float64{"2026-03-01": 100, "2026-03-03": 95, "2026-03-04": 300}},
			"-5, a year under_a_year (over 2 days: a rate a year needs 365 days or more)",
			[]returns.Span{{From: "2026-03-01", To: "2026-03-03"}},
		},
		{
			"two runs", idle, &fakeBenchmark{closes: runs},
			"15.5, a year held_nothing (it held nothing on 40 of its 400 days, which a rate a year would count)", idleRuns,
		},
		{
			"two runs under a year", idleTo("2025-10-01"),
			&fakeBenchmark{closes: map[nytime.Date]float64{"2025-01-01": 100, "2025-04-12": 110, "2025-05-22": 200, "2025-10-01": 210}},
			"15.5, a year under_a_year (over 273 days: a rate a year needs 365 days or more)",
			[]returns.Span{{From: "2025-01-01", To: "2025-04-12"}, {From: "2025-05-22", To: "2025-10-01"}},
		},
		{
			"two runs, and a break between them", idle,
			&fakeBenchmark{closes: runs, breaks: map[nytime.Date]valuation.Reason{"2025-05-01": raise}},
			"15.5, a year held_nothing (it held nothing on 40 of its 400 days, which a rate a year would count)", idleRuns,
		},
		{
			"two runs, and a break in the second", idle,
			&fakeBenchmark{closes: runs, breaks: map[nytime.Date]valuation.Reason{"2025-06-02": raise}},
			whyText(&Why{raise.Code, raise.Text}), idleRuns,
		},
		{
			"two runs, the second of no close at its start", idle,
			&fakeBenchmark{closes: runs, nones: map[nytime.Date]valuation.Reason{"2025-05-22": halt}},
			whyText(&Why{halt.Code, halt.Text}), idleRuns,
		},
		{
			"two runs, each of no close at its end", idle,
			&fakeBenchmark{closes: runs, nones: map[nytime.Date]valuation.Reason{"2025-04-12": early, "2026-02-05": later}},
			whyText(&Why{early.Code, early.Text}), idleRuns[:1],
		},
		{
			"364 days", year("2025-12-31"), &fakeBenchmark{closes: map[nytime.Date]float64{"2025-01-01": 100, "2025-12-31": 110}},
			"10, a year under_a_year (over 364 days: a rate a year needs 365 days or more)",
			[]returns.Span{{From: "2025-01-01", To: "2025-12-31"}},
		},
		{
			"365 days", year("2026-01-01"), &fakeBenchmark{closes: map[nytime.Date]float64{"2025-01-01": 100, "2026-01-01": 110}},
			"10, a year 10",
			[]returns.Span{{From: "2025-01-01", To: "2026-01-01"}},
		},
		{
			"366 days", year("2026-01-02"), &fakeBenchmark{closes: map[nytime.Date]float64{"2025-01-01": 100, "2026-01-02": 110}},
			"10, a year 9.971359",
			[]returns.Span{{From: "2025-01-01", To: "2026-01-02"}},
		},
		{
			"an approximate row", inputOf([]returns.Value{v("2026-03-01", 901), v("2026-03-04", 1010)}, []returns.Flow{f("2026-03-02", 99)}),
			&fakeBenchmark{closes: map[nytime.Date]float64{"2026-03-01": 100, "2026-03-04": 101.5}},
			"1.5, a year under_a_year (over 3 days: a rate a year needs 365 days or more)",
			[]returns.Span{{From: "2026-03-01", To: "2026-03-04"}},
		},
		{
			"past 1e7", year("2025-12-31"), &fakeBenchmark{closes: map[nytime.Date]float64{"2025-01-01": 0.0001, "2025-12-31": 2000}},
			"too_large (the figures are too large for a rate)",
			[]returns.Span{{From: "2025-01-01", To: "2025-12-31"}},
		},
		{
			"a row of no time-weighted return",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", -50), v("2026-03-03", 100)}, nil),
			&fakeBenchmark{closes: map[nytime.Date]float64{"2026-03-01": 100, "2026-03-03": 110}},
			"lost_all (from the end of 2026-03-01 to the end of 2026-03-02 the portfolio lost more than all of its capital, so the " +
				"time-weighted return has no meaning)", nil,
		},
	} {
		rep := benched(t, tc.in, nil, tc.b)
		for _, r := range []Result{rep.Accounts[0], rep.Total} {
			if got := benchText(r.Benchmark.Price); got != tc.want {
				t.Errorf("%s: %s:\n got %s\nwant %s", tc.name, ref(r.AccountID), got, tc.want)
			}
		}
		// The account's runs, the total's, and the period.
		want := slices.Concat(tc.asked, tc.asked, []returns.Span{{From: tc.in.From, To: tc.in.To}})
		if !slices.Equal(tc.b.asked, want) {
			t.Errorf("%s: asked for %v, want %v", tc.name, tc.b.asked, want)
		}
		if tc.name == "an approximate row" && !rep.Accounts[0].TWR.Approximate() {
			t.Errorf("%s: %s", tc.name, twText(rep.Accounts[0].TWR))
		}
	}

	// The notes of the closes of each run, each once, and none of the row's
	// own, which keeps its own.
	aapl := valuation.Reason{Code: "close_provisional", IDs: []string{"AAPL"}, Refs: []string{"P2"}, Text: "AAPL's close may yet change"}
	in := idle
	in.Start.Notes, in.End.Notes = []valuation.Reason{aapl}, []valuation.Reason{aapl}
	shared := provisional("2025-04-12")
	b := &fakeBenchmark{closes: runs, notes: map[nytime.Date][]valuation.Reason{
		"2025-01-01": {provisional("2025-01-01")}, "2025-04-12": {shared}, "2025-05-22": {shared}, "2026-02-05": {provisional("2026-02-05")},
	}}
	rep := benched(t, in, nil, b)
	for _, r := range []Result{rep.Accounts[0], rep.Total} {
		if !reflect.DeepEqual(r.Benchmark.Notes, []valuation.Reason{provisional("2025-01-01"), shared, provisional("2026-02-05")}) ||
			!reflect.DeepEqual(r.StartNotes, []valuation.Reason{aapl}) || !reflect.DeepEqual(r.EndNotes, []valuation.Reason{aapl}) {
			t.Errorf("%s: the benchmark's notes %+v, the row's own %+v and %+v", ref(r.AccountID), r.Benchmark.Notes, r.StartNotes, r.EndNotes)
		}
	}
	// The period's notes are its own closes', none of the rows' own.
	if !reflect.DeepEqual(rep.Benchmark.Start.Notes, []valuation.Reason{provisional("2025-01-01")}) ||
		!reflect.DeepEqual(rep.Benchmark.End.Notes, []valuation.Reason{provisional("2026-02-05")}) {
		t.Errorf("the period's notes: start %+v, end %+v", rep.Benchmark.Start.Notes, rep.Benchmark.End.Notes)
	}
	// Beside a row whose runs end before the period's last day, or start
	// after its first, none of the notes of a period's close that it does
	// not rest on.
	for _, c := range []struct {
		name string
		in   valuation.ReturnsInput
		b    *fakeBenchmark
		want []valuation.Reason
	}{
		{"a through", through, &fakeBenchmark{
			closes: map[nytime.Date]float64{"2026-03-01": 100, "2026-03-03": 95, "2026-03-04": 300},
			notes:  map[nytime.Date][]valuation.Reason{"2026-03-03": {provisional("2026-03-03")}, "2026-03-04": {provisional("2026-03-04")}},
		}, []valuation.Reason{provisional("2026-03-03")}},
		{"an inception", inception, &fakeBenchmark{
			closes: map[nytime.Date]float64{"2026-03-01": 50, "2026-03-05": 100, "2026-03-10": 110},
			notes:  map[nytime.Date][]valuation.Reason{"2026-03-01": {provisional("2026-03-01")}},
		}, nil},
	} {
		rep := benched(t, c.in, nil, c.b)
		for _, r := range []Result{rep.Accounts[0], rep.Total} {
			if !reflect.DeepEqual(r.Benchmark.Notes, c.want) {
				t.Errorf("%s: %s: the benchmark's notes %+v, want %+v", c.name, ref(r.AccountID), r.Benchmark.Notes, c.want)
			}
		}
	}
	// A figure with none rests on no close, of a run's or past 1e7.
	b.nones = map[nytime.Date]valuation.Reason{"2026-02-05": later}
	past := &fakeBenchmark{
		closes: map[nytime.Date]float64{"2025-01-01": 0.0001, "2025-12-31": 2000},
		notes:  map[nytime.Date][]valuation.Reason{"2025-12-31": {provisional("2025-12-31")}},
	}
	for _, c := range []struct {
		in valuation.ReturnsInput
		b  *fakeBenchmark
	}{{in, b}, {year("2025-12-31"), past}} {
		if r := benched(t, c.in, nil, c.b).Accounts[0].Benchmark; r.Price.None == nil || len(r.Notes) > 0 {
			t.Errorf("a figure with none: %s, notes %+v", benchText(r.Price), r.Notes)
		}
	}
}

// Beside a row whose time-weighted return has no number, the benchmark
// has none for the row's own reason, in its figure and its rate a year,
// and asks for no close; beside one that has a number, it asks for the
// closes of exactly the runs of days that the engine counts, in order,
// and is the product of each of their days' close over the day before's,
// less 1: of every case of these tests, of an input refused, and of each
// period of no days.
func TestRowBenchmarkCarries(t *testing.T) {
	t.Parallel()
	// The closes of each day from 2020-12-01 to 2026-12-31, and each day's
	// place among them.
	b, closes, at := &fakeBenchmark{closes: map[nytime.Date]float64{}}, []float64{}, map[nytime.Date]int{}
	for day := time.Date(2020, 12, 1, 0, 0, 0, 0, time.UTC); day.Year() < 2027; day = day.AddDate(0, 0, 1) {
		d, i := nytime.Date(day.Format(time.DateOnly)), len(closes)
		closes = append(closes, math.Round((100+10*math.Sin(float64(i)/7)+0.01*float64(i))*100)/100)
		b.closes[d], at[d] = closes[i], i
	}
	refused := inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-10", 1100)}, nil)
	refused.Refused, refused.GainCents = []valuation.Refusal{{Code: "flows_unknown", Text: "refused", Fix: "none"}}, nil
	type input struct {
		in valuation.ReturnsInput
		p  Period
	}
	var ins []input
	for _, tc := range slices.Concat(causeCases(), annualCases(), rootCases(), gapCases(), []rowCase{{in: refused}}) {
		ins = append(ins, input{tc.in, asked(tc.in.From, tc.in.To)})
	}
	for _, tc := range noDaysCases() {
		ins = append(ins, input{tc.in, tc.p})
	}
	codes, chained, many := map[string]bool{}, 0, false
	for _, c := range ins {
		b.asked = nil
		rep := benched(t, c.in, &c.p, b)
		var want []returns.Span
		for _, r := range []Result{rep.Accounts[0], rep.Total} {
			if r.TWR.None != nil {
				codes[r.TWR.None.Code] = true
				continue
			}
			tw, err := returns.TimeWeighted(c.in.Values, c.in.Flows)
			if err != nil {
				t.Fatal(err)
			}
			want = append(want, tw.Counted...)
			growth := 1.0
			for _, s := range tw.Counted {
				for i := at[s.From] + 1; i <= at[s.To]; i++ {
					growth *= closes[i] / closes[i-1]
				}
			}
			if got := r.Benchmark.Price.Cumulative; got == nil || math.Abs(*got-(growth-1)) > 1e-12*growth {
				t.Errorf("from %s to %s, %s: %s, want %v over %v", c.p.From, c.p.To, ref(r.AccountID), benchText(r.Benchmark.Price), growth-1, tw.Counted)
			}
			chained++
			many = many || len(tw.Counted) > 1
		}
		if c.p.From != c.p.To {
			want = append(want, returns.Span{From: c.p.From, To: c.p.To})
		}
		if !slices.Equal(b.asked, want) {
			t.Errorf("from %s to %s: asked for %v, want %v", c.p.From, c.p.To, b.asked, want)
		}
	}
	for _, code := range []string{Refused, NoDays, TooLarge, returns.NoCapital, returns.LostAll, returns.NothingHeld, LargeGap} {
		if !codes[code] {
			t.Errorf("no row of %s", code)
		}
	}
	if chained < 40 || !many {
		t.Errorf("%d rows with a figure, of several runs: %v", chained, many)
	}
}

// realBenchmark returns the benchmark of symbol that a series holds, of
// v, its prices.
func realBenchmark(t *testing.T, symbol string, v *history.ValPrices) *valuation.Benchmark {
	t.Helper()
	s, err := valuation.ComputeContext(t.Context(), &history.ValuationInput{Benchmark: &history.ValBenchmark{Symbol: symbol, Prices: v}},
		valuation.Options{From: "2026-02-27", To: "2026-03-06", Now: nyAt(t, "2026-03-09", 12)})
	if err != nil {
		t.Fatal(err)
	}
	return s.Benchmark
}

// nyAt returns the hour of day in New York.
func nyAt(t *testing.T, day nytime.Date, hour int) time.Time {
	t.Helper()
	d, err := time.ParseInLocation(time.DateOnly, string(day), nytime.NewYork())
	if err != nil {
		t.Fatal(err)
	}
	return d.Add(time.Duration(hour) * time.Hour)
}

// Of reads the series' benchmark: when the series holds none, neither the
// report nor a row has one; when it holds one, its figures are worked out
// from the closes that the valuation gives of it, over the period and
// beside each row, with the valuation's notes and reasons as it gives
// them, of a ticker and of a $ index, which hold no run of 8 digits.
func TestOfBenchmark(t *testing.T) {
	t.Parallel()
	days := func(cents ...int64) []valuation.Day {
		var out []valuation.Day
		for i, c := range cents {
			out = append(out, valuation.Day{Day: after("2026-02-27", i), Mark: valuation.Exact, Cents: new(c), Covered: true})
		}
		return out
	}
	s := &valuation.Series{
		From: "2026-02-27", To: "2026-03-06",
		Accounts: []valuation.AccountSeries{
			{AccountID: 2, Label: "Schwab ...002", Days: days(100000, 100000, 100000, 100000, 101000, 102000, 103000, 104000)},
			{AccountID: 1, Label: label, Days: days(50000, 50000, 50000, 50000, 50000, 50000, 50000, 51000)},
		},
		Total: days(150000, 150000, 150000, 150000, 151000, 152000, 153000, 155000),
	}
	p := asked("2026-03-02", "2026-03-06")
	rep, err := Of(context.Background(), s, p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Benchmark != nil || rep.Accounts[0].Benchmark != nil || rep.Accounts[1].Benchmark != nil || rep.Total.Benchmark != nil {
		t.Errorf("a series of no benchmark: %+v", rep)
	}

	// SPY's read P1 of 2026-03-02 to 2026-03-06, answered at 17:00 on the
	// last of them, before Schwab settled its candle.
	read := history.ValPriceRead{
		Ref: "P1", First: "2026-03-02", Last: "2026-03-06", SentAt: nyAt(t, "2026-03-06", 17).UTC(), AnsweredAt: nyAt(t, "2026-03-06", 17).UTC(),
		Outcome: "answered", Candles: 5,
	}
	v := &history.ValPrices{Basis: read, Reads: []history.ValPriceRead{read}}
	for i, d := range []nytime.Date{"2026-03-02", "2026-03-03", "2026-03-04", "2026-03-05", "2026-03-06"} {
		c := 100 + float64(i)
		v.Bars = append(v.Bars, history.PriceBar{Day: d, Open: c, High: c, Low: c, Close: c, Volume: 1e6, Stamp: nyAt(t, d, 1).UnixMilli()})
	}
	s.Benchmark = realBenchmark(t, "SPY", v)
	rep, err = Of(context.Background(), s, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range append(slices.Clone(rep.Accounts), rep.Total) {
		check(t, r)
	}
	checkPeriod(t, rep)
	notes := s.Benchmark.Over("2026-03-06", "2026-03-06").End.Notes
	b := rep.Benchmark
	if b == nil || b.Symbol != "SPY" || b.Read != "P1" || benchText(b.Price) != "4, a year under_a_year (over 4 days: a rate a year needs 365 days or more)" ||
		len(b.Start.Notes) > 0 || len(notes) != 1 || !reflect.DeepEqual(b.End.Notes, notes) {
		t.Fatalf("SPY over the period: %+v, notes %+v", b, notes)
	}
	for _, r := range append(slices.Clone(rep.Accounts), rep.Total) {
		if got := benchText(r.Benchmark.Price); got != benchText(b.Price) || !reflect.DeepEqual(r.Benchmark.Notes, notes) {
			t.Errorf("SPY beside %s: %s, notes %+v", ref(r.AccountID), got, r.Benchmark.Notes)
		}
	}

	// From a Saturday, whose session's close is outside the read's days,
	// and of a $ index that the store has no read of, each figure has the
	// valuation's reason.
	for _, c := range []struct {
		b *valuation.Benchmark
		p Period
	}{{s.Benchmark, asked("2026-02-28", "2026-03-06")}, {realBenchmark(t, "$SPX", nil), p}} {
		s.Benchmark = c.b
		rep, err := Of(context.Background(), s, c.p)
		if err != nil {
			t.Fatal(err)
		}
		checkPeriod(t, rep)
		why := c.b.Over(c.p.From, c.p.To).Why
		if why == nil {
			t.Fatalf("%s from %s: no reason", c.b.Symbol(), c.p.From)
		}
		want := Why{why.Code, why.Text}
		for _, w := range []*Why{rep.Benchmark.Price.None, rep.Accounts[0].Benchmark.Price.None, rep.Total.Benchmark.Price.None} {
			if w == nil || *w != want {
				t.Errorf("%s from %s: %+v, want %s", c.b.Symbol(), c.p.From, w, whyText(&want))
			}
		}
		for _, r := range append(slices.Clone(rep.Accounts), rep.Total) {
			check(t, r)
		}
	}
}
