package valuation

import (
	"fmt"
	"math/big"
	"strconv"
)

// Money is integer cents, and a quantity integer millionths (D35): a value
// is the product of a quantity and a price, each as the input holds it,
// taken exactly in big.Rat and rounded half away from zero to the cent
// once per holding, as the store's exports round a share transfer's value.

// hundred is the cents of a dollar, and million the millionths of a unit.
var (
	hundred = big.NewRat(100, 1)
	million = big.NewRat(1_000_000, 1)
)

// roundCents returns r, an amount in dollars, in cents, rounded half away
// from zero, and whether that fits in an int64.
func roundCents(r *big.Rat) (int64, bool) {
	n, err := strconv.ParseInt(new(big.Rat).Mul(r, hundred).FloatString(0), 10, 64)
	return n, err == nil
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
	if p == nil || basis.Num <= 0 || basis.Den <= 0 {
		return 0, false
	}
	v := new(big.Rat).SetFrac64(micros, 1)
	v.Quo(v, million).Mul(v, p).Mul(v, big.NewRat(basis.Num, basis.Den))
	return roundCents(v)
}

// formatCents writes an amount in cents as dollars with two places.
func formatCents(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, c/100, c%100)
}
