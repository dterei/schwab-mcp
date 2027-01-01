package perf

import (
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// A Benchmark is a symbol's price return over the period, and the closes
// it rests on.
type Benchmark struct {
	// Symbol is the benchmark's, and Read the ref of its basis read, ""
	// when the store holds none.
	Symbol, Read string
	// Start and End are the closes of the period's first and last day, or
	// why each has none; nil over a period of no days.
	Start, End *valuation.BenchmarkClose
	Price      BenchmarkReturn
}

// A BenchmarkReturn is a return and its rate a year, as fractions, each
// nil when it has none, None and AnnualNone saying why. When the return
// has none, its rate a year has none for the same reason.
type BenchmarkReturn struct {
	Cumulative, Annual *float64
	None, AnnualNone   *Why
}

// A RowBenchmark is a benchmark's price return beside a row's
// time-weighted return, over the days that return counts.
type RowBenchmark struct {
	Price BenchmarkReturn
	// Notes are the notes of the closes that its return rests on
	// (close_provisional), each code and text once; none when it has no
	// number.
	Notes []valuation.Reason
}

// benchmark gives what a valuation.Benchmark gives, and is what Of reads
// of the series' benchmark, so that a test can give it any closes.
type benchmark interface {
	Symbol() string
	Read() string
	Over(from, to nytime.Date) valuation.BenchmarkSpan
}

// periodBenchmark returns the price return of b over p, nil when b is nil:
// none, noDays, over a period of no days, whose closes it does not look
// up; else the close of p.To over that of p.From, less 1, none for the
// reason that b gives of them, or too_large; with its rate a year over 365
// days or more.
func periodBenchmark(b benchmark, p Period, noDays Why) *Benchmark {
	if b == nil {
		return nil
	}
	out := &Benchmark{Symbol: b.Symbol(), Read: b.Read()}
	if p.From == p.To {
		out.Price = BenchmarkReturn{None: &noDays, AnnualNone: &noDays}
		return out
	}
	sp := b.Over(p.From, p.To)
	out.Start, out.End = &sp.Start, &sp.End
	if sp.Why != nil {
		w := whyOf(sp.Why)
		out.Price = BenchmarkReturn{None: &w, AnnualNone: &w}
		return out
	}
	out.Price = priceReturn(sp.End.Price.PerUnit/sp.Start.Price.PerUnit-1, p.Days, p.Days)
	return out
}

// rowBenchmark returns the price return of b beside t, a row's
// time-weighted return, over counted, the runs of days that t counts: none
// for t's own reason when t has none; else the product of the close of
// each run's last day over that of its first, less 1, none for the first
// reason that b gives of a run's closes, in order, or too_large; with its
// rate a year by t's rules, over t's days.
func rowBenchmark(b benchmark, t TimeWeighted, counted []returns.Span) *RowBenchmark {
	if t.None != nil {
		w := *t.None
		return &RowBenchmark{Price: BenchmarkReturn{None: &w, AnnualNone: &w}}
	}
	growth := 1.0
	var notes [][]valuation.Reason
	for _, c := range counted {
		sp := b.Over(c.From, c.To)
		if sp.Why != nil {
			w := whyOf(sp.Why)
			return &RowBenchmark{Price: BenchmarkReturn{None: &w, AnnualNone: &w}}
		}
		growth *= sp.End.Price.PerUnit / sp.Start.Price.PerUnit
		notes = append(notes, sp.Start.Notes, sp.End.Notes)
	}
	out := &RowBenchmark{Price: priceReturn(growth-1, t.Days, t.Held)}
	if out.Price.Cumulative != nil {
		out.Notes = restsOn(notes...)
	}
	return out
}

// priceReturn returns the return r over days days, held of which it
// counts: none, too_large, unless r is in range; with its rate a year only
// over 365 days or more, every one of them counted.
func priceReturn(r float64, days, held int) BenchmarkReturn {
	if !inRange(r) {
		w := Why{TooLarge, tooLargeText}
		return BenchmarkReturn{None: &w, AnnualNone: &w}
	}
	out := BenchmarkReturn{Cumulative: &r}
	switch {
	case days < 365:
		out.AnnualNone = &Why{UnderAYear, underAYearText(days, false)}
	case held < days:
		out.AnnualNone = &Why{HeldNothing, heldNothingText(days-held, days)}
	default:
		if a := returns.PerAnnum(r, days); inRange(a) {
			out.Annual = &a
		} else {
			out.AnnualNone = &Why{TooLarge, annualTooLargeText}
		}
	}
	return out
}

// whyOf returns r, the valuation's reason, as a Why: its code and text.
func whyOf(r *valuation.Reason) Why { return Why{r.Code, r.Text} }
