package returns

import (
	"errors"
	"math"
	"testing"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The vectors' exact values were computed in 50-digit arithmetic or exact
// fractions, independently of this package; some are Portfolio
// Performance's (PP), Excel's, LibreOffice's or numpy-financial's
// documented examples, as each says.

// near reports whether got is within tol of want.
func near(got, want, tol float64) bool { return math.Abs(got-want) <= tol }

// PP's ClientIndexTest.testExcelSample: one account, deposits and
// removals the flows, interest and fees part of the return; each day's
// return, and the cumulative, to PP's figures and the exact ones.
func TestTimeWeightedDaily(t *testing.T) {
	values := []Value{
		{"2011-12-31", 10000.00},
		{"2012-01-01", 10230.00},
		{"2012-01-02", 10630.00},
		{"2012-01-03", 9995.59},
		{"2012-01-04", 10289.58},
		{"2012-01-05", 10583.57},
		{"2012-01-06", 16179.56},
		{"2012-01-07", 11600.00},
		{"2012-01-08", 10596.15},
	}
	flows := []Flow{
		{"2011-12-31", 10000},
		{"2012-01-02", 200},
		{"2012-01-03", -400},
		{"2012-01-06", 5400},
		{"2012-01-07", -3697.04},
	}
	cumulative := []float64{
		0.023000000000000, 0.042616490891659, 0.019624982742090, 0.049614162838147,
		0.079603342934204, 0.092841402965954, 0.033231970141729, -0.056182677550234,
	}
	for i, want := range cumulative {
		r, err := TimeWeighted(values[:i+2], flows)
		if err != nil {
			t.Fatal(err)
		}
		if r.Undefined != "" || !near(r.Return, want, 1e-12) || r.Approximate() || r.Inception != "" {
			t.Errorf("to %s: %+v, want %.15f", values[i+1].Day, r, want)
		}
	}
}

// A deposit on the last day is neutral, and one on the first day is part
// of the opening value (PP's ClientIndexTest, TV-2a and TV-2b).
func TestTimeWeightedEnds(t *testing.T) {
	values := []Value{{"2012-01-01", 10000}, {"2012-01-02", 11000}, {"2012-01-09", 11000}, {"2012-01-10", 21000}}
	r, _ := TimeWeighted(values, []Flow{{"2012-01-01", 10000}, {"2012-01-10", 10000}})
	if !near(r.Return, 0.1, 1e-12) || r.Approximate() {
		t.Errorf("a last day's deposit: %+v", r)
	}
}

// Before anything is held, days count for nothing, and the return starts
// at its inception; after an account is emptied, days count for nothing
// again.
func TestTimeWeightedInceptionAndClose(t *testing.T) {
	values := []Value{
		{"2024-01-01", 0},
		{"2024-01-02", 0},
		{"2024-01-03", 1000},
		{"2024-01-04", 1100},
		{"2024-01-05", 0},
		{"2024-01-06", 0},
	}
	flows := []Flow{{"2024-01-03", 1000}, {"2024-01-05", -1100}}
	r, err := TimeWeighted(values, flows)
	if err != nil {
		t.Fatal(err)
	}
	if r.Undefined != "" || !near(r.Return, 0.1, 1e-12) || r.Inception != "2024-01-02" {
		t.Errorf("%+v", r)
	}
}

// A run of days without a value that starts from nothing starts on the day
// before its first flow, its Inception, as though its days had been valued
// at 0: a Monday's deposit after a Friday of nothing makes a day's step,
// exact, not a gap that spreads the day's 1% over the weekend.
func TestTimeWeightedFromNothingInGap(t *testing.T) {
	flows := []Flow{{"2024-01-08", 1000}}
	r, err := TimeWeighted([]Value{{"2024-01-05", 0}, {"2024-01-08", 1010}}, flows)
	if err != nil {
		t.Fatal(err)
	}
	if r.Undefined != "" || !near(r.Return, 0.01, 1e-15) || r.Inception != "2024-01-07" || r.Approximate() {
		t.Errorf("a Monday's deposit: %+v", r)
	}
	daily, _ := TimeWeighted([]Value{{"2024-01-05", 0}, {"2024-01-06", 0}, {"2024-01-07", 0}, {"2024-01-08", 1010}}, flows)
	if daily.Return != r.Return || daily.Inception != r.Inception {
		t.Errorf("valued each day: %+v, not %+v", daily, r)
	}
	// Twenty days of nothing, then a deposit: Modified Dietz from the day
	// before it gives 100/1000, where over the whole run it gave 3/11.
	r, _ = TimeWeighted([]Value{{"2024-01-01", 0}, {"2024-01-31", 1100}}, []Flow{{"2024-01-21", 1000}})
	if r.Undefined != "" || !near(r.Return, 0.1, 1e-15) || r.Inception != "2024-01-20" ||
		len(r.Gaps) != 1 || r.Gaps[0] != (Gap{From: "2024-01-20", To: "2024-01-31", Large: true}) {
		t.Errorf("a deposit within a month: %+v", r)
	}
}

// A run of days without a value that ends with nothing after a flow out
// ends on that flow's day, the flow taken to have emptied the portfolio;
// the run is listed in Gaps for that assumption, however short what is
// left of it. A last flow in empties nothing.
func TestTimeWeightedToNothingInGap(t *testing.T) {
	r, _ := TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-10", -1100}})
	if r.Undefined != "" || !near(r.Return, 0.1, 1e-15) || len(r.Gaps) != 1 ||
		r.Gaps[0] != (Gap{From: "2024-05-31", To: "2024-06-30", Large: true}) {
		t.Errorf("emptied within a month: %+v", r)
	}
	// Emptied the day after the last value: the return is that day's, and
	// the run is still a gap.
	r, _ = TimeWeighted([]Value{{"2024-06-09", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-10", -1100}})
	if r.Undefined != "" || !near(r.Return, 0.1, 1e-15) || len(r.Gaps) != 1 ||
		r.Gaps[0] != (Gap{From: "2024-06-09", To: "2024-06-30", Large: true}) {
		t.Errorf("emptied the next day: %+v", r)
	}
	// MD-D's 2,000 out of 1,000 is then a gain of 100% in two days, not an
	// average capital below 0.
	r, _ = TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-02", -2000}})
	if r.Undefined != "" || !near(r.Return, 1, 1e-15) || len(r.Gaps) != 1 || !r.Gaps[0].Large {
		t.Errorf("MD-D: %+v", r)
	}
	// A last flow in: Modified Dietz over the whole run, 50/285.
	r, _ = TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-10", -1100}, {"2024-06-20", 50}})
	if r.Undefined != "" || !near(r.Return, 10.0/57, 1e-15) || len(r.Gaps) != 1 {
		t.Errorf("a last flow in: %+v", r)
	}
}

// A period in which nothing was held has no return, not a return of 0.
func TestTimeWeightedNothingHeld(t *testing.T) {
	r, err := TimeWeighted([]Value{{"2024-01-01", 0}, {"2024-01-15", 0}, {"2024-01-31", 0}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Undefined == "" || r.UndefinedOn != "2024-01-31" || r.Inception != "" || r.Approximate() {
		t.Errorf("%+v", r)
	}
}

// A value without anything held or put in, as interest on nothing, has no
// return: PP counts it as 0 with a warning.
func TestTimeWeightedNoBase(t *testing.T) {
	r, err := TimeWeighted([]Value{{"2012-01-01", 0}, {"2012-01-02", 100}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Undefined == "" || r.UndefinedOn != "2012-01-02" {
		t.Errorf("%+v", r)
	}
}

// One day's flows in and out are counted apart, in from the day's start
// and out from its end, as PP counts them (TWR-A: 1/30, where netting them
// would give 1/26 or 1/20).
func TestTimeWeightedOneDayTiming(t *testing.T) {
	r, _ := TimeWeighted([]Value{{"2024-01-01", 1000}, {"2024-01-02", 1350}}, []Flow{{"2024-01-02", 500}, {"2024-01-02", -200}})
	if !near(r.Return, 1.0/30, 1e-15) {
		t.Errorf("%+v", r)
	}
}

// Days without a value and without a flow need nothing: the return over
// them is exact. A flow among them makes a Modified Dietz sub-period, an
// approximation, listed, and flagged when the flow is large.
func TestTimeWeightedGaps(t *testing.T) {
	r, _ := TimeWeighted([]Value{{"2024-01-05", 1000}, {"2024-01-08", 1100}}, nil)
	if !near(r.Return, 0.1, 1e-15) || r.Approximate() {
		t.Errorf("a weekend: %+v", r)
	}
	// MD-C: 1,000 flat for 29 days, then 100,000 deposited, which earns
	// 0.495% on the last day. Modified Dietz gives 3/46.
	r, _ = TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-30", 101500}}, []Flow{{"2024-06-29", 100000}})
	if !near(r.Return, 3.0/46, 1e-15) || len(r.Gaps) != 1 || !r.Gaps[0].Large ||
		r.Gaps[0] != (Gap{From: "2024-05-31", To: "2024-06-30", Large: true}) {
		t.Errorf("a large flow in a gap: %+v", r)
	}
	// With a value on the day before the flow, the return is exact.
	r, _ = TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-28", 1000}, {"2024-06-29", 101000}, {"2024-06-30", 101500}},
		[]Flow{{"2024-06-29", 100000}})
	if !near(r.Return, 101500.0/101000-1, 1e-15) || r.Approximate() {
		t.Errorf("valued at the flow: %+v", r)
	}
}

// A sub-period whose average capital is not positive has no return, and
// neither has the period (MD-D with 100 left at its end, which is then no
// close: Modified Dietz would give -127%).
func TestTimeWeightedNegativeCapital(t *testing.T) {
	r, _ := TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-30", 100}}, []Flow{{"2024-06-02", -2000}})
	if r.Undefined == "" || r.UndefinedOn != "2024-06-30" {
		t.Errorf("%+v", r)
	}
}

// A day or sub-period that loses more than all there was, 1 + r below 0,
// leaves the period without a return from its end: chained, a later gain
// would lower the return. A loss of all there was, -100%, is a return.
func TestTimeWeightedLossOfMoreThanAll(t *testing.T) {
	// 1,000 to -100 is -110%; the next day's 10% does not count.
	r, _ := TimeWeighted([]Value{{"2024-01-01", 1000}, {"2024-01-02", -100}, {"2024-01-03", 1100}}, []Flow{{"2024-01-03", 1100}})
	if r.Undefined == "" || r.UndefinedOn != "2024-01-02" {
		t.Errorf("a day: %+v", r)
	}
	// A large deposit and a loss within a month: Modified Dietz gives
	// -7000/6333.33, -110.5%, and the next day's 50% does not count.
	r, _ = TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-30", 4000}, {"2024-07-01", 6000}}, []Flow{{"2024-06-15", 10000}})
	if r.Undefined == "" || r.UndefinedOn != "2024-06-30" || len(r.Gaps) != 1 {
		t.Errorf("a sub-period: %+v", r)
	}
	r, _ = TimeWeighted([]Value{{"2024-01-01", 1000}, {"2024-01-02", 0}}, nil)
	if r.Undefined != "" || r.Return != -1 {
		t.Errorf("a loss of all: %+v", r)
	}
}

// Modified Dietz with flows in from the start of their day and out from
// its end (the TV-5 vectors' mixed rule).
func TestModifiedDietz(t *testing.T) {
	for _, tc := range []struct {
		name       string
		start, end Value
		flows      []Flow
		want       float64
		undefined  bool
	}{
		{"MD-A", Value{"2024-01-31", 100000}, Value{"2024-02-29", 112000}, []Flow{{"2024-02-10", 10000}}, 29.0 / 1550, false},
		{
			"MD-B",
			Value{"2023-12-31", 50000},
			Value{"2024-03-31", 68000},
			[]Flow{{"2024-01-15", 20000}, {"2024-03-01", -5000}},
			91.0 / 1980, false,
		},
		{"MD-C", Value{"2024-05-31", 1000}, Value{"2024-06-30", 101500}, []Flow{{"2024-06-29", 100000}}, 3.0 / 46, false},
		{"MD-D", Value{"2024-05-31", 1000}, Value{"2024-06-30", 0}, []Flow{{"2024-06-02", -2000}}, 0, true},
		{"MD-E", Value{"2024-05-31", 0}, Value{"2024-06-30", 5000}, []Flow{{"2024-06-30", 5000}}, 0, false},
		{
			"TWR-A",
			Value{"2024-01-01", 1000},
			Value{"2024-01-02", 1350},
			[]Flow{{"2024-01-02", 500}, {"2024-01-02", -200}},
			1.0 / 30, false,
		},
		{
			"a flow on the first day is the opening value's",
			Value{"2024-01-01", 1000},
			Value{"2024-01-02", 1100},
			[]Flow{{"2024-01-01", 500}},
			0.1, false,
		},
	} {
		got, err := ModifiedDietz(tc.start, tc.end, tc.flows)
		if tc.undefined != (err != nil) || !tc.undefined && !near(got, tc.want, 1e-15) {
			t.Errorf("%s: %v, %v; want %.15f", tc.name, got, err, tc.want)
		}
	}
}

// XIRR against documented examples and exact roots.
func TestXIRR(t *testing.T) {
	for _, tc := range []struct {
		name string
		cash []Flow
		want float64
	}{
		{"X-PP1", []Flow{{"2010-01-01", -200}, {"2010-12-31", 210}}, 0.050140750290978},
		{"X-PP2", []Flow{
			{"2002-11-30", -4398},
			{"2007-06-11", 200},
			{"2008-05-11", 270},
			{"2009-05-01", 280},
			{"2010-06-01", 280},
			{"2011-05-02", 300},
			{"2012-04-30", 330},
			{"2012-12-06", 14508},
		}, 0.144438989471583},
		{
			"X-PP3, a rate near -100%",
			[]Flow{{"2019-05-24", -1560.94}, {"2020-01-13", -1160}, {"2020-06-29", 42.80}},
			-0.999251643421538,
		},
		{"Excel's example", []Flow{
			{"2008-01-01", -10000},
			{"2008-03-01", 2750},
			{"2008-10-30", 4250},
			{"2009-02-15", 3250},
			{"2009-04-01", 2750},
		}, 0.373362533518832},
		{"LibreOffice's example", []Flow{
			{"2001-01-01", -10000},
			{"2001-02-01", 2000},
			{"2001-03-15", 2500},
			{"2001-05-12", 5000},
			{"2001-08-10", 1000},
		}, 0.182843485820784},
		{"under a year", []Flow{{"2024-01-01", -1000}, {"2024-07-01", 1050}}, 0.102795595421699},
		{"numpy-financial's -100, 39, 59, 55, 20", []Flow{
			{"2021-01-01", -100},
			{"2022-01-01", 39},
			{"2023-01-01", 59},
			{"2024-01-01", 55},
			{"2024-12-31", 20},
		}, 0.280948421159961},
		{"numpy-financial's -100, 0, 0, 74", []Flow{{"2021-01-01", -100}, {"2024-01-01", 74}}, -0.095495830348973},
		{
			"numpy-financial's -100, 100, 0, 7",
			[]Flow{{"2021-01-01", -100}, {"2022-01-01", 100}, {"2024-01-01", 7}},
			0.062058485629929,
		},
		{
			"out of order, one day's cash added",
			[]Flow{{"2010-12-31", 110}, {"2010-01-01", -200}, {"2010-12-31", 100}},
			0.050140750290978,
		},
	} {
		got, err := XIRR(tc.cash)
		if err != nil || !near(got, tc.want, 1e-12) {
			t.Errorf("%s: %.15f, %v; want %.15f", tc.name, got, err, tc.want)
		}
	}
}

// XIRR without a rate, or with several.
func TestXIRRUndefined(t *testing.T) {
	if _, err := XIRR([]Flow{{"2021-01-01", -100}, {"2022-01-01", -50}}); !errors.Is(err, ErrNoSignChange) {
		t.Errorf("all paid: %v", err)
	}
	if _, err := XIRR([]Flow{{"2021-01-01", 42.5}}); !errors.Is(err, ErrNoSignChange) {
		t.Errorf("one amount: %v", err)
	}
	if _, err := XIRR(nil); !errors.Is(err, ErrNoSignChange) {
		t.Errorf("nothing: %v", err)
	}
	for _, tc := range []struct {
		name  string
		cash  []Flow
		roots []float64
	}{
		{"X-1", []Flow{{"2021-01-01", -100}, {"2022-01-01", 230}, {"2023-01-01", -132}}, []float64{0.1, 0.2}},
		{
			"numpy-financial's -100, 100, 0, -7",
			[]Flow{{"2021-01-01", -100}, {"2022-01-01", 100}, {"2024-01-01", -7}},
			[]float64{-0.678894373632, -0.083299666185},
		},
		{"numpy-financial's -5, 10.5, 1, -8, 1", []Flow{
			{"2021-01-01", -5},
			{"2022-01-01", 10.5},
			{"2023-01-01", 1},
			{"2024-01-01", -8},
			{"2024-12-31", 1},
		}, []float64{-0.870201247485, 0.088598338528, 0.709559527686}},
	} {
		_, err := XIRR(tc.cash)
		var m *MultipleRootsError
		if !errors.As(err, &m) || len(m.Roots) != len(tc.roots) {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		for i, r := range tc.roots {
			if !near(m.Roots[i], r, 1e-11) {
				t.Errorf("%s: root %d is %.15f, want %.12f", tc.name, i, m.Roots[i], r)
			}
		}
	}
}

// XIRR finds rates closer together than its steps, between which the
// value crosses 0 and comes back without a change of sign at the steps:
// such cash fits several rates, and has no money-weighted return. Cash
// whose value only comes near 0 still fits none.
func TestXIRRCloseRoots(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cash  []Flow
		roots []float64
	}{
		// The value times (1 + r)^2 is -1000(u - 1.1)(u - 1.102), u = 1 + r.
		{"10% and 10.2%", []Flow{{"2021-01-01", -1000}, {"2022-01-01", 2202}, {"2023-01-01", -1212.20}}, []float64{0.1, 0.102}},
		// The value times (1 + r)^3 is -1000(u - 1.1)(u - 1.102)(u - 1.5).
		{"10%, 10.2% and 50%", []Flow{
			{"2021-01-01", -1000},
			{"2022-01-01", 3702},
			{"2023-01-01", -4515.20},
			{"2024-01-01", 1818.30},
		}, []float64{0.1, 0.102, 0.5}},
	} {
		_, err := XIRR(tc.cash)
		var m *MultipleRootsError
		if !errors.As(err, &m) || len(m.Roots) != len(tc.roots) {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		for i, r := range tc.roots {
			if !near(m.Roots[i], r, 1e-11) {
				t.Errorf("%s: root %d is %.15f, want %.12f", tc.name, i, m.Roots[i], r)
			}
		}
	}
	// The second as an account's: 1,000 at the start, 3,702 out, 4,515.20
	// in, 1,818.30 at the end.
	m, err := MoneyWeighted(Value{"2021-01-01", 1000}, Value{"2024-01-01", 1818.30},
		[]Flow{{"2022-01-01", -3702}, {"2023-01-01", 4515.20}})
	if err != nil || m.Undefined == "" || len(m.Roots) != 3 {
		t.Errorf("an account's: %+v, %v", m, err)
	}
	// The value times (1 + r)^2 is -100u^2 + 230u - 133, at most -0.75.
	if _, err := XIRR([]Flow{{"2021-01-01", -100}, {"2022-01-01", 230}, {"2023-01-01", -133}}); !errors.Is(err, ErrNoRoot) {
		t.Errorf("near 0: %v", err)
	}
}

// The money-weighted return: -V_S, the flows reversed, +V_E; the period's
// return is over the days from the first cash, so not over an empty start.
func TestMoneyWeighted(t *testing.T) {
	m, err := MoneyWeighted(Value{"2024-01-01", 1000}, Value{"2024-07-01", 1050}, nil)
	if err != nil || m.Undefined != "" || !near(m.Annual, 0.102795595421699, 1e-12) || !near(m.Period, 0.05, 1e-12) ||
		m.Base != "2024-01-01" {
		t.Errorf("under a year: %+v, %v", m, err)
	}
	// Nothing at the start: the base is the first deposit's day, and a
	// deposit on the first day is in the opening value, not a flow.
	m, _ = MoneyWeighted(Value{"2023-12-31", 0}, Value{"2024-12-30", 110}, []Flow{{"2024-06-30", 100}})
	if m.Base != "2024-06-30" || !near(m.Period, 0.1, 1e-12) {
		t.Errorf("from nothing: %+v", m)
	}
	// All paid in, and nothing at the end: no rate fits.
	m, _ = MoneyWeighted(Value{"2021-01-01", 0}, Value{"2023-01-01", 0}, []Flow{{"2022-01-01", 230}})
	if m.Undefined == "" {
		t.Errorf("all paid in: %+v", m)
	}
}

// Over fewer days than a year, XIRR searches by the return over the days,
// not by the annual rate, so an ordinary day or week has its money-weighted
// return, whose annual rate is far beyond the range searched over a year.
// The period's return comes from ln(1 + rate), so that it is the day's
// even when the annual rate rounds to -100%.
func TestMoneyWeightedShortPeriods(t *testing.T) {
	for _, tc := range []struct {
		name           string
		end            Value
		annual, period float64
	}{
		{"a day's 3%", Value{"2024-01-02", 1030}, 48481.724527501361858, 0.03},
		{"a day's -7%", Value{"2024-01-02", 930}, -0.999999999996864720793, -0.07},
		{"a week's 25%", Value{"2024-01-08", 1250}, 113021.514196609682532, 0.25},
		{"a day's -20%", Value{"2024-01-02", 800}, -1, -0.2},
	} {
		m, err := MoneyWeighted(Value{"2024-01-01", 1000}, tc.end, nil)
		if err != nil || m.Undefined != "" || !near(m.Annual, tc.annual, 1e-12*math.Max(1, math.Abs(tc.annual))) ||
			!near(m.Period, tc.period, 1e-12) {
			t.Errorf("%s: %+v, %v", tc.name, m, err)
		}
	}
	if x, err := XIRR([]Flow{{"2024-01-01", -1000}, {"2024-01-02", 1030}}); err != nil || !near(x, 48481.724527501361858, 1e-12*48481.7) {
		t.Errorf("XIRR of a day's 3%%: %v, %v", x, err)
	}
}

// The period's money-weighted return is over the days of cash, from the
// first day whose cash does not add up to 0 to the last: not over months
// after an account was emptied, nor from a day whose flows cancel, or
// cancel but for the rounding of their dollars.
func TestMoneyWeightedDaysOfCash(t *testing.T) {
	m, _ := MoneyWeighted(Value{"2023-01-01", 1000}, Value{"2024-01-01", 0}, []Flow{{"2023-01-31", -1100}})
	if m.Undefined != "" || m.Base != "2023-01-01" || !near(m.Annual, 2.188680476905303383, 1e-12) ||
		!near(m.Period, 0.1, 1e-12) {
		t.Errorf("emptied early: %+v", m)
	}
	m, _ = MoneyWeighted(Value{"2024-01-01", 0}, Value{"2024-12-30", 1100},
		[]Flow{{"2024-01-10", 1000}, {"2024-01-10", -1000}, {"2024-06-30", 1000}})
	if m.Undefined != "" || m.Base != "2024-06-30" || !near(m.Annual, 0.209369971088127853, 1e-12) ||
		!near(m.Period, 0.1, 1e-12) {
		t.Errorf("a day whose flows cancel: %+v", m)
	}
	m, _ = MoneyWeighted(Value{"2024-01-01", 0}, Value{"2024-12-30", 1100},
		[]Flow{{"2024-01-10", 100.10}, {"2024-01-10", 200.20}, {"2024-01-10", -300.30}, {"2024-06-30", 1000}})
	if m.Undefined != "" || m.Base != "2024-06-30" || !near(m.Annual, 0.209369971088127853, 1e-12) ||
		!near(m.Period, 0.1, 1e-12) {
		t.Errorf("a day whose flows cancel but for their dollars' rounding: %+v", m)
	}
}

// Annualized does not annualize under 365 days, as GIPS asks; PerAnnum
// does, as PP's p.a. does.
func TestAnnualized(t *testing.T) {
	for _, tc := range []struct {
		r          float64
		days       int
		gips, pa   float64
		annualized bool
	}{
		{0.30, 730, 0.140175425099138, 0.140175425099138, true},
		{0.02, 31, 0.02, 0.262583434292147, false},
		{-0.056182677550234, 8, -0.056182677550234, -0.928507177573455, false},
		{0.10, 366, 0.099713585934141, 0.099713585934141, true},
	} {
		got, ok := Annualized(tc.r, tc.days)
		if ok != tc.annualized || !near(got, tc.gips, 1e-12) || !near(PerAnnum(tc.r, tc.days), tc.pa, 1e-12) {
			t.Errorf("%v over %d days: %v, %v, p.a. %v", tc.r, tc.days, got, ok, PerAnnum(tc.r, tc.days))
		}
	}
	if !math.IsNaN(PerAnnum(0.1, 0)) {
		t.Error("p.a. over no days")
	}
}

// Bad input is refused, not computed.
func TestRefused(t *testing.T) {
	for _, values := range [][]Value{
		nil,
		{{"2024-01-01", 1}},
		{{"2024-01-02", 1}, {"2024-01-01", 1}},
		{{"2024-01-01", 1}, {"2024-01-01", 2}},
		{{"2024-13-01", 1}, {"2024-12-01", 2}},
		{{"2024-01-01", math.NaN()}, {"2024-01-02", 1}},
	} {
		if _, err := TimeWeighted(values, nil); err == nil {
			t.Errorf("%v was taken", values)
		}
	}
	if _, err := XIRR([]Flow{{"x", 1}, {"2024-01-01", -1}}); err == nil {
		t.Error("a bad day was taken")
	}
	if _, err := ModifiedDietz(Value{"2024-01-02", 1}, Value{"2024-01-01", 1}, nil); err == nil {
		t.Error("a period that ends before it starts was taken")
	}
	if _, err := ModifiedDietz(Value{"2024-01-01", math.NaN()}, Value{"2024-01-31", 1}, nil); err == nil {
		t.Error("a start that is not a number was taken")
	}
	if _, err := ModifiedDietz(Value{"2024-01-01", 1}, Value{"2024-01-31", math.Inf(1)}, nil); err == nil {
		t.Error("an end that is not a number was taken")
	}
	for _, day := range []nytime.Date{"2024-01-01", "2023-12-01"} {
		start, end := Value{"2024-01-01", 1000}, Value{day, 1100}
		_, md := ModifiedDietz(start, end, nil)
		if _, err := MoneyWeighted(start, end, nil); err == nil || md == nil || err.Error() != md.Error() {
			t.Errorf("a money-weighted period to %s: %v, where Modified Dietz says %v", day, err, md)
		}
	}
	_ = nytime.Date("")
}
