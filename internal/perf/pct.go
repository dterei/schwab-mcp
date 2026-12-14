package perf

import (
	"fmt"
	"math"
	"strconv"
)

// maxRate is the bound of a rate that perf gives, as a fraction: under it,
// x*1e8 rounds to an integer of at most 1e15 either way, which a float64
// holds exactly, and whose millionths are written in 15 digits or fewer,
// with no exponent. The largest figures under it round to 1e15 itself.
const maxRate = 1e7

// inRange reports whether perf gives x as a rate: x is finite and under
// maxRate either way.
func inRange(x float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0) && math.Abs(x) < maxRate
}

// Pct returns x, a fraction, as a percent rounded to 6 places,
// math.Round(x*1e8)/1e6, written as the shortest decimal that reads back
// as that float64, which has 6 places or fewer and no exponent, and with
// -0 written as 0: 0.013052182152871072 is 1.305218. ok is false, and s
// "", unless x is finite and under 1e7 either way, as the rates that perf
// gives are.
func Pct(x float64) (s string, ok bool) {
	if !inRange(x) {
		return "", false
	}
	v := math.Round(x*1e8) / 1e6
	if v == 0 {
		v = 0 // not -0
	}
	return strconv.FormatFloat(v, 'f', -1, 64), true
}

// PctText writes the percent that Pct gives of x rounded half away from
// zero to 2 places, with "%": 1.305 is 1.31% and -0.00004 is 0.00%. It
// rounds the integer that Pct rounds x*1e8 to, never the float64, so that
// it is always Pct's figure rounded, as a reader of the two side by side
// would round it. It is "" when Pct gives none.
func PctText(x float64) string {
	if !inRange(x) {
		return ""
	}
	n := int64(math.Round(x * 1e8)) // millionths of a percent
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	m := (n + 5000) / 10000 // hundredths of a percent
	if m == 0 {
		sign = ""
	}
	return fmt.Sprintf("%s%d.%02d%%", sign, m/100, m%100)
}
