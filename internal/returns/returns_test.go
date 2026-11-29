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
// neither has the period (MD-D: Modified Dietz would give -115%).
func TestTimeWeightedNegativeCapital(t *testing.T) {
	r, _ := TimeWeighted([]Value{{"2024-05-31", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-02", -2000}})
	if r.Undefined == "" || r.UndefinedOn != "2024-06-30" {
		t.Errorf("%+v", r)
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
	_ = nytime.Date("")
}
