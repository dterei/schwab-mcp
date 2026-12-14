package perf

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

// Pct writes a fraction as a percent rounded to 6 places, with no
// exponent and no -0, and gives none of a figure that is not finite or not
// under 1e7, while the largest figure under it, whose x*1e8 rounds to 1e15
// itself, is written exactly; PctText writes Pct's figure rounded half
// away from zero to 2 places, so that a half-way figure of the JSON rounds
// up in the text whatever its float64, and a figure that rounds to 0 has
// no sign.
func TestPct(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		x         float64
		pct, text string
	}{
		{0.013052182152871072, "1.305218", "1.31%"},
		{-1e-12, "0", "0.00%"},
		{4.99999e-6, "0.0005", "0.00%"},
		{1e-7, "0.00001", "0.00%"},
		{9.99e6, "999000000", "999000000.00%"},
		{-9.99e6, "-999000000", "-999000000.00%"},
		{math.Nextafter(1e7, 0), "1000000000", "1000000000.00%"},
		{math.Nextafter(-1e7, 0), "-1000000000", "-1000000000.00%"},
		{-0.00004, "-0.004", "0.00%"},
		{-0.0024285189, "-0.242852", "-0.24%"},
		{0.01305, "1.305", "1.31%"},
		{0.01315, "1.315", "1.32%"},
		{0.01325, "1.325", "1.33%"},
		{-0.01315, "-1.315", "-1.32%"},
		{0.013050000049, "1.305", "1.31%"},
		{0.0130499996, "1.305", "1.31%"},
		{0.02125000004, "2.125", "2.13%"},
		{-1, "-100", "-100.00%"},
		{math.NaN(), "", ""},
		{math.Inf(1), "", ""},
		{math.Inf(-1), "", ""},
		{1e7, "", ""},
		{-1e7, "", ""},
	} {
		got, ok := Pct(tc.x)
		if got != tc.pct || ok != (tc.pct != "") || PctText(tc.x) != tc.text {
			t.Errorf("%v: Pct %q, %v and PctText %q, want %q and %q", tc.x, got, ok, PctText(tc.x), tc.pct, tc.text)
		}
	}

	// Seeded figures of every size under 1e7, and figures a little either
	// side of half of a millionth of a percent and of half of a hundredth.
	rnd := rand.New(rand.NewPCG(3, 5))
	for i := range 10_000 {
		x := math.Pow(10, -10+17*rnd.Float64())
		if i%3 == 0 {
			n := rnd.Int64N(1_000_000_000)*10_000 + 5_000 // a half-way figure of the text
			x = (float64(n) + []float64{0, 0.49, -0.49, 0.5}[rnd.IntN(4)]) / 1e8
		}
		if rnd.IntN(2) == 0 {
			x = -x
		}
		if x <= -1e7 || x >= 1e7 {
			continue
		}
		s, ok := Pct(x)
		v, err := strconv.ParseFloat(s, 64)
		want := math.Round(x*1e8) / 1e6
		places := 0
		if dot := strings.IndexByte(s, '.'); dot >= 0 {
			places = len(s) - dot - 1
		}
		if !ok || err != nil || v != want || strings.ContainsAny(s, "eE") || places > 6 {
			t.Fatalf("Pct(%v) = %q, %v, %v; want %v, with 6 places or fewer and no exponent", x, s, ok, err, want)
		}
		// The text is the decimal that Pct writes rounded half away from
		// zero to 2 places, read exactly.
		r, _ := new(big.Rat).SetString(s)
		hundredths := new(big.Rat).Mul(new(big.Rat).Abs(r), big.NewRat(100, 1))
		m := new(big.Int).Quo(new(big.Int).Add(new(big.Int).Mul(hundredths.Num(), big.NewInt(2)), hundredths.Denom()),
			new(big.Int).Mul(hundredths.Denom(), big.NewInt(2)))
		text := new(big.Rat).SetFrac(m, big.NewInt(100)).FloatString(2) + "%"
		if r.Sign() < 0 && m.Sign() != 0 {
			text = "-" + text
		}
		if got := PctText(x); got != text {
			t.Fatalf("PctText(%v) = %q, Pct %q; want %q", x, got, s, text)
		}
	}
}
