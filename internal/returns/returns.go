// Package returns computes the returns of a portfolio or an account from
// its values and its external cash flows: the time-weighted return, daily
// and chain-linked, bridged by Modified Dietz where values are missing;
// the money-weighted return, the XIRR; and their annualized rates. It
// knows nothing of where the values and flows come from.
//
// A period is (S, E], as Portfolio Performance takes it: the value at the
// end of day S holds every flow of that day, and flows of days after S, up
// to and with E, are the period's. Flows are counted as Portfolio
// Performance counts them, so that the figures agree with its: a flow in
// for the whole of its day, a flow out from its end, the two not netted.
// Where a figure has no meaning, as a return on nothing, the result says
// why, in words and as a code, and gives no number.
package returns

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A Value is what the portfolio is worth at the end of a day, in dollars.
type Value struct {
	Day    nytime.Date
	Amount float64
}

// A Flow is an external cash flow of a day, in dollars: positive into the
// portfolio, as a deposit, negative out of it, as a withdrawal. Income,
// fees and taxes are no flows: they are part of the return.
type Flow struct {
	Day    nytime.Date
	Amount float64
}

// largeFlow is how large a flow on a run of unvalued days, or on the day
// of the value after it, must be against the run's average capital for the
// run to be flagged: GIPS asks for a value at every large flow, and leaves
// "large" to the firm.
const largeFlow = 0.10

// A TWR is a time-weighted return over a period.
type TWR struct {
	// From and To are the period's ends, (From, To].
	From, To nytime.Date
	// Return is the cumulative return, 0.05 for 5%; meaningless when
	// Undefined is set.
	Return float64
	// Inception is the first day from which the portfolio held anything,
	// when after From, and Through the last day it held anything, when
	// that is before To: the return is over (Inception or From, Through or
	// To]. Held is how many days of that span the return counts: fewer
	// when the portfolio held nothing on some of them. Counted are the runs
	// of those days that it counts, by day: the first starts on Inception or
	// From and the last ends on Through or To, a run that starts where the
	// one before it ends is joined to it, and their days add up to Held. All
	// four are unset when Undefined is set.
	Inception nytime.Date
	Through   nytime.Date
	Held      int
	Counted   []Span
	// Gaps are the runs of days without a value that Modified Dietz
	// bridges, because a flow fell on their days or on the day of the value
	// after them, which makes the return approximate. When there is no
	// return, they are the runs before the sub-period that has none, and,
	// when it lost more than all and is in such a run, that run, last.
	Gaps []Gap
	// Undefined says why there is no return, "" when there is one, and
	// UndefinedOn the day it ends on.
	Undefined   string
	UndefinedOn nytime.Date
	// Cause is Undefined's code: NoCapital, LostAll or NothingHeld, ""
	// when there is a return. UndefinedFrom and UndefinedTo are the first
	// and the last day of the sub-period that has no return, as Undefined
	// names them, and the period's From and To when nothing was held.
	// UndefinedOn is the day of the value that ends the run of days the
	// sub-period is in, which is later than UndefinedTo when the run ends
	// with nothing after a last flow out.
	Cause                      string
	UndefinedFrom, UndefinedTo nytime.Date
}

// A Span is a run of days, (From, To].
type Span struct{ From, To nytime.Date }

// A Gap is a run of days without a value that TimeWeighted bridges by
// Modified Dietz, because a flow fell in the run or on the day of the value
// after it, as (From, To]: To is the day of the value after the run, whose
// flows the Gap holds, and From the day of the value before the run, or,
// when nothing was held on that day, the day before the run's first flow.
// The days without a value that it bridges are those between From and To.
type Gap struct {
	From, To nytime.Date
	// Large says that one of its flows, on the run's days or on To, was
	// 10% or more of its average capital, at which GIPS would ask for a
	// value.
	Large bool
}

// Approximate reports whether the return bridges a gap.
//
// Days on which the portfolio held nothing do not make the return
// approximate: it counts nothing on them. When it has a number, Inception
// and Through say which days it is over, and Held how many of those days
// it counts.
func (r TWR) Approximate() bool { return len(r.Gaps) > 0 }

// TimeWeighted returns the time-weighted return over the period from the
// first value's day to the last's: the product of each valued day's
// return, (V_t + O_t) / (V_{t-1} + I_t), where I_t and O_t are the day's
// flows in and out, as Portfolio Performance computes it (TTWROR). Between
// two values more than a day apart, a run whose days, or the day of the
// value after it, hold a flow is one Modified Dietz sub-period
// (ModifiedDietz), which for one day is the same formula, and is listed in
// Gaps; a run with no flow on its days or on that day needs nothing more.
// Before the portfolio holds anything, days count for nothing: a run that
// starts from nothing is counted from the day before its first flow, with
// nothing. A run that ends with nothing, and whose last flow is out, is
// counted to that flow's day, with nothing: that assumes the flow emptied
// the portfolio, so the run is listed in Gaps even when it is then counted
// over a single day. A day whose base, V_{t-1} + I_t, or a sub-period whose
// average capital, is 0 or less while the portfolio holds something has no
// return, and neither has the period; nor has a day or sub-period that
// loses more than all there was, 1 + r below 0, nor a period in which
// nothing was held. values are by day, at most one a day; flows outside
// the period are left out.
func TimeWeighted(values []Value, flows []Flow) (TWR, error) {
	if err := checkValues(values); err != nil {
		return TWR{}, err
	}
	out := TWR{From: values[0].Day, To: values[len(values)-1].Day}
	byDay, err := flowsByDay(flows, out.From, out.To)
	if err != nil {
		return TWR{}, err
	}
	growth := 1.0
	started := false
	inception := nytime.Date("")        // the day the first sub-period starts from nothing, when after From
	held, through := 0, nytime.Date("") // the days counted, and the last of them
	var counted []Span
	for i := 1; i < len(values); i++ {
		a, b := values[i-1], values[i]
		in := flowsIn(byDay, a.Day, b.Day)
		if a.Amount == 0 && b.Amount == 0 && len(in) == 0 {
			continue // nothing held, nothing moved: before the start, or after a close
		}
		// The sub-period is the run less its days that hold nothing: those
		// before the first flow when a is nothing, and, when b is nothing,
		// those after a last flow out, taken to have emptied the portfolio.
		from, to := a, b
		if a.Amount == 0 && len(in) > 0 {
			if d := dayBefore(in[0].Day); d > a.Day {
				from = Value{Day: d}
			}
		}
		if n := len(in); b.Amount == 0 && n > 0 && in[n-1].Day < b.Day &&
			slices.ContainsFunc(in, func(f Flow) bool { return f.Day == in[n-1].Day && f.Amount < 0 }) {
			to = Value{Day: in[n-1].Day}
		}
		if !started {
			started = true
			if from.Amount == 0 && from.Day > out.From {
				inception = from.Day
			}
		}
		r, capital, err := dietz(from, to, in)
		if err != nil {
			// A sub-period without a return leaves the period without one;
			// the result says why. The input was good, and from is before
			// to, so the capital is the only cause dietz can give.
			out.Undefined, out.UndefinedOn = err.Error(), b.Day
			out.Cause, out.UndefinedFrom, out.UndefinedTo = NoCapital, from.Day, to.Day
			return out, nil //nolint:nilerr // the error is the result's Undefined
		}
		span, _ := Days(from.Day, b.Day)
		if span > 1 && len(in) > 0 {
			g := Gap{From: from.Day, To: b.Day}
			for _, f := range in {
				if math.Abs(f.Amount) >= largeFlow*capital {
					g.Large = true
				}
			}
			out.Gaps = append(out.Gaps, g)
		}
		if 1+r < 0 {
			// Growth below nothing does not chain: a later gain would lower
			// the return.
			out.Undefined = fmt.Sprintf("from %s to %s the portfolio lost %.2f%% of its capital, more than all of it, so the return has no meaning",
				from.Day, to.Day, -r*100)
			out.UndefinedOn = b.Day
			out.Cause, out.UndefinedFrom, out.UndefinedTo = LostAll, from.Day, to.Day
			return out, nil
		}
		growth *= 1 + r
		n, _ := Days(from.Day, to.Day)
		held, through = held+n, to.Day
		if k := len(counted); k > 0 && counted[k-1].To == from.Day {
			counted[k-1].To = to.Day
		} else {
			counted = append(counted, Span{From: from.Day, To: to.Day})
		}
	}
	if !started {
		out.Undefined = fmt.Sprintf("nothing was held from %s to %s, so there is no return", out.From, out.To)
		out.UndefinedOn = out.To
		out.Cause, out.UndefinedFrom, out.UndefinedTo = NothingHeld, out.From, out.To
		return out, nil
	}
	out.Inception = inception
	if through < out.To {
		out.Through = through
	}
	out.Return, out.Held, out.Counted = growth-1, held, counted
	return out, nil
}

// ModifiedDietz returns the Modified Dietz return over (start.Day,
// end.Day]: the gain, end - start - the flows, over the average capital,
// start plus each flow weighted by the part of the period it was there,
// a flow in from the start of its day, a flow out from its end, as
// TimeWeighted counts them. It fails when the average capital is 0 or
// less, where the return has no meaning.
func ModifiedDietz(start, end Value, flows []Flow) (float64, error) {
	if err := checkValues([]Value{start, end}); err != nil {
		return 0, err
	}
	byDay, err := flowsByDay(flows, start.Day, end.Day)
	if err != nil {
		return 0, err
	}
	r, _, err := dietz(start, end, flowsIn(byDay, start.Day, end.Day))
	return r, err
}

// dietz returns the Modified Dietz return from a to b of the flows in, and
// its average capital.
func dietz(a, b Value, in []Flow) (float64, float64, error) {
	span, err := Days(a.Day, b.Day)
	if err != nil {
		return 0, 0, err
	}
	if span <= 0 {
		return 0, 0, fmt.Errorf("%s is not after %s", b.Day, a.Day)
	}
	gain, capital := b.Amount-a.Amount, a.Amount
	for _, f := range in {
		d, _ := Days(a.Day, f.Day)
		w := float64(span-d) / float64(span) // a flow out: from the end of its day
		if f.Amount > 0 {
			w = float64(span-d+1) / float64(span) // a flow in: from its start
		}
		gain -= f.Amount
		capital += w * f.Amount
	}
	if capital <= 0 {
		return 0, capital, fmt.Errorf("the capital invested from %s to %s is %s, so the return has no meaning",
			a.Day, b.Day, dollars(capital))
	}
	return gain / capital, capital, nil
}

// An MWR is a money-weighted return over a period.
type MWR struct {
	// From and To are the period's ends, (From, To]; Base is the day it is
	// counted from, the first day whose cash does not add up to 0: From,
	// or a later day when the period starts from nothing.
	From, To, Base nytime.Date
	// Annual is the XIRR, an annual rate; Period the return that it
	// compounds to from Base to the last day whose cash does not add up to
	// 0: To, or an earlier day, as when the period ends with nothing. Both
	// are meaningless when Undefined is set.
	Annual, Period float64
	// Last is that last day: Period is over (Base, Last]. Base and Last
	// are set when there is a return, and when no rate fits the cash or
	// several do; they are "" when the cash is all of one sign or there is
	// none.
	Last nytime.Date
	// Undefined says why there is no return, "" when there is one; Roots
	// are the rates that all fit, when several do.
	Undefined string
	Roots     []float64
	// Cause is Undefined's code: NoSignChange, NoCash, NoRoot or
	// MultipleRoots, "" when there is a return.
	Cause string
}

// The causes of a return that has no number (TWR.Cause and MWR.Cause).
const (
	// NoCapital is a sub-period whose base or average capital is 0 or
	// less while the portfolio holds something.
	NoCapital = "no_capital"
	// LostAll is a sub-period that lost more than all of its capital.
	LostAll = "lost_all"
	// NothingHeld is a period over which nothing was held and nothing
	// moved.
	NothingHeld = "nothing_held"
	// NoSignChange is cash that is all paid or all received.
	NoSignChange = "no_sign_change"
	// NoCash is a period that starts with nothing, and each of whose days'
	// flows, with the end value on its last day, add up to 0: no day's
	// cash is left once each day's is added together.
	NoCash = "no_cash"
	// NoRoot is cash that changes sign but that no rate XIRR searches
	// fits.
	NoRoot = "no_root"
	// MultipleRoots is cash that several rates fit.
	MultipleRoots = "multiple_roots"
)

// MoneyWeighted returns the money-weighted return over (start.Day,
// end.Day]: the XIRR of the investor's cash, -start at its day, each flow
// of the period reversed, a deposit paid and a withdrawal received, and
// +end at its day, as Portfolio Performance computes its IRR; and the
// period's return that it compounds to over the days of the cash, so not
// over days that hold nothing.
func MoneyWeighted(start, end Value, flows []Flow) (MWR, error) {
	if err := checkValues([]Value{start, end}); err != nil {
		return MWR{}, err
	}
	byDay, err := flowsByDay(flows, start.Day, end.Day)
	if err != nil {
		return MWR{}, err
	}
	out := MWR{From: start.Day, To: end.Day}
	var cash []Flow
	if start.Amount != 0 {
		cash = append(cash, Flow{Day: start.Day, Amount: -start.Amount})
	}
	for _, f := range flowsIn(byDay, start.Day, end.Day) {
		cash = append(cash, Flow{Day: f.Day, Amount: -f.Amount})
	}
	if end.Amount != 0 {
		cash = append(cash, Flow(end))
	}
	x, first, last, err := xirr(cash)
	var multiple *MultipleRootsError
	switch {
	case errors.As(err, &multiple):
		out.Undefined, out.Cause, out.Roots = err.Error(), MultipleRoots, multiple.Roots
		out.Base, out.Last = first, last
		return out, nil
	case errors.Is(err, ErrNoRoot):
		out.Undefined, out.Cause = err.Error(), NoRoot
		out.Base, out.Last = first, last
		return out, nil
	case errors.Is(err, errNoCash): // before ErrNoSignChange, which it is too
		out.Undefined, out.Cause = err.Error(), NoCash
		return out, nil
	case errors.Is(err, ErrNoSignChange):
		out.Undefined, out.Cause = err.Error(), NoSignChange
		return out, nil
	case err != nil:
		return out, err
	}
	// The period's return comes from x, not from the annual rate, which
	// for a large loss over a few days rounds to -100%.
	days, _ := Days(first, last)
	out.Annual, out.Base, out.Last = math.Expm1(x), first, last
	out.Period = math.Expm1(x * float64(days) / 365)
	return out, nil
}

// Annualized returns a cumulative return over days as the annual rate it
// compounds to, over years of 365 days, as Portfolio Performance and XIRR
// count them; ok is false for a period under 365 days, which GIPS does not
// annualize, and then the rate is the cumulative return.
func Annualized(cumulative float64, days int) (float64, bool) {
	if days < 365 {
		return cumulative, false
	}
	return PerAnnum(cumulative, days), true
}

// PerAnnum returns a cumulative return over days as an annual rate,
// whatever the period's length, as Portfolio Performance's "p.a." does.
// It is NaN for a period of no days.
func PerAnnum(cumulative float64, days int) float64 {
	if days <= 0 {
		return math.NaN()
	}
	return math.Pow(1+cumulative, 365/float64(days)) - 1
}

// checkValues checks that values are by day, at most one a day, two or
// more.
func checkValues(values []Value) error {
	if len(values) < 2 {
		return errors.New("a return needs a value at the start and at the end")
	}
	var prev nytime.Date
	for i, v := range values {
		if _, err := parseDay(v.Day); err != nil {
			return err
		}
		if math.IsNaN(v.Amount) || math.IsInf(v.Amount, 0) {
			return fmt.Errorf("the value of %s is not a number", v.Day)
		}
		if i > 0 && v.Day <= prev {
			return fmt.Errorf("the values are not by day: %s comes after %s", v.Day, prev)
		}
		prev = v.Day
	}
	return nil
}

// flowsByDay returns the flows of the period (from, to], by day, each
// day's in the order given; the flows of 0 are left out.
func flowsByDay(flows []Flow, from, to nytime.Date) (map[nytime.Date][]Flow, error) {
	out := map[nytime.Date][]Flow{}
	for _, f := range flows {
		if _, err := parseDay(f.Day); err != nil {
			return nil, err
		}
		if math.IsNaN(f.Amount) || math.IsInf(f.Amount, 0) {
			return nil, fmt.Errorf("a flow of %s is not a number", f.Day)
		}
		if f.Day > from && f.Day <= to && f.Amount != 0 {
			out[f.Day] = append(out[f.Day], f)
		}
	}
	return out, nil
}

// flowsIn returns the flows of (a, b], by day.
func flowsIn(byDay map[nytime.Date][]Flow, a, b nytime.Date) []Flow {
	var out []Flow
	for d, fs := range byDay {
		if d > a && d <= b {
			out = append(out, fs...)
		}
	}
	slices.SortStableFunc(out, func(x, y Flow) int {
		if x.Day < y.Day {
			return -1
		}
		if x.Day > y.Day {
			return 1
		}
		return 0
	})
	return out
}

// parseDay reads a day.
func parseDay(d nytime.Date) (time.Time, error) {
	t, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a day (YYYY-MM-DD)", d)
	}
	return t, nil
}

// dayBefore returns the day before d, a day already read.
func dayBefore(d nytime.Date) nytime.Date {
	t, _ := parseDay(d)
	return nytime.Date(t.AddDate(0, 0, -1).Format(time.DateOnly))
}

// Days returns the calendar days of (from, to], as the returns count a
// period's days: 0 when to is from, and less the days of (to, from] when
// to is before from. It fails when either is not a day.
func Days(from, to nytime.Date) (int, error) {
	ta, err := parseDay(from)
	if err != nil {
		return 0, err
	}
	tb, err := parseDay(to)
	if err != nil {
		return 0, err
	}
	// Each day is read as its midnight in UTC, so the seconds between two
	// are whole days. tb.Sub(ta) would stop at the 292 years or so that a
	// time.Duration holds.
	return int((tb.Unix() - ta.Unix()) / 86400), nil
}

// dollars writes an amount of dollars with two places.
func dollars(x float64) string { return fmt.Sprintf("%.2f", x) }
