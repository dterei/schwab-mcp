package perf

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// A Why says why a figure has no number: Code is what perf's outputs
// carry, and Text says it in a sentence, of codes, dates, refs and
// percents only when perf composes it; a benchmark's none from the
// valuation keeps the valuation's code and text.
type Why struct{ Code, Text string }

// The codes of a figure that has no number, beside the engine's causes,
// which keep their codes: returns.NoCapital, LostAll and NothingHeld of a
// time-weighted return, and returns.NoSignChange, NoCash, NoRoot and
// MultipleRoots of a money-weighted one; and, of a benchmark's figure, the
// valuation's codes of its closes.
const (
	// Refused is a period that the store does not support a return over:
	// Series.Returns refuses it, and its refusals say why.
	Refused = "refused"
	// NoDays is a period of no days, whose From is its To.
	NoDays = "no_days"
	// TooLarge is a measure whose gain does not fit in cents, or whose
	// figure is not finite or not under 1e7 as a fraction; and a rate a
	// year that is not finite or not under 1e7.
	TooLarge = "too_large"
	// UnderAYear is a rate a year over a span of under 365 days.
	UnderAYear = "under_a_year"
	// HeldNothing is a time-weighted rate a year over a span on some of
	// whose days nothing was held.
	HeldNothing = "held_nothing"
	// LargeGap is a time-weighted return that would bridge a Large run of
	// days without a value, one whose days, or the day of the value after
	// it, hold a flow of 10% or more of its capital, across which Modified
	// Dietz may be far from the true time-weighted return, and may even
	// lose more than all of the capital, which no chain of valued days does
	// while no value is below 0.
	LargeGap = "large_gap"
)

// A TimeWeighted is a row's time-weighted return.
type TimeWeighted struct {
	// Cumulative is the return over the period, and Annual its rate a
	// year, as fractions; each nil when it has no number, and None and
	// AnnualNone, set exactly when the figure beside it is nil, say why.
	// When the return has no number, its rate a year has none for the
	// same reason.
	Cumulative, Annual *float64
	None, AnnualNone   *Why
	// From and To are the span the return is over, (Inception or From,
	// Through or To] of the engine's TWR, Days its days, and Held how many
	// of them the return counts, fewer when nothing was held on some of
	// them; "" and 0 when the return has no number.
	From, To   nytime.Date
	Days, Held int
	// Gaps are the runs of days without a value that Modified Dietz
	// bridges, because a flow fell on their days or on the day of the value
	// after them. When the return has a number, none of them is Large, and
	// when there are any, the return and its rate a year are both
	// approximate. When one is Large, the return has none, large_gap, and
	// Gaps still hold every run that the engine reached, which stops at a
	// run that lost more than all of the capital; when it has none for
	// another reason, Gaps are empty.
	Gaps []returns.Gap
}

// Approximate reports whether the return, and its rate a year, bridge a
// gap: whether it has a number, and Gaps any run.
func (t TimeWeighted) Approximate() bool { return t.Cumulative != nil && len(t.Gaps) > 0 }

// A MoneyWeighted is a row's money-weighted return.
type MoneyWeighted struct {
	// Cumulative is the return over the days of its cash, and Annual its
	// rate a year, the XIRR, as fractions; each nil when it has no number,
	// and None and AnnualNone, set exactly when the figure beside it is
	// nil, say why. When the return has no number, its rate a year has
	// none for the same reason.
	Cumulative, Annual *float64
	None, AnnualNone   *Why
	// From and To are Base and Last of the engine's MWR, the first and the
	// last day of its cash, and Days the days of (From, To]: set when the
	// return has a number, or when None.Code is no_root or multiple_roots;
	// "" and 0 otherwise.
	From, To nytime.Date
	Days     int
	// RootsCumulative are the rates that fit the cash, when None.Code is
	// multiple_roots, each compounded over (From, To] as Cumulative is,
	// and RootsAnnual those rates a year, only when a rate a year would be
	// given over the span; both from the lowest, and both empty unless
	// every figure in them is under 1e7.
	RootsCumulative, RootsAnnual []float64
}

// A Result is one row of a report: an account's, or the total's, whose
// AccountID is 0.
type Result struct {
	AccountID int64
	// Label is the account's as the series has it, which a surface masks
	// as it writes it, or "total".
	Label string
	// In is what Series.Returns gives of the row over the period.
	In valuation.ReturnsInput
	// StartNotes and EndNotes are the notes of the period's first and last
	// day that say the day's value may yet change, close_provisional and
	// unconfirmed: what the row's figures rest on. An account's are its
	// own days'; the total's, whose days carry no notes, those of every
	// account of the set, in the series' order, each code and text once.
	StartNotes, EndNotes []valuation.Reason
	TWR                  TimeWeighted
	MWR                  MoneyWeighted
	// Benchmark is the price return of the series' benchmark beside TWR,
	// over the days that it counts; nil when the series holds none.
	Benchmark *RowBenchmark
}

// A Report is the returns of every row of a series over a period.
type Report struct {
	Period Period
	// Accounts are the rows of the set's accounts, in the series' order,
	// and Total the total's.
	Accounts []Result
	Total    Result
	// Benchmark is the price return of the series' benchmark over the
	// period; nil when the series holds none.
	Benchmark *Benchmark
}

// source gives what Series.Returns gives, and is what Of reads of the
// series, so that a test can give it any input.
type source interface {
	Returns(account int64, from, to nytime.Date) valuation.ReturnsInput
}

// timeWeighted and moneyWeighted are the math, which classify alone calls,
// on an input that nothing refuses; a test replaces them with spies that
// count their calls.
var (
	timeWeighted  = returns.TimeWeighted
	moneyWeighted = returns.MoneyWeighted
)

// An account is an account of the set, as of reads it: its id and label.
type account struct {
	id    int64
	label string
}

// Of works out the report of s over p: each account's row, in the series'
// order, and the total's, from what s.Returns gives of each, and, when s
// holds a benchmark, its price return over p and beside each row. It
// checks ctx before each row, and returns ctx's error once it ends. It
// returns an error, and no report, when p is not within s, or when an
// input that nothing refuses does not run from p.From to p.To, with one
// value when they are one day, or the math fails on it: each would be a
// bug. It checks no sum of the rows' gains against the total's, which
// need not hold.
func Of(ctx context.Context, s *valuation.Series, p Period) (Report, error) {
	_, fromErr := returns.Days(s.From, p.From)
	_, toErr := returns.Days(p.To, s.To)
	if fromErr != nil || toErr != nil || p.From < s.From || p.From > p.To || p.To > s.To {
		return Report{}, fmt.Errorf("perf: the period from %q to %q is not within the series from %s to %s", p.From, p.To, s.From, s.To)
	}
	accounts := make([]account, len(s.Accounts))
	for i, as := range s.Accounts {
		accounts[i] = account{as.AccountID, as.Label}
	}
	// A nil *valuation.Benchmark would make b not nil.
	var b benchmark
	if s.Benchmark != nil {
		b = s.Benchmark
	}
	return of(ctx, s, accounts, p, b)
}

// of works out the report of the accounts over p, from what src gives of
// each and of the total, and the price return of b, when it is not nil, as
// Of does.
func of(ctx context.Context, src source, accounts []account, p Period, b benchmark) (Report, error) {
	refs := make([]string, len(accounts))
	for i, a := range accounts {
		refs[i] = ref(a.id)
	}
	noDays := noDaysWhy(p, refs)
	// A command of an account's row names the account by its ref; one of
	// the total's names the set's accounts only when the set was narrowed.
	var set []string
	if p.Narrowed {
		set = refs
	}
	rep := Report{Period: p}
	var starts, ends [][]valuation.Reason
	for i, a := range accounts {
		r, err := row(ctx, src, a.id, a.label, p, noDays, []string{refs[i]}, b)
		if err != nil {
			return Report{}, err
		}
		rep.Accounts = append(rep.Accounts, r)
		starts, ends = append(starts, r.In.Start.Notes), append(ends, r.In.End.Notes)
	}
	total, err := row(ctx, src, 0, "total", p, noDays, set, b)
	if err != nil {
		return Report{}, err
	}
	// The total's days carry no notes: its figures rest on its accounts'
	// days.
	total.StartNotes, total.EndNotes = restsOn(starts...), restsOn(ends...)
	rep.Total = total
	rep.Benchmark = periodBenchmark(b, p, benchmarkNoDaysWhy(p, refs))
	return rep, nil
}

// row works out the row of the account of the id, or of the total when it
// is 0, over p, once ctx is checked, with the price return of b beside it
// when b is not nil; a command in a text of the row names -account with
// refs, when there are any.
func row(ctx context.Context, src source, id int64, label string, p Period, noDays Why, refs []string, b benchmark) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	in := src.Returns(id, p.From, p.To)
	r := Result{AccountID: id, Label: label, In: in}
	r.StartNotes, r.EndNotes = restsOn(in.Start.Notes), restsOn(in.End.Notes)
	var counted []returns.Span
	var err error
	if r.TWR, r.MWR, counted, err = classify(in, p, noDays, refs); err != nil {
		what := ref(id)
		if id == 0 {
			what = "the total"
		}
		return Result{}, fmt.Errorf("perf: %s from %s to %s: %w", what, p.From, p.To, err)
	}
	if b != nil {
		r.Benchmark = rowBenchmark(b, r.TWR, counted)
	}
	return r, nil
}

// classify decides each measure of in over p: refused, when in is
// refused, and then the math is never run; an error, when nothing refuses
// in but its values do not run from p.From to p.To, with one value when
// they are one day, whatever else it holds; none, with noDays, over a
// period of no days; none, too_large, when the gain does not fit in
// cents; and else what the math gives, a number or none with the engine's
// cause, the time-weighted return none, large_gap, when it would bridge a
// Large run of days without a value, or loses more than all over one, whose
// text names the command that says what fills it with -account and refs
// when there are any, and each figure checked against the bound of a
// rate, with its rate a year when its span allows one; and, when the
// time-weighted return has a number, the runs of days that it counts.
func classify(in valuation.ReturnsInput, p Period, noDays Why, refs []string) (TimeWeighted, MoneyWeighted, []returns.Span, error) {
	if len(in.Refused) > 0 {
		w := Why{Refused, refusedText}
		return TimeWeighted{None: &w, AnnualNone: &w}, MoneyWeighted{None: &w, AnnualNone: &w}, nil, nil
	}
	// Over a period of more than one day, a first value on p.From and a
	// last on p.To are two values.
	n := len(in.Values)
	if n == 0 || in.Values[0].Day != p.From || in.Values[n-1].Day != p.To || p.From == p.To && n != 1 {
		first, last := nytime.Date(""), nytime.Date("")
		if n > 0 {
			first, last = in.Values[0].Day, in.Values[n-1].Day
		}
		return TimeWeighted{}, MoneyWeighted{}, nil, fmt.Errorf("nothing refuses the return, but it has %s, from %q to %q", plural(n, "value"),
			first, last)
	}
	switch {
	case p.From == p.To:
		return TimeWeighted{None: &noDays, AnnualNone: &noDays}, MoneyWeighted{None: &noDays, AnnualNone: &noDays}, nil, nil
	case in.GainCents == nil:
		// Nothing refused it, so the gain is nil only because it does not
		// fit in cents.
		w := Why{TooLarge, tooLargeText}
		return TimeWeighted{None: &w, AnnualNone: &w}, MoneyWeighted{None: &w, AnnualNone: &w}, nil, nil
	}
	tw, err := timeWeighted(in.Values, in.Flows)
	if err != nil {
		return TimeWeighted{}, MoneyWeighted{}, nil, err
	}
	mw, err := moneyWeighted(in.Values[0], in.Values[n-1], in.Flows)
	if err != nil {
		return TimeWeighted{}, MoneyWeighted{}, nil, err
	}
	t, err := timeWeightedOf(tw, p, refs)
	if err != nil {
		return TimeWeighted{}, MoneyWeighted{}, nil, err
	}
	m, err := moneyWeightedOf(mw, in.Values[0].Amount == 0)
	var counted []returns.Span
	if t.Cumulative != nil {
		counted = tw.Counted
	}
	return t, m, counted, err
}

// timeWeightedOf returns the time-weighted return that tw, the engine's
// over p, gives: none with its cause; none, large_gap, with every gap, when
// a gap is Large, whose text names refs in its command, and so when the
// engine's cause is a loss of more than all over a Large run; or its
// figure, if in range, over (Inception or From, Through or To], with its
// rate a year only over 365 days or more of that span, every one of them
// counted.
func timeWeightedOf(tw returns.TWR, p Period, refs []string) (TimeWeighted, error) {
	// Modified Dietz takes one rate over a run of days without a value and
	// the day of the value after it, which a large flow on them may leave
	// far from the true time-weighted return: the figure is withheld, and
	// the run's days named, which need a value.
	var large []returns.Gap
	for _, g := range tw.Gaps {
		if g.Large {
			large = append(large, g)
		}
	}
	// The engine stops at a sub-period that lost more than all of the
	// capital, and lists its run last, the gap that ends on UndefinedOn,
	// when it is a run of days without a value. When that run is Large, the
	// loss is that of the one rate that bridges it, as no chain of valued
	// days loses more than all while no value is below 0, and the return is
	// large_gap. A loss on other days keeps lost_all, as the engine's other
	// causes keep theirs.
	n := len(tw.Gaps)
	lostOverLarge := tw.Cause == returns.LostAll && n > 0 && tw.Gaps[n-1].Large && tw.Gaps[n-1].To == tw.UndefinedOn
	if tw.Cause != "" && !lostOverLarge {
		var w Why
		switch tw.Cause {
		case returns.NoCapital:
			w = Why{tw.Cause, noCapitalText(tw.UndefinedFrom, tw.UndefinedTo)}
		case returns.LostAll:
			w = Why{tw.Cause, lostAllText(tw.UndefinedFrom, tw.UndefinedTo)}
		case returns.NothingHeld:
			w = Why{tw.Cause, nothingHeldText(tw.UndefinedFrom, tw.UndefinedTo)}
		default:
			return TimeWeighted{}, fmt.Errorf("the time-weighted return has no number, for a cause perf does not know: %q", tw.Cause)
		}
		return TimeWeighted{None: &w, AnnualNone: &w}, nil
	}
	if len(large) > 0 {
		w := Why{LargeGap, largeGapText(large, refs)}
		return TimeWeighted{None: &w, AnnualNone: &w, Gaps: tw.Gaps}, nil
	}
	if !inRange(tw.Return) {
		w := Why{TooLarge, tooLargeText}
		return TimeWeighted{None: &w, AnnualNone: &w}, nil
	}
	out := TimeWeighted{Cumulative: new(tw.Return), From: p.From, To: p.To, Held: tw.Held, Gaps: tw.Gaps}
	if tw.Inception != "" {
		out.From = tw.Inception
	}
	if tw.Through != "" {
		out.To = tw.Through
	}
	out.Days, _ = returns.Days(out.From, out.To)
	switch {
	case out.Days < 365:
		out.AnnualNone = &Why{UnderAYear, underAYearText(out.Days, false)}
	case out.Held < out.Days:
		out.AnnualNone = &Why{HeldNothing, heldNothingText(out.Days-out.Held, out.Days)}
	default:
		if a := returns.PerAnnum(tw.Return, out.Days); inRange(a) {
			out.Annual = &a
		} else {
			out.AnnualNone = &Why{TooLarge, annualTooLargeText}
		}
	}
	return out, nil
}

// moneyWeightedOf returns the money-weighted return that mw, the engine's,
// gives: none with its cause, or its figure, if in range, over (Base,
// Last], with its rate a year, the XIRR, only over 365 days or more of
// that span, counted with Base's own day when fromNothing, the period
// starting from a value of 0, makes the first cash a deposit into nothing,
// as the time-weighted return counts one from the start of its day.
func moneyWeightedOf(mw returns.MWR, fromNothing bool) (MoneyWeighted, error) {
	days, _ := returns.Days(mw.Base, mw.Last)
	span := days
	if fromNothing {
		span++
	}
	if mw.Cause != "" {
		var w Why
		out := MoneyWeighted{}
		switch mw.Cause {
		case returns.NoSignChange:
			w = Why{mw.Cause, noSignChangeText}
		case returns.NoCash:
			w = Why{mw.Cause, noCashText(mw.From, mw.To)}
		case returns.NoRoot:
			w = Why{mw.Cause, noRootText(mw.Base, mw.Last)}
			out.From, out.To, out.Days = mw.Base, mw.Last, days
		case returns.MultipleRoots:
			w = Why{mw.Cause, multipleRootsText(len(mw.Roots), mw.Base, mw.Last)}
			out.From, out.To, out.Days = mw.Base, mw.Last, days
			out.RootsCumulative, out.RootsAnnual = roots(mw.Roots, days, span >= 365)
		default:
			return MoneyWeighted{}, fmt.Errorf("the money-weighted return has no number, for a cause perf does not know: %q", mw.Cause)
		}
		out.None, out.AnnualNone = &w, &w
		return out, nil
	}
	if !inRange(mw.Period) {
		w := Why{TooLarge, tooLargeText}
		return MoneyWeighted{None: &w, AnnualNone: &w}, nil
	}
	out := MoneyWeighted{Cumulative: new(mw.Period), From: mw.Base, To: mw.Last, Days: days}
	switch {
	case span < 365:
		out.AnnualNone = &Why{UnderAYear, underAYearText(span, fromNothing)}
	case inRange(mw.Annual):
		out.Annual = new(mw.Annual)
	default:
		out.AnnualNone = &Why{TooLarge, annualTooLargeText}
	}
	return out, nil
}

// roots returns the rates a year that fit the cash compounded over days,
// as MWR.Period is, and, when annual, the rates themselves; both nil
// unless every figure of them is in range.
func roots(rates []float64, days int, annual bool) (cumulative, perYear []float64) {
	for _, r := range rates {
		c := math.Expm1(math.Log1p(r) * float64(days) / 365)
		if !inRange(c) || annual && !inRange(r) {
			return nil, nil
		}
		cumulative = append(cumulative, c)
	}
	if annual {
		perYear = slices.Clone(rates)
	}
	return cumulative, perYear
}

// restsOn returns, of the notes of days, those that say a day's value may
// yet change: a close read before Schwab settled its candle
// (close_provisional), and an exact day whose snapshot was fetched before
// the day's end, with nothing to confirm the rows posted after
// (unconfirmed); each code and text once, in the order given.
func restsOn(days ...[]valuation.Reason) []valuation.Reason {
	var out []valuation.Reason
	for _, notes := range days {
		for _, n := range notes {
			if n.Code != "close_provisional" && n.Code != "unconfirmed" {
				continue
			}
			if !slices.ContainsFunc(out, func(o valuation.Reason) bool { return o.Code == n.Code && o.Text == n.Text }) {
				out = append(out, n)
			}
		}
	}
	return out
}
