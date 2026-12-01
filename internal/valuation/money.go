package valuation

import (
	"fmt"
	"math/big"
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
	n := new(big.Int).Mul(r.Num(), big.NewInt(100))
	q, m := new(big.Int).QuoRem(n, r.Denom(), new(big.Int))
	if m.Abs(m).Lsh(m, 1).Cmp(r.Denom()) >= 0 {
		q.Add(q, big.NewInt(int64(n.Sign())))
	}
	return q.Int64(), q.IsInt64()
}

// dollarCents returns v, dollars as Schwab sent them, in cents, rounded
// half away from zero from the exact value of the float, and whether it
// is a number that fits.
func dollarCents(v float64) (int64, bool) {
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
	v := new(big.Rat).SetFrac64(micros, 1)
	v.Quo(v, million).Mul(v, price).Mul(v, big.NewRat(basis.Num, basis.Den))
	return roundCents(v)
}

// addCents returns a plus b, in cents, and whether the sum fits in an
// int64.
func addCents(a, b int64) (int64, bool) {
	s := a + b
	return s, (a >= 0) != (b >= 0) || (s >= 0) == (a >= 0)
}

// formatCents writes an amount in cents as dollars with two places.
func formatCents(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, c/100, c%100)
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
