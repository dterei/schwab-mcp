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

// ErrNoRoot is XIRR's error for cash that changes sign but whose value no
// rate from -100% to about 2,200,000% makes 0, as when it touches 0
// without crossing.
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
// (rate = e^-25 - 1) to about 2,200,000% (e^10 - 1), in xSteps steps.
const (
	xLow, xHigh = -25.0, 10.0
	xSteps      = 7000
)

// XIRR returns the annual rate of return of cash, the investor's: paid is
// negative, received positive. It is the rate at which the cash is worth
// nothing at its first day, each day's cash discounted by (1+rate)^(days
// from the first day / 365), as Excel's, LibreOffice's and Portfolio
// Performance's XIRR count it. The cash of one day is added together
// first, and the days need not be in order. It fails with ErrNoSignChange
// for cash all of one sign, ErrNoRoot when no rate fits, and a
// *MultipleRootsError when several do, which cash that changes sign more
// than once can.
//
// It finds every rate it can: it looks for a change of sign of the cash's
// value at rates close together over the whole range, and then narrows
// each down by halving to within 1e-15 of 1 + rate; so it does not depend
// on a first guess, as Newton's method does.
func XIRR(cash []Flow) (float64, error) {
	byDay := map[nytime.Date]float64{}
	for _, c := range cash {
		if _, err := parseDay(c.Day); err != nil {
			return 0, err
		}
		if math.IsNaN(c.Amount) || math.IsInf(c.Amount, 0) {
			return 0, fmt.Errorf("the cash of %s is not a number", c.Day)
		}
		byDay[c.Day] += c.Amount
	}
	days := make([]nytime.Date, 0, len(byDay))
	for d, a := range byDay {
		if a != 0 {
			days = append(days, d)
		}
	}
	slices.Sort(days)
	if len(days) == 0 {
		return 0, ErrNoSignChange
	}
	amounts := make([]float64, len(days))
	years := make([]float64, len(days))
	changes := 0
	for i, d := range days {
		amounts[i] = byDay[d]
		n, err := daysBetween(days[0], d)
		if err != nil {
			return 0, err
		}
		years[i] = float64(n) / 365
		if i > 0 && (amounts[i] > 0) != (amounts[i-1] > 0) {
			changes++
		}
	}
	if changes == 0 {
		return 0, ErrNoSignChange
	}
	f := npv(amounts, years)
	var roots []float64
	prevX, prev := xLow, f(xLow)
	for i := 1; i <= xSteps; i++ {
		x := xLow + (xHigh-xLow)*float64(i)/xSteps
		v := f(x)
		switch {
		case v == 0:
			roots = append(roots, x)
		case prev != 0 && (v > 0) != (prev > 0):
			roots = append(roots, bisect(f, prevX, x))
		}
		prevX, prev = x, v
	}
	switch len(roots) {
	case 0:
		return 0, ErrNoRoot
	case 1:
		return math.Expm1(roots[0]), nil
	}
	rates := make([]float64, len(roots))
	for i, x := range roots {
		rates[i] = math.Expm1(x)
	}
	return 0, &MultipleRootsError{Roots: rates}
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
