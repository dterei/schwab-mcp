package perf

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// The tests give perf's rows what Series.Returns would give, through a
// source, and compare what perf makes of it as the text that twText and
// mwText write.

// label is the label of the account of the tests' one-account reports,
// which no text of perf may hold.
const label = "Schwab ...001"

// inputOf returns what Series.Returns gives, with nothing refused, of an
// account whose values and flows, in dollars, are these: its first value
// is its exact start and its last its exact end, its flows are known, and
// its gain is worked out from them in cents.
func inputOf(values []returns.Value, flows []returns.Flow) valuation.ReturnsInput {
	cents := func(x float64) int64 { return int64(math.Round(x * 100)) }
	first, last := values[0], values[len(values)-1]
	in := valuation.ReturnsInput{
		From: first.Day, To: last.Day,
		Start:  valuation.Day{Day: first.Day, Mark: valuation.Exact, Cents: new(cents(first.Amount))},
		End:    valuation.Day{Day: last.Day, Mark: valuation.Exact, Cents: new(cents(last.Amount))},
		Values: values, Flows: flows, FlowsKnown: true,
	}
	for _, f := range flows {
		if f.Amount > 0 {
			in.InCents += cents(f.Amount)
		} else {
			in.OutCents -= cents(f.Amount)
		}
	}
	in.GainCents = new(*in.End.Cents + in.OutCents - *in.Start.Cents - in.InCents)
	return in
}

// asked returns the period from from to to, both ends asked.
func asked(from, to nytime.Date) Period {
	days, _ := returns.Days(from, to)
	return Period{From: from, To: to, Days: days, FromIs: Asked, ToIs: Asked}
}

// inputs is a source that gives the input of each account by its id, and
// the total's under 0, and keeps what it is asked for.
type inputs struct {
	of    map[int64]valuation.ReturnsInput
	asked []string // "A1 2026-03-01 2026-03-10", in order
	// after, when set, is called after each Returns.
	after func()
}

func (s *inputs) Returns(account int64, from, to nytime.Date) valuation.ReturnsInput {
	s.asked = append(s.asked, fmt.Sprintf("%s %s %s", ref(account), from, to))
	if s.after != nil {
		s.after()
	}
	in := s.of[account]
	in.AccountID = account
	return in
}

// report returns the report over p of one account, A1, whose input, and
// the total's, is in, over in's days when p is nil, checking each row as
// check does.
func report(t *testing.T, in valuation.ReturnsInput, p *Period) Report {
	t.Helper()
	if p == nil {
		p = new(asked(in.From, in.To))
	}
	rep, err := of(context.Background(), &inputs{of: map[int64]valuation.ReturnsInput{1: in, 0: in}}, []account{{1, label}}, *p)
	if err != nil {
		t.Fatalf("of: %v", err)
	}
	for _, r := range append(slices.Clone(rep.Accounts), rep.Total) {
		check(t, r)
	}
	return rep
}

// check fails the test unless r keeps the rules that every row keeps:
// each figure nil exactly when the Why beside it is set; a measure's rate
// a year none for the same reason as the measure, when it is none; a
// measure with no number over no span, and with no gaps or roots, but for
// the gaps of a time-weighted return that has none for a Large one,
// large_gap, which it keeps, and the span of a money-weighted return that
// no rate fits, or several do, and those rates; a time-weighted return
// that has a number over no Large gap, and is approximate exactly when it
// has gaps; and texts that hold no figure, label or command that they may
// not.
func check(t *testing.T, r Result) {
	t.Helper()
	tw, mw := r.TWR, r.MWR
	large := slices.ContainsFunc(tw.Gaps, func(g returns.Gap) bool { return g.Large })
	switch {
	case (tw.Cumulative == nil) != (tw.None != nil), (tw.Annual == nil) != (tw.AnnualNone != nil):
		t.Errorf("%s: a time-weighted figure and its none: %+v", ref(r.AccountID), tw)
	case tw.None != nil && (*tw.AnnualNone != *tw.None || tw.From != "" || tw.To != "" || tw.Days != 0 || tw.Held != 0 || tw.Approximate()):
		t.Errorf("%s: a time-weighted return with no number: %+v", ref(r.AccountID), tw)
	case tw.None != nil && large != (tw.None.Code == LargeGap), tw.None != nil && !large && len(tw.Gaps) > 0:
		t.Errorf("%s: the gaps of a time-weighted return with no number: %+v", ref(r.AccountID), tw)
	case tw.None == nil && (large || tw.Approximate() != (len(tw.Gaps) > 0)):
		t.Errorf("%s: the gaps of a time-weighted return with a number: %+v", ref(r.AccountID), tw)
	}
	spanned := mw.None != nil && (mw.None.Code == returns.NoRoot || mw.None.Code == returns.MultipleRoots)
	switch {
	case (mw.Cumulative == nil) != (mw.None != nil), (mw.Annual == nil) != (mw.AnnualNone != nil):
		t.Errorf("%s: a money-weighted figure and its none: %+v", ref(r.AccountID), mw)
	case mw.None != nil && *mw.AnnualNone != *mw.None:
		t.Errorf("%s: a money-weighted return with no number has a rate a year: %+v", ref(r.AccountID), mw)
	case mw.None != nil && !spanned && (mw.From != "" || mw.To != "" || mw.Days != 0):
		t.Errorf("%s: a money-weighted return with no number has a span: %+v", ref(r.AccountID), mw)
	case (mw.None == nil || mw.None.Code != returns.MultipleRoots) && len(mw.RootsCumulative)+len(mw.RootsAnnual) > 0:
		t.Errorf("%s: roots of a money-weighted return that is not multiple_roots: %+v", ref(r.AccountID), mw)
	}
	for _, w := range []*Why{tw.None, tw.AnnualNone, mw.None, mw.AnnualNone} {
		if w != nil {
			if why := textBreaks(w.Text); why != "" {
				t.Errorf("%s: %s: %q %s", ref(r.AccountID), w.Code, w.Text, why)
			}
		}
	}
}

// digits8 is a run of 8 ASCII digits or more, as a date written without
// its dashes, or an account number, is.
var digits8 = regexp.MustCompile(`[0-9]{8,}`)

// textBreaks says how text breaks the rule of perf's texts, "" when it
// does not: it holds a run of 8 digits or more, a $, a label, or a command
// that is not schwabtx values.
func textBreaks(text string) string {
	switch {
	case digits8.MatchString(text):
		return "holds a run of 8 digits or more"
	case strings.Contains(text, "$"):
		return "holds a $"
	case strings.Contains(text, label), strings.Contains(text, "Schwab"), strings.Contains(text, "..."):
		return "holds a label"
	case strings.Contains(text, "schwabtx perf"):
		return "names schwabtx perf"
	}
	return ""
}

// pct writes x as Pct does, or says that Pct gives none.
func pct(x float64) string {
	if s, ok := Pct(x); ok {
		return s
	}
	return "out of range"
}

// pcts writes each of xs as Pct does.
func pcts(xs []float64) string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = pct(x)
	}
	return "[" + strings.Join(out, " ") + "]"
}

// whyText writes w as "code (text)".
func whyText(w *Why) string { return w.Code + " (" + w.Text + ")" }

// twText writes t as the tests compare it: its figure as Pct writes it, or
// the code and text of its none; its rate a year, or its none; the span
// it is over, the days of it, and how many of them it counts, when it has
// a figure; and its gaps.
func twText(t TimeWeighted) string {
	var b strings.Builder
	if t.None != nil {
		b.WriteString(whyText(t.None))
	} else {
		b.WriteString(pct(*t.Cumulative) + ", a year ")
		if t.Annual != nil {
			b.WriteString(pct(*t.Annual))
		} else {
			b.WriteString(whyText(t.AnnualNone))
		}
		fmt.Fprintf(&b, "; (%s, %s], %d days, %d held", t.From, t.To, t.Days, t.Held)
	}
	for _, g := range t.Gaps {
		fmt.Fprintf(&b, "; gap (%s, %s]", g.From, g.To)
		if g.Large {
			b.WriteString(" large")
		}
	}
	return b.String()
}

// mwText writes m as the tests compare it: its figure as Pct writes it, or
// the code and text of its none; its rate a year, or its none; the span
// it is over and its days, when it has one; and its roots, when it has
// any.
func mwText(m MoneyWeighted) string {
	var s string
	if m.None != nil {
		s = whyText(m.None)
	} else {
		s = pct(*m.Cumulative) + ", a year "
		if m.Annual != nil {
			s += pct(*m.Annual)
		} else {
			s += whyText(m.AnnualNone)
		}
	}
	if m.From != "" || m.To != "" || m.Days != 0 {
		s += fmt.Sprintf("; (%s, %s], %d days", m.From, m.To, m.Days)
	}
	if m.None != nil && m.None.Code == returns.MultipleRoots {
		s += "; roots " + pcts(m.RootsCumulative) + ", a year " + pcts(m.RootsAnnual)
	}
	return s
}

// spy replaces the math with spies that count their calls, and give what
// the math gives, or what twr and mwr give when set, until the test ends.
func spy(t *testing.T, twr func([]returns.Value, []returns.Flow) (returns.TWR, error),
	mwr func(returns.Value, returns.Value, []returns.Flow) (returns.MWR, error),
) (tw, mw *int) {
	t.Helper()
	tw, mw = new(int), new(int)
	before, beforeM := timeWeighted, moneyWeighted
	t.Cleanup(func() { timeWeighted, moneyWeighted = before, beforeM })
	if twr == nil {
		twr = before
	}
	if mwr == nil {
		mwr = beforeM
	}
	timeWeighted = func(v []returns.Value, f []returns.Flow) (returns.TWR, error) {
		*tw++
		return twr(v, f)
	}
	moneyWeighted = func(start, end returns.Value, f []returns.Flow) (returns.MWR, error) {
		*mw++
		return mwr(start, end, f)
	}
	return tw, mw
}

// v and f write a value and a flow.
func v(day nytime.Date, amount float64) returns.Value { return returns.Value{Day: day, Amount: amount} }

func f(day nytime.Date, amount float64) returns.Flow { return returns.Flow{Day: day, Amount: amount} }

// A rowCase is an input of one account, whose total's is the same, and
// what perf gives of it, as twText and mwText write it.
type rowCase struct {
	name   string
	in     valuation.ReturnsInput
	tw, mw string
}

// The math never runs on an input that Series.Returns refuses, whatever
// the refusal, and every figure of its row is none, refused, though each
// input is one whose values the math would make a believable number of:
// they rise by 10%, over a period with an ordinary deposit, on a day after
// one that has a value, so that no run of days without a value holds it.
// The spies that count the math's calls count each call of an input that
// nothing refuses, which has both figures.
func TestRefusedNeverANumber(t *testing.T) {
	tw, mw := spy(t, nil, nil)
	believable := func() valuation.ReturnsInput {
		return inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1010), v("2026-03-05", 1520), v("2026-03-10", 1600)},
			[]returns.Flow{f("2026-03-05", 500)})
	}
	rep := report(t, believable(), nil)
	if *tw != 2 || *mw != 2 || rep.Accounts[0].TWR.Cumulative == nil || rep.Accounts[0].MWR.Cumulative == nil {
		t.Fatalf("an input that nothing refuses: the math ran %d and %d times, want 2 and 2, the account's and the total's, "+
			"and gave %s and %s", *tw, *mw, twText(rep.Accounts[0].TWR), mwText(rep.Accounts[0].MWR))
	}
	*tw, *mw = 0, 0
	for _, code := range []string{"period_end_missing", "flows_unknown", "values_unexplained", "flows_unclassified", "flow_unvalued", "one day"} {
		in, p := believable(), (*Period)(nil)
		if code == "one day" {
			// A period of no days whose day has no value is refused, not
			// no_days.
			in, p = inputOf([]returns.Value{v("2026-03-10", 1600)}, nil), new(asked("2026-03-10", "2026-03-10"))
			code = "period_end_missing"
		}
		in.Refused, in.GainCents = []valuation.Refusal{{Code: code, Text: "refused", Fix: "none"}}, nil
		rep := report(t, in, p)
		if *tw != 0 || *mw != 0 {
			t.Errorf("%s: the math ran %d and %d times", code, *tw, *mw)
		}
		want := "refused (the store does not support a return over the period, for what refused says)"
		for _, r := range []Result{rep.Accounts[0], rep.Total} {
			if got := twText(r.TWR); got != want {
				t.Errorf("%s: %s's time-weighted return: %s", code, ref(r.AccountID), got)
			}
			if got := mwText(r.MWR); got != want {
				t.Errorf("%s: %s's money-weighted return: %s", code, ref(r.AccountID), got)
			}
		}
	}
}

// causeCases are inputs that give each code of a figure that has no number,
// with its text: the engine's causes, of the engine's own cases and of
// sub-periods that end at a last flow out before the period's end, over
// runs of days without a value that are not Large, since a loss of more
// than all over a Large one is large_gap (TestLargeGap); a loss of more
// than all and a loss of all; no cash, and cash of one sign; and figures
// too large, of a gain that does not fit in cents, of a return over 1e7 and
// of one that is +Inf. A day's 5%, whose rate a year is past 1e7, keeps its
// figure, as no rate a year is given over a day.
func causeCases() []rowCase {
	tooLarge := inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", 1100)}, nil)
	tooLarge.GainCents = nil
	// The value grows from 0.01 to 9e16, the most that cents hold, and a
	// withdrawal of all but 0.01 brings it back, 17 times, which the
	// chain's product cannot hold. Series.Returns would refuse the sum of
	// such flows, which does not fit in cents; the range is checked all the
	// same.
	values, flows := []returns.Value{v("2021-01-01", 0.01)}, []returns.Flow(nil)
	day := nytime.Date("2021-01-01")
	for range 17 {
		day = after(day, 1)
		values = append(values, v(day, 9e16))
		day = after(day, 1)
		values, flows = append(values, v(day, 0.01)), append(flows, f(day, -(9e16-0.01)))
	}
	inf := inputOf(values, nil)
	inf.Flows, inf.GainCents = flows, new(int64(0))
	return []rowCase{
		{
			"capital of 0 or less, to the last flow out",
			inputOf([]returns.Value{v("2026-03-01", 100), v("2026-03-10", 0)}, []returns.Flow{f("2026-03-03", -250), f("2026-03-05", -1)}),
			"no_capital (the capital invested from the end of 2026-03-01 to the end of 2026-03-05 is 0 or less, so the time-weighted return " +
				"has no meaning)",
			"526.998405, a year under_a_year (over 4 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-05], 4 days",
		},
		{
			"a loss of more than all, to the last flow out",
			inputOf([]returns.Value{v("2026-03-01", 100), v("2026-03-20", 0)}, []returns.Flow{f("2026-03-06", 9), f("2026-03-07", -1)}),
			"lost_all (from the end of 2026-03-01 to the end of 2026-03-07 the portfolio lost more than all of its capital, so the " +
				"time-weighted return has no meaning)",
			"-99.999812, a year under_a_year (over 6 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-07], 6 days",
		},
		{
			"a loss of more than all",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", -50), v("2026-03-03", 100)}, nil),
			"lost_all (from the end of 2026-03-01 to the end of 2026-03-02 the portfolio lost more than all of its capital, so the " +
				"time-weighted return has no meaning)",
			"-90, a year under_a_year (over 2 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-03], 2 days",
		},
		{
			"a loss of all",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", 0)}, nil),
			"-100, a year under_a_year (over 1 day: a rate a year needs 365 days or more); (2026-03-01, 2026-03-02], 1 days, 1 held",
			"no_sign_change (the cash of the period, its start value put in, its flows and its end value taken out, is all of one sign, " +
				"so no rate fits it)",
		},
		{
			"nothing held, and no cash",
			inputOf([]returns.Value{v("2026-05-01", 0), v("2026-05-03", 0)}, nil),
			"nothing_held (nothing was held from the end of 2026-05-01 to the end of 2026-05-03, so there is no time-weighted return)",
			"no_cash (nothing was held at the end of 2026-05-01, and each day's flows, with the value at the end of 2026-05-03, net to 0, " +
				"so there is no cash to weigh and no money-weighted return)",
		},
		{
			"a deposit into nothing on the last day",
			inputOf([]returns.Value{v("2026-05-01", 0), v("2026-05-02", 0), v("2026-05-03", 1000)}, []returns.Flow{f("2026-05-03", 1000)}),
			"0, a year under_a_year (over 1 day: a rate a year needs 365 days or more); (2026-05-02, 2026-05-03], 1 days, 1 held",
			"no_cash (nothing was held at the end of 2026-05-01, and each day's flows, with the value at the end of 2026-05-03, net to 0, " +
				"so there is no cash to weigh and no money-weighted return)",
		},
		{
			"no rate fits",
			inputOf([]returns.Value{v("2024-05-31", 1000), v("2024-06-30", 100)}, []returns.Flow{f("2024-06-02", -2000)}),
			"no_capital (the capital invested from the end of 2024-05-31 to the end of 2024-06-30 is 0 or less, so the time-weighted return " +
				"has no meaning)",
			"no_root (no rate fits the cash from the end of 2024-05-31 to the end of 2024-06-30); (2024-05-31, 2024-06-30], 30 days",
		},
		{
			"a gain that does not fit in cents",
			tooLarge,
			"too_large (the figures are too large for a rate)",
			"too_large (the figures are too large for a rate)",
		},
		{
			"a return over 1e7",
			inputOf([]returns.Value{v("2021-01-01", 0.01), v("2023-09-28", 200000)}, nil),
			"too_large (the figures are too large for a rate)",
			"too_large (the figures are too large for a rate)",
		},
		{
			"a return of +Inf",
			inf,
			"too_large (the figures are too large for a rate)",
			"no_root (no rate fits the cash from the end of 2021-01-01 to the end of 2021-02-04); (2021-01-01, 2021-02-04], 34 days",
		},
		{
			"a day's 5%",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", 1050)}, nil),
			"5, a year under_a_year (over 1 day: a rate a year needs 365 days or more); (2026-03-01, 2026-03-02], 1 days, 1 held",
			"5, a year under_a_year (over 1 day: a rate a year needs 365 days or more); (2026-03-01, 2026-03-02], 1 days",
		},
		// Of a period of 400 days, the money-weighted return's span is the
		// day of the deposit and the last, and the time-weighted's starts
		// on the day before the deposit.
		{
			"400 days, funded the day before the last",
			inputOf([]returns.Value{v("2025-01-01", 0), v("2026-02-04", 1000), v("2026-02-05", 1050)}, []returns.Flow{f("2026-02-04", 1000)}),
			"5, a year under_a_year (over 2 days: a rate a year needs 365 days or more); (2026-02-03, 2026-02-05], 2 days, 2 held",
			"5, a year under_a_year (over 2 days, with the day of its first deposit: a rate a year needs 365 days or more); " +
				"(2026-02-04, 2026-02-05], 1 days",
		},
	}
}

// Each code of a figure that has no number comes out of the case that
// gives it, with its text, which names the days of the sub-period that
// has no return, or of the cash that no rate fits, and no dollars; no_days
// comes out of a period of no days, with the text of the rules that chose
// its ends; and a rate a year past 1e7 has none, too_large, while its
// measure keeps its figure.
func TestCauses(t *testing.T) {
	for _, tc := range causeCases() {
		rep := report(t, tc.in, nil)
		for _, r := range []Result{rep.Accounts[0], rep.Total} {
			if got := twText(r.TWR); got != tc.tw {
				t.Errorf("%s: %s's time-weighted return:\n got %s\nwant %s", tc.name, ref(r.AccountID), got, tc.tw)
			}
			if got := mwText(r.MWR); got != tc.mw {
				t.Errorf("%s: %s's money-weighted return:\n got %s\nwant %s", tc.name, ref(r.AccountID), got, tc.mw)
			}
		}
	}

	for _, tc := range noDaysCases() {
		rep, err := of(context.Background(), &inputs{of: map[int64]valuation.ReturnsInput{1: tc.in, 3: tc.in, 0: tc.in}},
			[]account{{1, label}, {3, "Schwab ...003"}}, tc.p)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, r := range append(rep.Accounts, rep.Total) {
			check(t, r)
			if got := twText(r.TWR); got != tc.want {
				t.Errorf("%s: %s's time-weighted return:\n got %s\nwant %s", tc.name, ref(r.AccountID), got, tc.want)
			}
			if got := mwText(r.MWR); got != tc.want {
				t.Errorf("%s: %s's money-weighted return:\n got %s\nwant %s", tc.name, ref(r.AccountID), got, tc.want)
			}
		}
	}

	// No input that the engine takes gives a money-weighted rate a year
	// past 1e7 over 365 days or more, as XIRR searches no rate that large:
	// a spy gives one.
	_, mw := spy(t, nil, func(start, end returns.Value, _ []returns.Flow) (returns.MWR, error) {
		return returns.MWR{From: start.Day, To: end.Day, Base: start.Day, Last: end.Day, Annual: 2e7, Period: 0.5}, nil
	})
	rep := report(t, inputOf([]returns.Value{v("2025-01-01", 1000), v("2026-02-05", 1500)}, nil), nil)
	want := "50, a year too_large (the rate a year is too large to give); (2025-01-01, 2026-02-05], 400 days"
	if got := mwText(rep.Accounts[0].MWR); got != want || *mw != 2 {
		t.Errorf("a rate a year past 1e7, from %d calls:\n got %s\nwant %s", *mw, got, want)
	}
}

// A noDaysCase is a period of no days, of a set of A1 and A3, and what
// each figure of every row has for none.
type noDaysCase struct {
	name string
	in   valuation.ReturnsInput
	p    Period
	want string
}

// noDaysCases are periods of no days, of each pair of rules that can
// choose one, of a set narrowed and of one that is not: a command that a
// text names, of the day before the series, names -account with the
// set's refs only when it was narrowed.
func noDaysCases() []noDaysCase {
	day := func(from, to string, narrowed bool, d nytime.Date) Period {
		return Period{From: d, To: d, FromIs: from, ToIs: to, Narrowed: narrowed}
	}
	in := inputOf([]returns.Value{v("2026-11-10", 7003.69)}, nil)
	early := inputOf([]returns.Value{v("2026-10-26", 4912.33)}, nil)
	asked := "no_days (-from and -to are one day, and a return runs from the end of one day to the end of a later one: the return of " +
		"2026-11-10 alone runs from the end of 2026-11-09, as -from 2026-11-09 -to 2026-11-10, and needs a value on 2026-11-09 and the " +
		"flows of 2026-11-10)"
	reached := "no_days (no snapshot's holdings reach a day before 2026-10-26, so the series is that day alone, and a return runs from " +
		"the end of one day to the end of a later one; schwabtx values %s-from 2026-10-25 -to 2026-10-26 -gaps says what keeps the day " +
		"before without a value)"
	return []noDaysCase{
		{"-from and -to one day", in, day(Asked, Asked, false, "2026-11-10"), asked},
		{"-from and -to one day, narrowed", in, day(Asked, Asked, true, "2026-11-10"), asked},
		{
			"-from the last day that has ended", in, day(Asked, LastEnded, true, "2026-11-10"),
			"no_days (-from 2026-11-10 is the last day that has ended, and a return runs from the end of one day to the end of a later one)",
		},
		{"a series of one day", early, day(FirstReached, LastEnded, false, "2026-10-26"), fmt.Sprintf(reached, "")},
		{"a series of one day, narrowed", early, day(FirstReached, LastEnded, true, "2026-10-26"), fmt.Sprintf(reached, "-account A1,A3 ")},
		{"a series of one day, to -to", early, day(FirstReached, Asked, false, "2026-10-26"), fmt.Sprintf(reached, "")},
		{"a series of one day, to -to, narrowed", early, day(FirstReached, Asked, true, "2026-10-26"), fmt.Sprintf(reached, "-account A1,A3 ")},
	}
}

// annualCases are inputs that give a rate a year, or none, by the span of
// each measure: under 365 days, at 365 and over; from an inception or to a
// through, the day on which a flow emptied the account, or on which its
// value came to 0 with no flow, or, before that day, the day of the last
// flow out, which has no value; with days on which nothing was held; and a
// deposit into nothing, which the time-weighted return counts from the
// start of its day and the money-weighted return from its day, whose rates
// a year are each over their own spans, and which opens both spans on one
// day.
func annualCases() []rowCase {
	zero := func(deposit, end nytime.Date) valuation.ReturnsInput {
		values := []returns.Value{v("2025-01-01", 0)}
		if before := after(deposit, -1); before != "2025-01-01" {
			values = append(values, v(before, 0))
		}
		return inputOf(append(values, v(deposit, 1000), v(end, 1100)), []returns.Flow{f(deposit, 1000)})
	}
	return []rowCase{
		{
			"364 days",
			inputOf([]returns.Value{v("2025-01-01", 1000), v("2025-12-31", 1100)}, nil),
			"10, a year under_a_year (over 364 days: a rate a year needs 365 days or more); (2025-01-01, 2025-12-31], 364 days, 364 held",
			"10, a year under_a_year (over 364 days: a rate a year needs 365 days or more); (2025-01-01, 2025-12-31], 364 days",
		},
		{
			"365 days",
			inputOf([]returns.Value{v("2025-01-01", 1000), v("2026-01-01", 1100)}, nil),
			"10, a year 10; (2025-01-01, 2026-01-01], 365 days, 365 held",
			"10, a year 10; (2025-01-01, 2026-01-01], 365 days",
		},
		{
			"366 days",
			inputOf([]returns.Value{v("2025-01-01", 1000), v("2026-01-02", 1100)}, nil),
			"10, a year 9.971359; (2025-01-01, 2026-01-02], 366 days, 366 held",
			"10, a year 9.971359; (2025-01-01, 2026-01-02], 366 days",
		},
		{
			"an inception",
			inputOf([]returns.Value{v("2026-03-01", 0), v("2026-03-05", 0), v("2026-03-06", 1000), v("2026-03-10", 1010)},
				[]returns.Flow{f("2026-03-06", 1000)}),
			"1, a year under_a_year (over 5 days: a rate a year needs 365 days or more); (2026-03-05, 2026-03-10], 5 days, 5 held",
			"1, a year under_a_year (over 5 days, with the day of its first deposit: a rate a year needs 365 days or more); " +
				"(2026-03-06, 2026-03-10], 4 days",
		},
		{
			"a through",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", 1100), v("2026-03-03", 0), v("2026-03-04", 0)},
				[]returns.Flow{f("2026-03-03", -1100)}),
			"10, a year under_a_year (over 2 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-03], 2 days, 2 held",
			"10, a year under_a_year (over 2 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-03], 2 days",
		},
		{
			"a through on the day the value came to 0, with no flow",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-02", 500), v("2026-03-03", 0), v("2026-03-04", 0), v("2026-03-10", 0)},
				nil),
			"-100, a year under_a_year (over 2 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-03], 2 days, 2 held",
			"no_sign_change (the cash of the period, its start value put in, its flows and its end value taken out, is all of one sign, " +
				"so no rate fits it)",
		},
		{
			"a through on the day of the last flow out, which has no value",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-05", 0), v("2026-03-10", 0)}, []returns.Flow{f("2026-03-03", -50)}),
			"-95, a year under_a_year (over 2 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-03], 2 days, 2 held; " +
				"gap (2026-03-01, 2026-03-05]",
			"-95, a year under_a_year (over 2 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-03], 2 days",
		},
		// Emptied on the 101st day of 400, and nothing held from then until
		// a deposit on the 142nd: 40 days that a rate a year would count.
		{
			"nothing held on some days",
			inputOf([]returns.Value{
				v("2025-01-01", 1000), v("2025-04-11", 1100), v("2025-04-12", 0), v("2025-05-22", 0), v("2025-05-23", 500), v("2026-02-05", 550),
			}, []returns.Flow{f("2025-04-12", -1100), f("2025-05-23", 500)}),
			"21, a year held_nothing (it held nothing on 40 of its 400 days, which a rate a year would count); (2025-01-01, 2026-02-05], " +
				"400 days, 360 held",
			"29.264015, a year 26.393094; (2025-01-01, 2026-02-05], 400 days",
		},
		{
			"a deposit into nothing, a year from the eve",
			zero("2025-01-02", "2026-01-01"),
			"10, a year 10; (2025-01-01, 2026-01-01], 365 days, 365 held",
			"10, a year 10.028806; (2025-01-02, 2026-01-01], 364 days",
		},
		{
			"a deposit into nothing, a year from its day",
			zero("2025-01-02", "2026-01-02"),
			"10, a year 9.971359; (2025-01-01, 2026-01-02], 366 days, 366 held",
			"10, a year 10; (2025-01-02, 2026-01-02], 365 days",
		},
		{
			"a deposit into nothing, a day short of a year from the eve",
			zero("2025-01-02", "2025-12-31"),
			"10, a year under_a_year (over 364 days: a rate a year needs 365 days or more); (2025-01-01, 2025-12-31], 364 days, 364 held",
			"10, a year under_a_year (over 364 days, with the day of its first deposit: a rate a year needs 365 days or more); " +
				"(2025-01-02, 2025-12-31], 363 days",
		},
		{
			"a deposit into nothing on the 6th day",
			zero("2025-01-06", "2026-01-10"),
			"10, a year 9.858414; (2025-01-05, 2026-01-10], 370 days, 370 held",
			"10, a year 9.88641; (2025-01-06, 2026-01-10], 369 days",
		},
	}
}

// A rate a year is given only over 365 days or more of each measure's own
// span: a year is 365 days, so that 10% over 366 days is 9.971359% a year;
// a time-weighted return's span runs from its inception and to its
// through, and has no rate a year when nothing was held on some of its
// days; and a money-weighted return's runs from the first day of its
// cash, and counts that day when the period starts from 0.
func TestAnnual(t *testing.T) {
	t.Parallel()
	for _, tc := range annualCases() {
		rep := report(t, tc.in, nil)
		if got := twText(rep.Accounts[0].TWR); got != tc.tw {
			t.Errorf("%s: time-weighted:\n got %s\nwant %s", tc.name, got, tc.tw)
		}
		if got := mwText(rep.Accounts[0].MWR); got != tc.mw {
			t.Errorf("%s: money-weighted:\n got %s\nwant %s", tc.name, got, tc.mw)
		}
	}
}

// rootCases are cash that several rates fit: X-1's, from 100.00 held, and
// from a start of 0 the day before, whose roots are the same over a
// period a day longer; the same cash over under a year; and cash over
// three years whose last root compounds to past 1e7. X-1's withdrawal,
// which empties it, ends a run of days without a value, which is Large,
// so that it has no time-weighted return.
func rootCases() []rowCase {
	roots := "multiple_roots (2 rates fit the cash from the end of 2021-01-01 to the end of 2023-01-01, so the money-weighted return " +
		"is not one number); (2021-01-01, 2023-01-01], 730 days; roots [21 44], a year [10 20]"
	return []rowCase{
		{
			"X-1",
			inputOf([]returns.Value{v("2021-01-01", 100), v("2022-01-01", 0), v("2023-01-01", 0)},
				[]returns.Flow{f("2022-01-01", -230), f("2023-01-01", 132)}),
			largeGap("the days between 2021-01-01 and 2022-01-01 have no value, and they, or 2022-01-01, hold",
				"-account A1 -from 2021-01-01 -to 2022-01-01") +
				"; gap (2021-01-01, 2022-01-01] large",
			roots,
		},
		{
			"X-1 from 0",
			inputOf([]returns.Value{v("2020-12-31", 0), v("2021-01-01", 100), v("2022-01-01", 0), v("2023-01-01", 0)},
				[]returns.Flow{f("2021-01-01", 100), f("2022-01-01", -230), f("2023-01-01", 132)}),
			largeGap("the days between 2021-01-01 and 2022-01-01 have no value, and they, or 2022-01-01, hold",
				"-account A1 -from 2021-01-01 -to 2022-01-01") +
				"; gap (2021-01-01, 2022-01-01] large",
			roots,
		},
		{
			"X-1 over 118 days",
			inputOf([]returns.Value{v("2021-01-01", 100), v("2021-03-01", 0), v("2021-04-29", 0)},
				[]returns.Flow{f("2021-03-01", -230), f("2021-04-29", 132)}),
			largeGap("the days between 2021-01-01 and 2021-03-01 have no value, and they, or 2021-03-01, hold",
				"-account A1 -from 2021-01-01 -to 2021-03-01") +
				"; gap (2021-01-01, 2021-03-01] large",
			"multiple_roots (2 rates fit the cash from the end of 2021-01-01 to the end of 2021-04-29, so the money-weighted return " +
				"is not one number); (2021-01-01, 2021-04-29], 118 days; roots [21 44], a year []",
		},
		{
			"three years",
			inputOf([]returns.Value{v("2021-01-01", 1000), v("2021-01-02", 0), v("2022-01-02", 1000), v("2024-01-01", 1150)},
				[]returns.Flow{f("2021-01-02", -1025), f("2022-01-02", 1000)}),
			"17.875, a year held_nothing (it held nothing on 364 of its 1095 days, which a rate a year would count); " +
				"(2021-01-01, 2024-01-01], 1095 days, 731 held",
			"multiple_roots (3 rates fit the cash from the end of 2021-01-01 to the end of 2024-01-01, so the money-weighted return " +
				"is not one number); (2021-01-01, 2024-01-01], 1095 days; roots [], a year []",
		},
	}
}

// Of cash that several rates fit, the money-weighted return has none, and
// gives the days of its cash and the rates: each compounded over those
// days, and a year when its span allows a rate a year, both only when every
// figure of them is under 1e7; and its text holds no figure.
func TestMultipleRoots(t *testing.T) {
	t.Parallel()
	for _, tc := range rootCases() {
		rep := report(t, tc.in, nil)
		if got := twText(rep.Accounts[0].TWR); got != tc.tw {
			t.Errorf("%s: time-weighted:\n got %s\nwant %s", tc.name, got, tc.tw)
		}
		if got := mwText(rep.Accounts[0].MWR); got != tc.mw {
			t.Errorf("%s: money-weighted:\n got %s\nwant %s", tc.name, got, tc.mw)
		}
	}
}

// largeGap returns what twText writes of the none of A1's time-weighted
// return, large_gap, whose runs say the days of its Large runs and that
// they, or the days of the values after them, hold a flow, and whose
// command of values names args.
func largeGap(runs, args string) string {
	return "large_gap (" + runs + " a flow of 10% or more of the capital, across which Modified Dietz may be far from the true " +
		"time-weighted return, so a value is needed on them; schwabtx values " + args + " -gaps says what fills them)"
}

// gapCases are runs of days without a value: one that holds a flow of
// 9.9% of the run's capital, and one of 10.0%; one that holds no flow;
// one with a flow too little to be large in a period of a year, and one
// that is large; a run that is large after one that is not, and one
// before one that is not; two, three and four large runs; two large runs
// after one that is not, and four between two that are not, whose text
// names the large runs alone; and the research's MD-C, 1,000.00 held for
// 29 days, then 100,000.00 put in on the 30th, a day that earns 0.495%.
func gapCases() []rowCase {
	return []rowCase{
		{
			"a flow of 9.9%",
			inputOf([]returns.Value{v("2026-03-01", 901), v("2026-03-04", 1010)}, []returns.Flow{f("2026-03-02", 99)}),
			"1, a year under_a_year (over 3 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-04], 3 days, 3 held; " +
				"gap (2026-03-01, 2026-03-04]",
			"1.034247, a year under_a_year (over 3 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-04], 3 days",
		},
		{
			"a flow of 10.0%",
			inputOf([]returns.Value{v("2026-03-01", 900), v("2026-03-04", 1010)}, []returns.Flow{f("2026-03-02", 100)}),
			largeGap("the days between 2026-03-01 and 2026-03-04 have no value, and they, or 2026-03-04, hold",
				"-account A1 -from 2026-03-01 -to 2026-03-04") +
				"; gap (2026-03-01, 2026-03-04] large",
			"1.034605, a year under_a_year (over 3 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-04], 3 days",
		},
		{
			"no flow",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1010)}, nil),
			"1, a year under_a_year (over 3 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-04], 3 days, 3 held",
			"1, a year under_a_year (over 3 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-04], 3 days",
		},
		{
			"a year",
			inputOf([]returns.Value{v("2025-01-01", 1000), v("2025-01-04", 1060), v("2026-01-01", 1166)}, []returns.Flow{f("2025-01-02", 50)}),
			"11.047619, a year 11.047619; (2025-01-01, 2026-01-01], 365 days, 365 held; gap (2025-01-01, 2025-01-04]",
			"11.049137, a year 11.049137; (2025-01-01, 2026-01-01], 365 days",
		},
		{
			"a year, large",
			inputOf([]returns.Value{v("2025-01-01", 900), v("2025-01-04", 1010), v("2026-01-01", 1111)}, []returns.Flow{f("2025-01-02", 100)}),
			largeGap("the days between 2025-01-01 and 2025-01-04 have no value, and they, or 2025-01-04, hold",
				"-account A1 -from 2025-01-01 -to 2025-01-04") +
				"; gap (2025-01-01, 2025-01-04] large",
			"11.103204, a year 11.103204; (2025-01-01, 2026-01-01], 365 days",
		},
		{
			"a large run after one that is not",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1050), v("2026-03-08", 2200)},
				[]returns.Flow{f("2026-03-02", 30), f("2026-03-06", 1100)}),
			largeGap("the days between 2026-03-04 and 2026-03-08 have no value, and they, or 2026-03-08, hold",
				"-account A1 -from 2026-03-04 -to 2026-03-08") +
				"; gap (2026-03-01, 2026-03-04]; gap (2026-03-04, 2026-03-08] large",
			"5.246641, a year under_a_year (over 7 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-08], 7 days",
		},
		{
			"two large runs",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1600), v("2026-03-07", 2700)},
				[]returns.Flow{f("2026-03-02", 500), f("2026-03-05", 1000)}),
			largeGap("the days between 2026-03-01 and 2026-03-04 and between 2026-03-04 and 2026-03-07 have no value, "+
				"and each run, or the day of the value after it, holds",
				"-account A1 -from 2026-03-01 -to 2026-03-07") + "; gap (2026-03-01, 2026-03-04] large; gap (2026-03-04, 2026-03-07] large",
			"11.533276, a year under_a_year (over 6 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-07], 6 days",
		},
		{
			"three large runs",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1600), v("2026-03-07", 2700), v("2026-03-10", 4800)},
				[]returns.Flow{f("2026-03-02", 500), f("2026-03-05", 1000), f("2026-03-08", 2000)}),
			largeGap("the days between 2026-03-01 and 2026-03-04, between 2026-03-04 and 2026-03-07 and between 2026-03-07 and 2026-03-10 "+
				"have no value, and each run, or the day of the value after it, holds", "-account A1 -from 2026-03-01 -to 2026-03-10") +
				"; gap (2026-03-01, 2026-03-04] large; gap (2026-03-04, 2026-03-07] large; gap (2026-03-07, 2026-03-10] large",
			"12.464201, a year under_a_year (over 9 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-10], 9 days",
		},
		{
			"four large runs",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1600), v("2026-03-07", 2700), v("2026-03-10", 4800), v("2026-03-13", 9000)},
				[]returns.Flow{f("2026-03-02", 500), f("2026-03-05", 1000), f("2026-03-08", 2000), f("2026-03-11", 4000)}),
			largeGap("4 runs of days, from 2026-03-01 to 2026-03-13, have no value, and each, or the day of the value after it, holds",
				"-account A1 -from 2026-03-01 -to 2026-03-13") +
				"; gap (2026-03-01, 2026-03-04] large; gap (2026-03-04, 2026-03-07] large; gap (2026-03-07, 2026-03-10] large; " +
				"gap (2026-03-10, 2026-03-13] large",
			"14.126287, a year under_a_year (over 12 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-13], 12 days",
		},
		{
			"a large run before one that is not",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1600), v("2026-03-08", 1650)},
				[]returns.Flow{f("2026-03-02", 500), f("2026-03-06", 30)}),
			largeGap("the days between 2026-03-01 and 2026-03-04 have no value, and they, or 2026-03-04, hold",
				"-account A1 -from 2026-03-01 -to 2026-03-04") +
				"; gap (2026-03-01, 2026-03-04] large; gap (2026-03-04, 2026-03-08]",
			"8.365777, a year under_a_year (over 7 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-08], 7 days",
		},
		{
			"two large runs after one that is not",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1050), v("2026-03-07", 1600), v("2026-03-10", 2700)},
				[]returns.Flow{f("2026-03-02", 30), f("2026-03-05", 500), f("2026-03-08", 1000)}),
			largeGap("the days between 2026-03-04 and 2026-03-07 and between 2026-03-07 and 2026-03-10 have no value, "+
				"and each run, or the day of the value after it, holds",
				"-account A1 -from 2026-03-04 -to 2026-03-10") +
				"; gap (2026-03-01, 2026-03-04]; gap (2026-03-04, 2026-03-07] large; gap (2026-03-07, 2026-03-10] large",
			"11.252389, a year under_a_year (over 9 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-10], 9 days",
		},
		{
			"four large runs between two that are not",
			inputOf([]returns.Value{
				v("2026-03-01", 1000), v("2026-03-04", 1050), v("2026-03-07", 1600), v("2026-03-10", 2700), v("2026-03-13", 4800),
				v("2026-03-16", 9000), v("2026-03-19", 9200),
			}, []returns.Flow{
				f("2026-03-02", 30), f("2026-03-05", 500), f("2026-03-08", 1000), f("2026-03-11", 2000), f("2026-03-14", 4000), f("2026-03-17", 100),
			}),
			largeGap("4 runs of days, from 2026-03-04 to 2026-03-16, have no value, and each, or the day of the value after it, holds",
				"-account A1 -from 2026-03-04 -to 2026-03-16") +
				"; gap (2026-03-01, 2026-03-04]; gap (2026-03-04, 2026-03-07] large; gap (2026-03-07, 2026-03-10] large; " +
				"gap (2026-03-10, 2026-03-13] large; gap (2026-03-13, 2026-03-16] large; gap (2026-03-16, 2026-03-19]",
			"14.505862, a year under_a_year (over 18 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-19], 18 days",
		},
		{
			"MD-C",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-31", 101499.95)}, []returns.Flow{f("2026-03-31", 100000)}),
			largeGap("the days between 2026-03-01 and 2026-03-31 have no value, and they, or 2026-03-31, hold",
				"-account A1 -from 2026-03-01 -to 2026-03-31") +
				"; gap (2026-03-01, 2026-03-31] large",
			"49.995, a year under_a_year (over 30 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-31], 30 days",
		},
	}
}

// A time-weighted return that bridges a run of days without a value that
// holds a flow gives the run in its gaps, Large when the flow is 10% of
// the run's capital or more, as the engine tests it, and is approximate,
// as its rate a year is when it has one; a run without a flow leaves it
// exact. One that bridges a Large run has no number, large_gap, even
// beside runs that are not large, before them or after them, and keeps
// every run in its gaps; its text names the days of each Large run alone,
// up to three, and past three how many Large runs there are, from the
// first Large run's first day to the last one's last, and the command of
// values over the same days. The money-weighted return keeps its figure
// whatever the runs.
func TestGaps(t *testing.T) {
	t.Parallel()
	for _, tc := range gapCases() {
		rep := report(t, tc.in, nil)
		tw := rep.Accounts[0].TWR
		if got := twText(tw); got != tc.tw {
			t.Errorf("%s: time-weighted:\n got %s\nwant %s", tc.name, got, tc.tw)
		}
		if got := mwText(rep.Accounts[0].MWR); got != tc.mw {
			t.Errorf("%s: money-weighted:\n got %s\nwant %s", tc.name, got, tc.mw)
		}
		if tw.Approximate() != (strings.Contains(tc.tw, "gap") && !strings.Contains(tc.tw, "large")) {
			t.Errorf("%s: approximate is %v", tc.name, tw.Approximate())
		}
	}
}

// A time-weighted return that would bridge a Large run of days without a
// value has no number, large_gap, for the account and for the total, while
// the math still runs on the input, which nothing refuses, and the
// money-weighted return keeps its figure: of the research's MD-C, 1,000.00
// held for 29 days, then 100,000.00 put in on the 30th, a day that earns
// 0.495%, the engine bridges the run to 11.537308% against a true 0.495%,
// and the money-weighted return is 49.995%. The text names the run's days,
// says that they, or 2026-03-31, the day of the value after them, hold a
// flow of 10% or more of the capital, since the deposit falls on that day
// and on none of the run's, says that a value is needed on them, and names
// the command of values that says what fills them: of an account's row with
// its ref, and of the total's with the set's refs only when the set was
// narrowed. A loss of more than all over a Large run, which no chain of
// valued days makes while no value is below 0, is that of the one rate that
// bridges the run: the engine gives lost_all, with the run last in its
// gaps, and perf large_gap, its gaps kept, as of 1,000.00 to which
// 100,000.00 is put in on the 29th day and which is worth 90,000.00 on the
// 30th, a gain of -11,000.00 that Modified Dietz makes a loss of 143.48%.
// The engine stops at that loss, so that a Large run after it, of 50,000.00
// more put in, is in neither perf's text nor its gaps until the first run's
// days have a value, and then is named, while the money-weighted return, of
// the same ends and flows, is the same either way. A loss of more than all
// on a valued day after a Large run, which a value below 0 makes, keeps
// lost_all, as the engine's other causes keep theirs. And large_gap comes
// before the check of a figure's range, of a run whose Large deposit makes
// the bridged figure past 1e7.
func TestLargeGap(t *testing.T) {
	var engine []returns.TWR
	tw, mw := spy(t, func(values []returns.Value, flows []returns.Flow) (returns.TWR, error) {
		r, err := returns.TimeWeighted(values, flows)
		engine = append(engine, r)
		return r, err
	}, nil)
	mdc := inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-31", 101499.95)}, []returns.Flow{f("2026-03-31", 100000)})
	rep := report(t, mdc, nil)
	text := "the days between 2026-03-01 and 2026-03-31 have no value, and they, or 2026-03-31, hold a flow of 10%% or more of the " +
		"capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx " +
		"values %s-from 2026-03-01 -to 2026-03-31 -gaps says what fills them"
	for _, c := range []struct {
		r    Result
		args string
	}{{rep.Accounts[0], "-account A1 "}, {rep.Total, ""}} {
		want := Why{LargeGap, fmt.Sprintf(text, c.args)}
		got := c.r.TWR
		if got.None == nil || *got.None != want || got.Cumulative != nil || got.Annual != nil || got.Approximate() ||
			!reflect.DeepEqual(got.Gaps, []returns.Gap{{From: "2026-03-01", To: "2026-03-31", Large: true}}) {
			t.Errorf("MD-C, %s's time-weighted return: %s, want large_gap (%s), with its gap", ref(c.r.AccountID), twText(got), want.Text)
		}
		if got := mwText(c.r.MWR); got != "49.995, a year under_a_year (over 30 days: a rate a year needs 365 days or more); "+
			"(2026-03-01, 2026-03-31], 30 days" {
			t.Errorf("MD-C, %s's money-weighted return: %s", ref(c.r.AccountID), got)
		}
	}
	if *tw != 2 || *mw != 2 || len(engine) != 2 || pct(engine[0].Return) != "11.537308" || !engine[0].Gaps[0].Large {
		t.Errorf("MD-C: the math ran %d and %d times, want 2 and 2, and gave %+v", *tw, *mw, engine)
	}

	// Of a set that -account chose, the total's command names its accounts.
	p := asked("2026-03-01", "2026-03-31")
	p.Narrowed = true
	rep, err := of(context.Background(), &inputs{of: map[int64]valuation.ReturnsInput{1: mdc, 3: mdc, 0: mdc}},
		[]account{{1, label}, {3, "Schwab ...003"}}, p)
	if err != nil {
		t.Fatal(err)
	}
	for i, args := range []string{"-account A1 ", "-account A3 ", "-account A1,A3 "} {
		r := append(slices.Clone(rep.Accounts), rep.Total)[i]
		check(t, r)
		if got, want := r.TWR.None, (Why{LargeGap, fmt.Sprintf(text, args)}); got == nil || *got != want {
			t.Errorf("narrowed, %s's time-weighted return: %s, want large_gap (%s)", ref(r.AccountID), twText(r.TWR), want.Text)
		}
	}

	// twoRuns are the flows of a loss of more than all over a Large run
	// before another Large run, and twoRunsMW its money-weighted return,
	// which needs no value between the period's ends.
	twoRuns := []returns.Flow{f("2026-03-30", 100000), f("2026-04-05", 50000)}
	twoRunsMW := "-2.847552, a year under_a_year (over 40 days: a rate a year needs 365 days or more); (2026-03-01, 2026-04-10], 40 days"
	for _, c := range []rowCase{
		{
			"a loss of more than all over a Large run before another Large run",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-31", 90000), v("2026-04-10", 150000)}, twoRuns),
			largeGap("the days between 2026-03-01 and 2026-03-31 have no value, and they, or 2026-03-31, hold",
				"-account A1 -from 2026-03-01 -to 2026-03-31") +
				"; gap (2026-03-01, 2026-03-31] large",
			twoRunsMW,
		},
		{
			"a loss of more than all over a Large run, to the last flow out",
			inputOf([]returns.Value{v("2026-03-01", 100), v("2026-03-20", 0)},
				[]returns.Flow{f("2026-03-02", -50), f("2026-03-06", 200), f("2026-03-07", -10)}),
			largeGap("the days between 2026-03-01 and 2026-03-20 have no value, and they, or 2026-03-20, hold",
				"-account A1 -from 2026-03-01 -to 2026-03-20") +
				"; gap (2026-03-01, 2026-03-20] large",
			"-99.999998, a year under_a_year (over 6 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-07], 6 days",
		},
		{
			"a large deposit that Modified Dietz makes a loss of more than all",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-31", 90000)}, []returns.Flow{f("2026-03-30", 100000)}),
			largeGap("the days between 2026-03-01 and 2026-03-31 have no value, and they, or 2026-03-31, hold",
				"-account A1 -from 2026-03-01 -to 2026-03-31") +
				"; gap (2026-03-01, 2026-03-31] large",
			"-95.819559, a year under_a_year (over 30 days: a rate a year needs 365 days or more); (2026-03-01, 2026-03-31], 30 days",
		},
		{
			"a loss of more than all on a valued day after a Large run",
			inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-04", 1600), v("2026-03-05", -50)}, []returns.Flow{f("2026-03-02", 500)}),
			"lost_all (from the end of 2026-03-04 to the end of 2026-03-05 the portfolio lost more than all of its capital, so the " +
				"time-weighted return has no meaning)",
			"no_sign_change (the cash of the period, its start value put in, its flows and its end value taken out, is all of one sign, so no " +
				"rate fits it)",
		},
	} {
		engine = nil
		rep := report(t, c.in, nil)
		for _, r := range []Result{rep.Accounts[0], rep.Total} {
			want := c.tw
			if r.AccountID == 0 {
				want = strings.Replace(want, "-account A1 ", "", 1)
			}
			if got := twText(r.TWR); got != want {
				t.Errorf("%s: %s's time-weighted return:\n got %s\nwant %s", c.name, ref(r.AccountID), got, want)
			}
			if got := mwText(r.MWR); got != c.mw {
				t.Errorf("%s: %s's money-weighted return:\n got %s\nwant %s", c.name, ref(r.AccountID), got, c.mw)
			}
		}
		if len(engine) != 2 || engine[0].Cause != returns.LostAll || !slices.ContainsFunc(engine[0].Gaps, func(g returns.Gap) bool { return g.Large }) {
			t.Errorf("%s: the engine gave %+v, want lost_all with a Large gap", c.name, engine)
		}
	}

	// The engine stops at the loss over the first of two Large runs, so that
	// the second is named once the days of the first have a value: 1,000.00
	// to 2026-03-29, 101,000.00 on 2026-03-30 and 90,000.00 on 2026-03-31.
	// The engine then gives a figure, which bridges the second run, and perf
	// large_gap, which names it; the money-weighted return is the same.
	var filled []returns.Value
	for d := 1; d <= 29; d++ {
		filled = append(filled, v(nytime.Date(fmt.Sprintf("2026-03-%02d", d)), 1000))
	}
	filled = append(filled, v("2026-03-30", 101000), v("2026-03-31", 90000), v("2026-04-10", 150000))
	engine = nil
	rep = report(t, inputOf(filled, twoRuns), nil)
	want := largeGap("the days between 2026-03-31 and 2026-04-10 have no value, and they, or 2026-04-10, hold",
		"-account A1 -from 2026-03-31 -to 2026-04-10") +
		"; gap (2026-03-31, 2026-04-10] large"
	if got := twText(rep.Accounts[0].TWR); got != want || len(engine) == 0 || engine[0].Cause != "" {
		t.Errorf("the first of two Large runs valued: time-weighted return:\n got %s\nwant %s\nfrom the engine's %+v", got, want, engine)
	}
	if got := mwText(rep.Accounts[0].MWR); got != twoRunsMW {
		t.Errorf("the first of two Large runs valued: money-weighted return:\n got %s\nwant %s", got, twoRunsMW)
	}

	engine = nil
	past := inputOf([]returns.Value{v("2021-01-01", 0.01), v("2021-01-03", 300000)}, []returns.Flow{f("2021-01-02", 0.01)})
	rep = report(t, past, nil)
	if got := rep.Accounts[0].TWR; got.None == nil || got.None.Code != LargeGap || len(engine) == 0 || inRange(engine[0].Return) {
		t.Errorf("a Large run whose bridged figure is past 1e7: %s, from the engine's %+v", twText(got), engine)
	}
}

// Of works out each account's row in the series' order, and the total's
// from what the series gives of account 0, each over the period; checks
// its context before each row; returns an error, and no report, on an
// input that nothing refuses but whose values do not run from the
// period's first day to its last, whatever its gain, or over a period of
// one day are not that day's one value, or that the math fails on, and on
// a period outside the series; gives the total an answer while its
// accounts are refused, as an internal flow of shares that the series
// cannot value leaves them; and takes each row's notes from its first and
// last days, the total's from its accounts', each code and text once.
func TestOfRows(t *testing.T) {
	t.Parallel()
	p := asked("2026-03-01", "2026-03-10")
	good := inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-10", 1100)}, nil)
	set := []account{{3, "Schwab ...003"}, {1, label}, {2, "Schwab ...002"}}
	src := &inputs{of: map[int64]valuation.ReturnsInput{1: good, 2: good, 3: good, 0: good}}
	rep, err := of(context.Background(), src, set, p)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, r := range rep.Accounts {
		ids = append(ids, r.AccountID)
	}
	want := []string{"A3 2026-03-01 2026-03-10", "A1 2026-03-01 2026-03-10", "A2 2026-03-01 2026-03-10", "A0 2026-03-01 2026-03-10"}
	if !slices.Equal(ids, []int64{3, 1, 2}) || !slices.Equal(src.asked, want) || rep.Total.AccountID != 0 || rep.Total.Label != "total" ||
		rep.Accounts[0].Label != "Schwab ...003" || rep.Period != p {
		t.Errorf("rows %v, asked %v, total %d %q, first %q, period %+v", ids, src.asked, rep.Total.AccountID, rep.Total.Label,
			rep.Accounts[0].Label, rep.Period)
	}

	ctx, cancel := context.WithCancel(context.Background())
	src = &inputs{of: src.of, after: cancel}
	if _, err := of(ctx, src, set, p); !errors.Is(err, context.Canceled) || len(src.asked) != 1 {
		t.Errorf("canceled after the first row: %v, asked %v", err, src.asked)
	}
	src = &inputs{of: src.of}
	if _, err := of(ctx, src, set, p); !errors.Is(err, context.Canceled) || len(src.asked) != 0 {
		t.Errorf("canceled before: %v, asked %v", err, src.asked)
	}

	// Each case is of p, or of day, a period of one day, over which the
	// rows of the other accounts, and the total's, are fine.
	day := asked("2026-03-10", "2026-03-10")
	fine := map[Period]valuation.ReturnsInput{p: good, day: inputOf([]returns.Value{v("2026-03-10", 1100)}, nil)}
	late := inputOf([]returns.Value{v("2026-03-02", 1000), v("2026-03-10", 1100)}, nil)
	early := inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-09", 1100)}, nil)
	lateTooLarge := late
	lateTooLarge.GainCents = nil
	one := inputOf([]returns.Value{v("2026-03-01", 1000)}, nil)
	unordered := inputOf([]returns.Value{v("2026-03-01", 1000), v("2026-03-06", 1050), v("2026-03-05", 1040), v("2026-03-10", 1100)}, nil)
	none := inputOf([]returns.Value{v("2026-03-10", 1100)}, nil)
	none.Values = nil
	before := inputOf([]returns.Value{v("2026-03-09", 1100)}, nil)
	twice := inputOf([]returns.Value{v("2026-03-10", 1100), v("2026-03-10", 1100)}, nil)
	for _, tc := range []struct {
		name string
		in   valuation.ReturnsInput
		id   int64
		p    Period
		want string
	}{
		{"the first value after From", late, 2, p, `perf: A2 from 2026-03-01 to 2026-03-10: nothing refuses the return, but it has 2 values, from "2026-03-02" to "2026-03-10"`},
		{"the last value before To", early, 0, p, `perf: the total from 2026-03-01 to 2026-03-10: nothing refuses the return, but it has 2 values, from "2026-03-01" to "2026-03-09"`},
		{"the first value after From, of a gain that does not fit in cents", lateTooLarge, 1, p, `perf: A1 from 2026-03-01 to 2026-03-10: nothing refuses the return, but it has 2 values, from "2026-03-02" to "2026-03-10"`},
		{"one value", one, 1, p, `perf: A1 from 2026-03-01 to 2026-03-10: nothing refuses the return, but it has 1 value, from "2026-03-01" to "2026-03-01"`},
		{"values out of order", unordered, 3, p, "perf: A3 from 2026-03-01 to 2026-03-10: the values are not by day: 2026-03-05 comes after 2026-03-06"},
		{"one day, no value", none, 2, day, `perf: A2 from 2026-03-10 to 2026-03-10: nothing refuses the return, but it has 0 values, from "" to ""`},
		{"one day, a value on the day before", before, 0, day, `perf: the total from 2026-03-10 to 2026-03-10: nothing refuses the return, but it has 1 value, from "2026-03-09" to "2026-03-09"`},
		{"one day, two values on it", twice, 1, day, `perf: A1 from 2026-03-10 to 2026-03-10: nothing refuses the return, but it has 2 values, from "2026-03-10" to "2026-03-10"`},
	} {
		inputs := &inputs{of: map[int64]valuation.ReturnsInput{1: fine[tc.p], 2: fine[tc.p], 3: fine[tc.p], 0: fine[tc.p]}}
		inputs.of[tc.id] = tc.in
		if rep, err := of(context.Background(), inputs, set, tc.p); err == nil || err.Error() != tc.want || rep.Accounts != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}

	// Both accounts are refused for a journal of shares between them that
	// the series cannot value, which is no flow of the total.
	unvalued := good
	unvalued.Refused, unvalued.GainCents = []valuation.Refusal{{Code: "flow_unvalued"}}, nil
	two := []account{{1, label}, {2, "Schwab ...002"}}
	rep, err = of(context.Background(), &inputs{of: map[int64]valuation.ReturnsInput{1: unvalued, 2: unvalued, 0: good}}, two, p)
	if err != nil || rep.Accounts[0].TWR.None == nil || rep.Accounts[1].MWR.None == nil || rep.Total.TWR.Cumulative == nil ||
		rep.Total.MWR.Cumulative == nil {
		t.Errorf("accounts refused, the total answered: %v, %+v", err, rep)
	}

	// A1 and A2 both rest on one close read before Schwab settled it at the
	// start; and at the end A1 on an unconfirmed snapshot and VTI's close,
	// and A2 on AAPL's close and VTI's: a code of two texts is kept for
	// each, within a row and across the accounts, and one note once.
	provisional := valuation.Reason{Code: "close_provisional", IDs: []string{"VTI"}, Refs: []string{"P1"}, Text: "VTI's close may yet change"}
	sided := valuation.Reason{Code: "one_sided", Text: "reached from one side"}
	unconfirmed := valuation.Reason{Code: "unconfirmed", Refs: []string{"S5"}, Text: "S5 was fetched before the end of 2026-03-10"}
	later := valuation.Reason{Code: "close_provisional", IDs: []string{"AAPL"}, Refs: []string{"P2"}, Text: "AAPL's close may yet change"}
	a1, a2 := good, good
	a1.Start.Notes, a1.End.Notes = []valuation.Reason{sided, provisional}, []valuation.Reason{unconfirmed, provisional}
	a2.Start.Notes, a2.End.Notes = []valuation.Reason{provisional}, []valuation.Reason{later, sided, provisional}
	rep, err = of(context.Background(), &inputs{of: map[int64]valuation.ReturnsInput{1: a1, 2: a2, 0: good}}, two, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		got, wants []valuation.Reason
	}{
		{"A1's start", rep.Accounts[0].StartNotes, []valuation.Reason{provisional}},
		{"A1's end", rep.Accounts[0].EndNotes, []valuation.Reason{unconfirmed, provisional}},
		{"A2's start", rep.Accounts[1].StartNotes, []valuation.Reason{provisional}},
		{"A2's end", rep.Accounts[1].EndNotes, []valuation.Reason{later, provisional}},
		{"the total's start", rep.Total.StartNotes, []valuation.Reason{provisional}},
		{"the total's end", rep.Total.EndNotes, []valuation.Reason{unconfirmed, provisional, later}},
	} {
		if !reflect.DeepEqual(tc.got, tc.wants) {
			t.Errorf("%s: %+v, want %+v", tc.name, tc.got, tc.wants)
		}
	}
}

// Of reads a series as the source of its rows, in the order of its
// accounts, and refuses a period that is not within it.
func TestOfSeries(t *testing.T) {
	t.Parallel()
	days := func(cents ...int64) []valuation.Day {
		var out []valuation.Day
		for i, c := range cents {
			out = append(out, valuation.Day{Day: after("2026-03-01", i), Mark: valuation.Exact, Cents: new(c), Covered: true})
		}
		return out
	}
	s := &valuation.Series{
		From: "2026-03-01", To: "2026-03-03",
		Accounts: []valuation.AccountSeries{
			{AccountID: 2, Label: "Schwab ...002", Days: days(100000, 101000, 102000)},
			{AccountID: 1, Label: label, Days: days(50000, 50000, 51000)},
		},
		Total: days(150000, 151000, 153000),
	}
	rep, err := Of(context.Background(), s, asked("2026-03-01", "2026-03-03"))
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%s %s %s; %s %s %s; %s %s", ref(rep.Accounts[0].AccountID), rep.Accounts[0].Label, pct(*rep.Accounts[0].TWR.Cumulative),
		ref(rep.Accounts[1].AccountID), rep.Accounts[1].Label, pct(*rep.Accounts[1].TWR.Cumulative), rep.Total.Label, pct(*rep.Total.TWR.Cumulative))
	if want := "A2 Schwab ...002 2; A1 Schwab ...001 2; total 2"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, p := range []Period{
		asked("2026-02-28", "2026-03-03"),
		asked("2026-03-01", "2026-03-04"),
		asked("2026-03-03", "2026-03-02"),
		asked("2026-03-01", "2026-3-03"),
		{},
	} {
		if _, err := Of(context.Background(), s, p); err == nil {
			t.Errorf("the period from %q to %q of a series from 2026-03-01 to 2026-03-03 gives no error", p.From, p.To)
		}
	}
}

// No text that perf composes, of any case of these tests or of any
// period's line, holds a run of 8 ASCII digits or more, as a date written
// without its dashes or an account number is, a $, a label, or schwabtx
// perf; the check finds each of them. It does not hold that the texts
// keep their dates under mask.Text, which masks a date: they are stored
// text, which the MCP server masks as such.
func TestTextsHoldNoNumber(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"from 20261110", "lost $5", "Schwab ...135 lost", "run schwabtx perf -from 2026-11-09"} {
		if textBreaks(bad) == "" {
			t.Errorf("%q passes the check", bad)
		}
	}
	var texts []string
	for _, tc := range slices.Concat(causeCases(), annualCases(), rootCases(), gapCases()) {
		rep := report(t, tc.in, nil)
		for _, w := range []*Why{rep.Total.TWR.None, rep.Total.TWR.AnnualNone, rep.Total.MWR.None, rep.Total.MWR.AnnualNone} {
			if w != nil {
				texts = append(texts, w.Text)
			}
		}
	}
	for _, tc := range noDaysCases() {
		texts = append(texts, noDaysWhy(tc.p, []string{"A1", "A3"}).Text)
	}
	for _, tc := range periodCases() {
		texts = append(texts, PeriodOf(tc.series, tc.ask).Line())
	}
	// The longest span that a day holds.
	texts = append(texts, underAYearText(3652058, true), heldNothingText(3652057, 3652058), multipleRootsText(3, "0001-01-01", "9999-12-31"))
	for _, text := range texts {
		if why := textBreaks(text); why != "" {
			t.Errorf("%q %s", text, why)
		}
	}
	if len(texts) < 40 {
		t.Errorf("only %d texts", len(texts))
	}
}

// after returns the day n days after d.
func after(d nytime.Date, n int) nytime.Date {
	t, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		panic(err)
	}
	return nytime.Date(t.AddDate(0, 0, n).Format(time.DateOnly))
}
