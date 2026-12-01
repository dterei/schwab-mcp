package valuation

import (
	"math"
	"math/big"
	"testing"
)

// Money is rounded to the cent half away from zero, once, from the exact
// product of a quantity and a price (D35): a dollar figure as Schwab sends
// it rounds from its float's exact value, so that 4,244.62, a little under
// in binary, is 424,462 cents; 2.1788 AAPL at 227.51 is 495.698788, 495.70,
// and on a 2-for-1 basis 991.397576, 991.40; half a cent rounds away from
// 0 either way; and what is no number, or does not fit, is refused, as is
// a sum of amounts that does not fit, either way, though one whose first
// amounts do not fit is not when the whole sum does. An amount is written
// as dollars with two places, a negative one with a minus sign before it
// alone, and dollars as Schwab sent them with two places or the places
// they need; a quantity as units with the places it needs.
func TestCents(t *testing.T) {
	for _, c := range []struct {
		r    *big.Rat
		want int64
	}{
		{big.NewRat(5, 1000), 1},
		{big.NewRat(-5, 1000), -1},
		{big.NewRat(49, 10000), 0},
		{big.NewRat(-49, 10000), 0},
		{big.NewRat(123456789, 100), 123456789},
	} {
		if got, ok := roundCents(c.r); !ok || got != c.want {
			t.Errorf("roundCents(%s) = %d, %v; want %d", c.r.RatString(), got, ok, c.want)
		}
	}
	if got, ok := dollarCents(4244.62); !ok || got != 424462 {
		t.Errorf("dollarCents(4244.62) = %d, %v", got, ok)
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), 1e30} {
		if _, ok := dollarCents(v); ok {
			t.Errorf("dollarCents(%v) is ok", v)
		}
	}
	for _, c := range []struct {
		micros int64
		price  float64
		basis  Ratio
		want   int64
	}{
		{2_178_800, 227.51, Ratio{1, 1}, 49570},
		{2_178_800, 227.51, Ratio{2, 1}, 99140},
		{500_000, 0.01, Ratio{1, 1}, 1},
		{-500_000, 0.01, Ratio{1, 1}, -1},
		{-2_000_000, 155, Ratio{1, 1}, -31000},
	} {
		if got, ok := holdingCents(c.micros, c.price, c.basis); !ok || got != c.want {
			t.Errorf("holdingCents(%d, %v, %v) = %d, %v; want %d", c.micros, c.price, c.basis, got, ok, c.want)
		}
	}
	if _, ok := holdingCents(1, 1, Ratio{}); ok {
		t.Error("holdingCents with the zero Ratio is ok")
	}
	for _, c := range []struct {
		amounts []int64
		want    int64 // the sum, when it fits
		ok      bool
	}{
		{[]int64{math.MaxInt64 - 1, 1}, math.MaxInt64, true},
		{[]int64{math.MaxInt64, 1}, 0, false},
		{[]int64{math.MinInt64 + 1, -1}, math.MinInt64, true},
		{[]int64{math.MinInt64, -1}, 0, false},
		{[]int64{math.MaxInt64, math.MinInt64}, -1, true},
		{[]int64{6e18, 6e18}, 0, false},
		{[]int64{-6e18, -6e18}, 0, false},
		{[]int64{100000, 6e18, 6e18, -6e18}, 6e18 + 100000, true},
		{[]int64{-6e18, -6e18, 6e18}, -6e18, true},
		{nil, 0, true},
	} {
		if got, ok := sumCents(c.amounts); ok != c.ok || ok && got != c.want {
			t.Errorf("sumCents(%v) = %d, %v; want %d, fitting %v", c.amounts, got, ok, c.want, c.ok)
		}
	}
	for c, want := range map[int64]string{0: "0.00", 5: "0.05", 153217: "1532.17", -5: "-0.05", -105: "-1.05"} {
		if got := formatCents(c); got != want {
			t.Errorf("formatCents(%d) = %q, want %q", c, got, want)
		}
	}
	for v, want := range map[float64]string{0: "0.00", -1: "-1.00", 2.5: "2.50", 100.01: "100.01", -0.004: "-0.004", 100.006: "100.006"} {
		if got := formatDollars(v); got != want {
			t.Errorf("formatDollars(%v) = %q, want %q", v, got, want)
		}
	}
	for m, want := range map[int64]string{0: "0", 33: "0.000033", -33: "-0.000033", 1_234_600: "1.2346", 12_000_000: "12", -2_500_000: "-2.5"} {
		if got := formatMicros(m); got != want {
			t.Errorf("formatMicros(%d) = %q, want %q", m, got, want)
		}
	}
}
