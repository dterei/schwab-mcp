package valuation

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Money is integer cents, and a quantity integer millionths (D35): a value
// is the product of a quantity and a price, each as the input holds it,
// taken exactly in big.Rat and rounded half away from zero to the cent
// once per holding, as the store's exports round a share transfer's value.

// million is the millionths of a unit.
var million = big.NewRat(1_000_000, 1)

// roundCents returns r, an amount in dollars, in cents, rounded half away
// from zero, and whether that fits in an int64.
func roundCents(r *big.Rat) (int64, bool) {
	return roundQuo(new(big.Int).Mul(r.Num(), big.NewInt(100)), r.Denom())
}

// roundQuo returns n over d, which is above 0, rounded half away from
// zero, and whether that fits in an int64.
func roundQuo(n, d *big.Int) (int64, bool) {
	q, m := new(big.Int).QuoRem(n, d, new(big.Int))
	if m.Abs(m).Lsh(m, 1).Cmp(d) >= 0 {
		q.Add(q, big.NewInt(int64(n.Sign())))
	}
	return q.Int64(), q.IsInt64()
}

// dollarCents returns v, dollars as Schwab sent them, in cents, rounded
// half away from zero from the exact value of the float, and whether it
// is a number that fits.
func dollarCents(v float64) (int64, bool) {
	// Below 2^40 cents, v times 100 as a float is within 2^-14 of the
	// exact product, so that the two round to the same cent unless they are
	// near half a cent, which the exact value below rounds.
	x := v * 100
	if a := math.Abs(x); a < 1<<40 && math.Abs(a-math.Floor(a)-0.5) > 1e-3 {
		return int64(math.Round(x)), true
	}
	r := new(big.Rat).SetFloat64(v)
	if r == nil {
		return 0, false
	}
	return roundCents(r)
}

// holdingCents returns the value in cents of micros millionths of a unit at
// price a unit, the quantity multiplied by basis first, and whether it is a
// number that fits: the product taken exactly and rounded once.
func holdingCents(micros int64, price float64, basis Ratio) (int64, bool) {
	p := new(big.Rat).SetFloat64(price)
	if p == nil {
		return 0, false
	}
	return valueCents(micros, p, basis)
}

// valueCents returns the value in cents of micros millionths of a unit at
// price, in dollars a unit, exactly, the quantity multiplied by basis
// first, and whether it is a number that fits: the product rounded once.
func valueCents(micros int64, price *big.Rat, basis Ratio) (int64, bool) {
	if basis.Num <= 0 || basis.Den <= 0 {
		return 0, false
	}
	// The value in cents is micros times price times basis over 10,000,
	// one quotient of integers.
	n := new(big.Int).Mul(big.NewInt(micros), price.Num())
	n.Mul(n, big.NewInt(basis.Num))
	d := new(big.Int).Mul(price.Denom(), big.NewInt(basis.Den))
	return roundQuo(n, d.Mul(d, big.NewInt(10_000)))
}

// sumCents returns the sum of amounts, in cents, and whether it fits in an
// int64. It is taken exactly, so that it fits when the whole sum does,
// though the sum of some of the amounts may not.
func sumCents(amounts []int64) (int64, bool) {
	return netCents(amounts, nil)
}

// netCents returns the sum of plus less the sum of minus, in cents, and
// whether it fits in an int64, taken exactly as sumCents takes a sum.
func netCents(plus, minus []int64) (int64, bool) {
	sum := new(big.Int)
	for _, c := range plus {
		sum.Add(sum, big.NewInt(c))
	}
	for _, c := range minus {
		sum.Sub(sum, big.NewInt(c))
	}
	return sum.Int64(), sum.IsInt64()
}

// formatCents writes an amount in cents as dollars with two places.
func formatCents(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, c/100, c%100)
}

// formatDollars writes v, dollars as Schwab sent them, with two places, or
// with every place it needs when it has more.
func formatDollars(v float64) string {
	whole, places, _ := strings.Cut(strconv.FormatFloat(v, 'f', -1, 64), ".")
	if len(places) < 2 {
		places += strings.Repeat("0", 2-len(places))
	}
	return whole + "." + places
}

// formatMicros writes a quantity in millionths as units, with the places
// it needs.
func formatMicros(m int64) string {
	sign := ""
	if m < 0 {
		sign, m = "-", -m
	}
	return sign + strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%06d", m/1_000_000, m%1_000_000), "0"), ".")
}
