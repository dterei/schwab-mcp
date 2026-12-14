package returns

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// ErrNoSignChange is XIRR's error for cash that is all paid or all
// received: no rate makes its value 0.
var ErrNoSignChange = errors.New("the cash is all paid or all received, so no rate of return fits it")

// errNoCash is xirr's error when no day's cash is left once each day's is
// added together. It is ErrNoSignChange to errors.Is, and has its text, so
// that XIRR fails on such cash as on cash all of one sign; MoneyWeighted
// tells it apart, as the cause NoCash.
var errNoCash = fmt.Errorf("%w", ErrNoSignChange)

// ErrNoRoot is XIRR's error for cash that changes sign but whose value no
// rate that XIRR searches makes 0, as when the value comes near 0 without
// reaching it. XIRR searches the rates that compound, from the cash's
// first day to its last, or over a year when that is longer, to a return
// from about -100% to about 2,200,000%.
var ErrNoRoot = errors.New("no rate of return fits the cash")

// A MultipleRootsError is XIRR's error for cash that several rates fit, as
// cash that is paid, received and paid again can: none is the return.
type MultipleRootsError struct {
	// Roots are the rates that fit, from the lowest.
	Roots []float64
}

func (e *MultipleRootsError) Error() string {
	rates := make([]string, len(e.Roots))
	for i, r := range e.Roots {
		rates[i] = fmt.Sprintf("%.6g%%", r*100)
	}
	return "several rates of return fit the cash: " + strings.Join(rates, ", ")
}

// The rates that XIRR searches, as x = ln(1 + rate): from about -100%
// (rate = e^-25 - 1) to about 2,200,000% (e^10 - 1), in xSteps steps. For
// cash whose first and last days are less than a year apart, the range is
// divided by the part of a year between them, so that it is the return
// over those days that is in it, not the annual rate: a day's 3% is an
// annual rate of about 4,800,000%.
const (
	xLow, xHigh = -25.0, 10.0
	xSteps      = 7000
)

// cancels is the part of a day's cash in and out that the day's cash may
// add up to and still be taken as 0: dollars are not held exactly, so that
// 100.10 + 200.20 - 300.30 adds up to 5.7e-14.
const cancels = 1e-9

// XIRR returns the annual rate of return of cash, the investor's: paid is
// negative, received positive. It is the rate at which the cash is worth
// nothing at its first day, each day's cash discounted by (1+rate)^(days
// from the first day / 365), as Excel's, LibreOffice's and Portfolio
// Performance's XIRR count it. The cash of one day is added together
// first, and taken as 0 when it comes to a billionth or less of the day's
// cash in and out, as cash that cancels does but for the rounding of its
// dollars; the days need not be in order. It fails with ErrNoSignChange,
// as errors.Is tells it, for cash all of one sign or none, ErrNoRoot when
// no rate fits, and a *MultipleRootsError when several do, which cash that
// changes sign more than once can.
//
// It finds every rate it can: it looks for a change of sign of the cash's
// value at rates close together over the whole range, and then narrows
// each down by halving to within 1e-15 of 1 + rate; so it does not depend
// on a first guess, as Newton's method does. Where the value comes nearer
// 0 at a rate than at the rates on either side, without a change of sign,
// it looks between them for where the value turns back, and if it has
// crossed 0 there, narrows down the two rates on each side: two rates
// closer together than the steps are found too.
func XIRR(cash []Flow) (float64, error) {
	x, _, _, err := xirr(cash)
	if err != nil {
		return 0, err
	}
	return math.Expm1(x), nil
}

// xirr returns XIRR's rate as x = ln(1 + rate), and the first and the last
// day whose cash does not add up to 0, which it returns with ErrNoRoot and
// a *MultipleRootsError too. It fails with errNoCash when no such day is
// left.
func xirr(cash []Flow) (float64, nytime.Date, nytime.Date, error) {
	byDay, gross := map[nytime.Date]float64{}, map[nytime.Date]float64{}
	for _, c := range cash {
		if _, err := parseDay(c.Day); err != nil {
			return 0, "", "", err
		}
		if math.IsNaN(c.Amount) || math.IsInf(c.Amount, 0) {
			return 0, "", "", fmt.Errorf("the cash of %s is not a number", c.Day)
		}
		byDay[c.Day] += c.Amount
		gross[c.Day] += math.Abs(c.Amount)
	}
	days := make([]nytime.Date, 0, len(byDay))
	for d, a := range byDay {
		if math.Abs(a) > cancels*gross[d] {
			days = append(days, d)
		}
	}
	slices.Sort(days)
	if len(days) == 0 {
		return 0, "", "", errNoCash
	}
	amounts := make([]float64, len(days))
	years := make([]float64, len(days))
	changes := 0
	for i, d := range days {
		amounts[i] = byDay[d]
		n, err := Days(days[0], d)
		if err != nil {
			return 0, "", "", err
		}
		years[i] = float64(n) / 365
		if i > 0 && (amounts[i] > 0) != (amounts[i-1] > 0) {
			changes++
		}
	}
	if changes == 0 {
		return 0, "", "", ErrNoSignChange
	}
	f := npv(amounts, years)
	lo, hi := xLow, xHigh
	if span := years[len(years)-1]; span < 1 {
		lo, hi = xLow/span, xHigh/span
	}
	xs := make([]float64, xSteps+1)
	vs := make([]float64, xSteps+1)
	for i := range xs {
		xs[i] = lo + (hi-lo)*float64(i)/xSteps
		vs[i] = f(xs[i])
	}
	var roots []float64
	for i := 1; i <= xSteps; i++ {
		x, v, prev := xs[i], vs[i], vs[i-1]
		switch {
		case v == 0:
			roots = append(roots, x)
		case prev != 0 && (v > 0) != (prev > 0):
			roots = append(roots, bisect(f, xs[i-1], x))
		}
	}
	// Where the value is nearer 0 at a step than at the steps on either
	// side, all of one sign, it may cross 0 and come back between them.
	for i := 1; i < xSteps; i++ {
		prev, v, next := vs[i-1], vs[i], vs[i+1]
		if v == 0 || (prev > 0) != (v > 0) || (next > 0) != (v > 0) ||
			math.Abs(v) >= math.Abs(prev) || math.Abs(v) > math.Abs(next) {
			continue
		}
		s := math.Copysign(1, v)
		if m := turn(f, xs[i-1], xs[i+1], s); s*f(m) < 0 {
			roots = append(roots, bisect(f, xs[i-1], m), bisect(f, m, xs[i+1]))
		}
	}
	slices.Sort(roots)
	switch len(roots) {
	case 0:
		return 0, days[0], days[len(days)-1], ErrNoRoot
	case 1:
		return roots[0], days[0], days[len(days)-1], nil
	}
	rates := make([]float64, len(roots))
	for i, x := range roots {
		rates[i] = math.Expm1(x)
	}
	return 0, days[0], days[len(days)-1], &MultipleRootsError{Roots: rates}
}

// npv returns the value at the first day of amounts received years after
// it, as a function of x = ln(1 + rate), scaled by a positive factor so
// that it neither overflows nor underflows over the range searched: its
// sign, and where it is 0, are the value's.
func npv(amounts, years []float64) func(x float64) float64 {
	last := years[len(years)-1]
	return func(x float64) float64 {
		var sum float64
		for i, a := range amounts {
			if x >= 0 {
				sum += a * math.Exp(-x*years[i]) // the value itself
			} else {
				sum += a * math.Exp(x*(last-years[i])) // times (1+rate)^last
			}
		}
		return sum
	}
}

// bisect returns the x in [a, b] at which f, of opposite signs at a and b,
// is 0, to within 1e-15 of 1 + rate.
func bisect(f func(float64) float64, a, b float64) float64 {
	fa := f(a)
	for range 200 {
		m := a + (b-a)/2
		if m == a || m == b || b-a < 1e-15 {
			return m
		}
		fm := f(m)
		if fm == 0 {
			return m
		}
		if (fm > 0) == (fa > 0) {
			a, fa = m, fm
		} else {
			b = m
		}
	}
	return a + (b-a)/2
}

// turn returns the x in [a, b] at which s*f is least, s being 1 or -1,
// narrowed down by thirds: where f turns back toward the sign of s, when
// it turns once in [a, b].
func turn(f func(float64) float64, a, b, s float64) float64 {
	for range 200 {
		m1, m2 := a+(b-a)/3, b-(b-a)/3
		if m1 == a || m2 == b {
			break
		}
		if s*f(m1) < s*f(m2) {
			b = m2
		} else {
			a = m1
		}
	}
	return a + (b-a)/2
}
