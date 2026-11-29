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
// why, and gives no number.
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

// largeFlow is how large a flow inside a run of unvalued days is, against
// the run's average capital, for the run to be flagged: GIPS asks for a
// value at every large flow, and leaves "large" to the firm.
const largeFlow = 0.10

// A TWR is a time-weighted return over a period.
type TWR struct {
	// From and To are the period's ends, (From, To].
	From, To nytime.Date
	// Return is the cumulative return, 0.05 for 5%; meaningless when
	// Undefined is set.
	Return float64
	// Inception is the first day from which the portfolio held anything,
	// when after From: the return is over (Inception, To].
	Inception nytime.Date
	// Gaps are the runs of days without a value that a flow fell in,
	// bridged by Modified Dietz, which makes the return approximate.
	Gaps []Gap
	// Undefined says why there is no return, "" when there is one, and
	// UndefinedOn the day it ends on.
	Undefined   string
	UndefinedOn nytime.Date
}

// A Gap is a run of days without a value, (From, To], that a flow fell in.
type Gap struct {
	From, To nytime.Date
	// Large says that a flow in it was 10% or more of its average capital,
	// at which GIPS would ask for a value.
	Large bool
}

// Approximate reports whether the return bridges a gap.
//
// A period that starts from nothing has its Inception; one that holds
// nothing from some day on counts nothing from then.
func (r TWR) Approximate() bool { return len(r.Gaps) > 0 }

// TimeWeighted returns the time-weighted return over the period from the
// first value's day to the last's: the product of each valued day's
// return, (V_t + O_t) / (V_{t-1} + I_t), where I_t and O_t are the day's
// flows in and out, as Portfolio Performance computes it (TTWROR). Between
// two values more than a day apart, a run whose days hold a flow is one
// Modified Dietz sub-period (ModifiedDietz), which for one day is the same
// formula, and is listed in Gaps; a run without flows needs nothing more.
// Before the portfolio holds anything, days count for nothing. A day whose
// base, V_{t-1} + I_t, or a sub-period whose average capital, is 0 or less
// while the portfolio holds something has no return, and neither has the
// period. values are by day, at most one a day; flows outside the period
// are left out.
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
	for i := 1; i < len(values); i++ {
		a, b := values[i-1], values[i]
		in := flowsIn(byDay, a.Day, b.Day)
		if a.Amount == 0 && b.Amount == 0 && len(in) == 0 {
			continue // nothing held, nothing moved: before the start, or after a close
		}
		if !started {
			started = true
			if a.Amount == 0 {
				out.Inception = a.Day
			}
		}
		r, capital, err := dietz(a, b, in)
		if err != nil {
			// A sub-period without a return leaves the period without one;
			// the result says why. The input was good.
			out.Undefined, out.UndefinedOn = err.Error(), b.Day
			return out, nil //nolint:nilerr // the error is the result's Undefined
		}
		span, _ := daysBetween(a.Day, b.Day)
		if span > 1 && len(in) > 0 {
			g := Gap{From: a.Day, To: b.Day}
			for _, f := range in {
				if math.Abs(f.Amount) >= largeFlow*capital {
					g.Large = true
				}
			}
			out.Gaps = append(out.Gaps, g)
		}
		growth *= 1 + r
	}
	if out.Inception == out.From {
		out.Inception = ""
	}
	out.Return = growth - 1
	return out, nil
}

// ModifiedDietz returns the Modified Dietz return over (start.Day,
// end.Day]: the gain, end - start - the flows, over the average capital,
// start plus each flow weighted by the part of the period it was there,
// a flow in from the start of its day, a flow out from its end, as
// TimeWeighted counts them. It fails when the average capital is 0 or
// less, where the return has no meaning.
func ModifiedDietz(start, end Value, flows []Flow) (float64, error) {
	if _, err := daysBetween(start.Day, end.Day); err != nil {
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
	span, err := daysBetween(a.Day, b.Day)
	if err != nil {
		return 0, 0, err
	}
	if span <= 0 {
		return 0, 0, fmt.Errorf("%s is not after %s", b.Day, a.Day)
	}
	gain, capital := b.Amount-a.Amount, a.Amount
	for _, f := range in {
		d, _ := daysBetween(a.Day, f.Day)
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
	// counted from: From, or the first flow's day when the period starts
	// from nothing.
	From, To, Base nytime.Date
	// Annual is the XIRR, an annual rate; Period the return over the days
	// from Base to To that it compounds to. Both are meaningless when
	// Undefined is set.
	Annual, Period float64
	// Undefined says why there is no return, "" when there is one; Roots
	// are the rates that all fit, when several do.
	Undefined string
	Roots     []float64
}

// MoneyWeighted returns the money-weighted return over (start.Day,
// end.Day]: the XIRR of the investor's cash, -start at its day, each flow
// of the period reversed, a deposit paid and a withdrawal received, and
// +end at its day, as Portfolio Performance computes its IRR; and the
// period's return that it compounds to over the days from Base.
func MoneyWeighted(start, end Value, flows []Flow) (MWR, error) {
	if _, err := daysBetween(start.Day, end.Day); err != nil {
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
	rate, err := XIRR(cash)
	var multiple *MultipleRootsError
	switch {
	case errors.As(err, &multiple):
		out.Undefined, out.Roots = err.Error(), multiple.Roots
		return out, nil
	case errors.Is(err, ErrNoSignChange), errors.Is(err, ErrNoRoot):
		out.Undefined = err.Error()
		return out, nil
	case err != nil:
		return out, err
	}
	out.Annual, out.Base = rate, cash[0].Day
	for _, f := range cash {
		out.Base = min(out.Base, f.Day)
	}
	days, _ := daysBetween(out.Base, end.Day)
	out.Period = math.Pow(1+rate, float64(days)/365) - 1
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
	for i, v := range values {
		if _, err := parseDay(v.Day); err != nil {
			return err
		}
		if math.IsNaN(v.Amount) || math.IsInf(v.Amount, 0) {
			return fmt.Errorf("the value of %s is not a number", v.Day)
		}
		if i > 0 && v.Day <= values[i-1].Day {
			return fmt.Errorf("the values are not by day: %s comes after %s", v.Day, values[i-1].Day)
		}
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

// daysBetween returns the calendar days from a to b.
func daysBetween(a, b nytime.Date) (int, error) {
	ta, err := parseDay(a)
	if err != nil {
		return 0, err
	}
	tb, err := parseDay(b)
	if err != nil {
		return 0, err
	}
	return int(tb.Sub(ta) / (24 * time.Hour)), nil
}

// dollars writes an amount of dollars with two places.
func dollars(x float64) string { return fmt.Sprintf("%.2f", x) }
