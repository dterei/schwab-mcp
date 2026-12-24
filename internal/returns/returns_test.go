package returns

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The vectors' exact values were computed in 50-digit arithmetic or exact
// fractions, independently of this package; some are Portfolio
// Performance's (PP), Excel's, LibreOffice's or numpy-financial's
// documented examples, as each says.

// near reports whether got is within tol of want.
func near(got, want, tol float64) bool { return math.Abs(got-want) <= tol }

// timeWeighted is TimeWeighted, and checks that a return's Counted are
// ordered, disjoint and joined where adjacent, start on Inception or From,
// end on Through or To and add up to Held, and that there are none when
// there is no return.
func timeWeighted(t *testing.T, values []Value, flows []Flow) (TWR, error) {
	t.Helper()
	r, err := TimeWeighted(values, flows)
	if err != nil {
		return r, err
	}
	if r.Undefined != "" {
		if r.Counted != nil {
			t.Errorf("no return, but Counted %v", r.Counted)
		}
		return r, nil
	}
	start, end := r.From, r.To
	if r.Inception != "" {
		start = r.Inception
	}
	if r.Through != "" {
		end = r.Through
	}
	days := 0
	for i, s := range r.Counted {
		n, _ := Days(s.From, s.To)
		if n <= 0 || i > 0 && s.From <= r.Counted[i-1].To {
			t.Errorf("Counted %v: %v is no run of days after the one before it", r.Counted, s)
		}
		days += n
	}
	if k := len(r.Counted); k == 0 || r.Counted[0].From != start || r.Counted[k-1].To != end || days != r.Held {
		t.Errorf("Counted %v, %d days, are not over (%s, %s] or do not add up to Held %d", r.Counted, days, start, end, r.Held)
	}
	return r, nil
}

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
		r, err := timeWeighted(t, values[:i+2], flows)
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
	r, _ := timeWeighted(t, values, []Flow{{"2012-01-01", 10000}, {"2012-01-10", 10000}})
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
	r, err := timeWeighted(t, values, flows)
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
	r, err := timeWeighted(t, []Value{{"2024-01-05", 0}, {"2024-01-08", 1010}}, flows)
	if err != nil {
		t.Fatal(err)
	}
	if r.Undefined != "" || !near(r.Return, 0.01, 1e-15) || r.Inception != "2024-01-07" || r.Approximate() {
		t.Errorf("a Monday's deposit: %+v", r)
	}
	daily, _ := timeWeighted(t, []Value{{"2024-01-05", 0}, {"2024-01-06", 0}, {"2024-01-07", 0}, {"2024-01-08", 1010}}, flows)
	if daily.Return != r.Return || daily.Inception != r.Inception {
		t.Errorf("valued each day: %+v, not %+v", daily, r)
	}
	// Twenty days of nothing, then a deposit: Modified Dietz from the day
	// before it gives 100/1000, where over the whole run it gave 3/11.
	r, _ = timeWeighted(t, []Value{{"2024-01-01", 0}, {"2024-01-31", 1100}}, []Flow{{"2024-01-21", 1000}})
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
	r, _ := timeWeighted(t, []Value{{"2024-05-31", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-10", -1100}})
	if r.Undefined != "" || !near(r.Return, 0.1, 1e-15) || len(r.Gaps) != 1 ||
		r.Gaps[0] != (Gap{From: "2024-05-31", To: "2024-06-30", Large: true}) {
		t.Errorf("emptied within a month: %+v", r)
	}
	// Emptied the day after the last value: the return is that day's, and
	// the run is still a gap.
	r, _ = timeWeighted(t, []Value{{"2024-06-09", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-10", -1100}})
	if r.Undefined != "" || !near(r.Return, 0.1, 1e-15) || len(r.Gaps) != 1 ||
		r.Gaps[0] != (Gap{From: "2024-06-09", To: "2024-06-30", Large: true}) {
		t.Errorf("emptied the next day: %+v", r)
	}
	// MD-D's 2,000 out of 1,000 is then a gain of 100% in two days, not an
	// average capital below 0.
	r, _ = timeWeighted(t, []Value{{"2024-05-31", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-02", -2000}})
	if r.Undefined != "" || !near(r.Return, 1, 1e-15) || len(r.Gaps) != 1 || !r.Gaps[0].Large {
		t.Errorf("MD-D: %+v", r)
	}
	// A last flow in: Modified Dietz over the whole run, 50/285.
	r, _ = timeWeighted(t, []Value{{"2024-05-31", 1000}, {"2024-06-30", 0}}, []Flow{{"2024-06-10", -1100}, {"2024-06-20", 50}})
	if r.Undefined != "" || !near(r.Return, 10.0/57, 1e-15) || len(r.Gaps) != 1 {
		t.Errorf("a last flow in: %+v", r)
	}
}

// A period in which nothing was held has no return, not a return of 0.
func TestTimeWeightedNothingHeld(t *testing.T) {
	r, err := timeWeighted(t, []Value{{"2024-01-01", 0}, {"2024-01-15", 0}, {"2024-01-31", 0}}, nil)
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
	r, err := timeWeighted(t, []Value{{"2012-01-01", 0}, {"2012-01-02", 100}}, nil)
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
	r, _ := timeWeighted(t, []Value{{"2024-01-01", 1000}, {"2024-01-02", 1350}}, []Flow{{"2024-01-02", 500}, {"2024-01-02", -200}})
	if !near(r.Return, 1.0/30, 1e-15) {
		t.Errorf("%+v", r)
	}
}

// Days without a value and without a flow need nothing: the return over
// them is exact. A flow among them makes a Modified Dietz sub-period, an
// approximation, listed, and flagged when the flow is large.
func TestTimeWeightedGaps(t *testing.T) {
	r, _ := timeWeighted(t, []Value{{"2024-01-05", 1000}, {"2024-01-08", 1100}}, nil)
	if !near(r.Return, 0.1, 1e-15) || r.Approximate() {
		t.Errorf("a weekend: %+v", r)
	}
	// MD-C: 1,000 flat for 29 days, then 100,000 deposited, which earns
	// 0.495% on the last day. Modified Dietz gives 3/46.
	r, _ = timeWeighted(t, []Value{{"2024-05-31", 1000}, {"2024-06-30", 101500}}, []Flow{{"2024-06-29", 100000}})
	if !near(r.Return, 3.0/46, 1e-15) || len(r.Gaps) != 1 || !r.Gaps[0].Large ||
		r.Gaps[0] != (Gap{From: "2024-05-31", To: "2024-06-30", Large: true}) {
		t.Errorf("a large flow in a gap: %+v", r)
	}
	// With a value on the day before the flow, the return is exact.
	r, _ = timeWeighted(t, []Value{{"2024-05-31", 1000}, {"2024-06-28", 1000}, {"2024-06-29", 101000}, {"2024-06-30", 101500}},
		[]Flow{{"2024-06-29", 100000}})
	if !near(r.Return, 101500.0/101000-1, 1e-15) || r.Approximate() {
		t.Errorf("valued at the flow: %+v", r)
	}
}

// A sub-period whose average capital is not positive has no return, and
// neither has the period (MD-D with 100 left at its end, which is then no
// close: Modified Dietz would give -127%); its run is not in Gaps.
func TestTimeWeightedNegativeCapital(t *testing.T) {
	r, _ := timeWeighted(t, []Value{{"2024-05-31", 1000}, {"2024-06-30", 100}}, []Flow{{"2024-06-02", -2000}})
	if r.Undefined == "" || r.UndefinedOn != "2024-06-30" || len(r.Gaps) != 0 {
		t.Errorf("%+v", r)
	}
}

// A day or sub-period that loses more than all there was, 1 + r below 0,
// leaves the period without a return from its end: chained, a later gain
// would lower the return. A sub-period's run is the last of Gaps, and
// ends on UndefinedOn. A loss of all there was, -100%, is a return.
func TestTimeWeightedLossOfMoreThanAll(t *testing.T) {
	// 1,000 to -100 is -110%; the next day's 10% does not count.
	r, _ := timeWeighted(t, []Value{{"2024-01-01", 1000}, {"2024-01-02", -100}, {"2024-01-03", 1100}}, []Flow{{"2024-01-03", 1100}})
	if r.Undefined == "" || r.UndefinedOn != "2024-01-02" {
		t.Errorf("a day: %+v", r)
	}
	// A large deposit and a loss within a month: Modified Dietz gives
	// -7000/6333.33, -110.5%, and the next day's 50% does not count.
	r, _ = timeWeighted(t, []Value{{"2024-05-31", 1000}, {"2024-06-30", 4000}, {"2024-07-01", 6000}}, []Flow{{"2024-06-15", 10000}})
	if r.Undefined == "" || r.UndefinedOn != "2024-06-30" || len(r.Gaps) != 1 ||
		r.Gaps[0] != (Gap{From: "2024-05-31", To: "2024-06-30", Large: true}) {
		t.Errorf("a sub-period: %+v", r)
	}
	r, _ = timeWeighted(t, []Value{{"2024-01-01", 1000}, {"2024-01-02", 0}}, nil)
	if r.Undefined != "" || r.Return != -1 {
		t.Errorf("a loss of all: %+v", r)
	}
}

// A time-weighted return that has no number gives its Cause, and as
// UndefinedFrom and UndefinedTo the first and the last day of the
// sub-period that has none, the days its Undefined names; it sets none of
// Inception, Through and Held, not even when it starts from nothing.
// Undefined's words are pinned as they stood before Cause was added. The
// cases are those of TestTimeWeightedNothingHeld, TestTimeWeightedNoBase,
// TestTimeWeightedNegativeCapital and TestTimeWeightedLossOfMoreThanAll; a
// day that loses more than all after one that counts; two sub-periods that
// start on the eve of a deposit into nothing; and two runs that end with
// nothing after a last flow out, where UndefinedTo is that flow's day and
// UndefinedOn the run's end.
func TestTimeWeightedCauses(t *testing.T) {
	for _, tc := range []struct {
		name         string
		values       []Value
		flows        []Flow
		cause        string
		from, to, on nytime.Date
		undefined    string
	}{
		{
			"nothing held",
			[]Value{{"2024-01-01", 0}, {"2024-01-15", 0}, {"2024-01-31", 0}},
			nil,
			NothingHeld, "2024-01-01", "2024-01-31", "2024-01-31",
			"nothing was held from 2024-01-01 to 2024-01-31, so there is no return",
		},
		{
			"no base",
			[]Value{{"2012-01-01", 0}, {"2012-01-02", 100}},
			nil,
			NoCapital, "2012-01-01", "2012-01-02", "2012-01-02",
			"the capital invested from 2012-01-01 to 2012-01-02 is 0.00, so the return has no meaning",
		},
		{
			"capital below 0",
			[]Value{{"2024-05-31", 1000}, {"2024-06-30", 100}},
			[]Flow{{"2024-06-02", -2000}},
			NoCapital, "2024-05-31", "2024-06-30", "2024-06-30",
			"the capital invested from 2024-05-31 to 2024-06-30 is -866.67, so the return has no meaning",
		},
		{
			"a day that loses more than all",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", -100}, {"2024-01-03", 1100}},
			[]Flow{{"2024-01-03", 1100}},
			LostAll, "2024-01-01", "2024-01-02", "2024-01-02",
			"from 2024-01-01 to 2024-01-02 the portfolio lost 110.00% of its capital, more than all of it, so the return has no meaning",
		},
		{
			"a sub-period that loses more than all",
			[]Value{{"2024-05-31", 1000}, {"2024-06-30", 4000}, {"2024-07-01", 6000}},
			[]Flow{{"2024-06-15", 10000}},
			LostAll, "2024-05-31", "2024-06-30", "2024-06-30",
			"from 2024-05-31 to 2024-06-30 the portfolio lost 110.53% of its capital, more than all of it, so the return has no meaning",
		},
		{
			"a day that loses more than all after a day's gain",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", 1100}, {"2024-01-03", -100}},
			nil,
			LostAll, "2024-01-02", "2024-01-03", "2024-01-03",
			"from 2024-01-02 to 2024-01-03 the portfolio lost 109.09% of its capital, more than all of it, so the return has no meaning",
		},
		// 100.00 in for all 11 days from the eve of its day, and 300.00 out
		// for 6 of them.
		{
			"capital below 0 after a deposit into nothing",
			[]Value{{"2024-01-01", 0}, {"2024-01-31", 10}},
			[]Flow{{"2024-01-21", 100}, {"2024-01-25", -300}},
			NoCapital, "2024-01-20", "2024-01-31", "2024-01-31",
			"the capital invested from 2024-01-20 to 2024-01-31 is -63.64, so the return has no meaning",
		},
		{
			"a loss of more than all after a deposit into nothing",
			[]Value{{"2024-01-01", 0}, {"2024-01-31", -50}},
			[]Flow{{"2024-01-21", 100}},
			LostAll, "2024-01-20", "2024-01-31", "2024-01-31",
			"from 2024-01-20 to 2024-01-31 the portfolio lost 150.00% of its capital, more than all of it, so the return has no meaning",
		},
		// 100.00 less 250.00 out for half of the 4 days to the last flow out.
		{
			"capital below 0 before a last flow out",
			[]Value{{"2026-03-01", 100}, {"2026-03-10", 0}},
			[]Flow{{"2026-03-03", -250}, {"2026-03-05", -1}},
			NoCapital, "2026-03-01", "2026-03-05", "2026-03-10",
			"the capital invested from 2026-03-01 to 2026-03-05 is -25.00, so the return has no meaning",
		},
		{
			"a loss of more than all before a last flow out",
			[]Value{{"2026-03-01", 100}, {"2026-03-20", 0}},
			[]Flow{{"2026-03-02", -50}, {"2026-03-06", 200}, {"2026-03-07", -10}},
			LostAll, "2026-03-01", "2026-03-07", "2026-03-20",
			"from 2026-03-01 to 2026-03-07 the portfolio lost 192.00% of its capital, more than all of it, so the return has no meaning",
		},
	} {
		r, err := timeWeighted(t, tc.values, tc.flows)
		if err != nil || r.Cause != tc.cause || r.UndefinedFrom != tc.from || r.UndefinedTo != tc.to ||
			r.UndefinedOn != tc.on || r.Undefined != tc.undefined || r.Inception != "" || r.Through != "" || r.Held != 0 {
			t.Errorf("%s: %+v, %v", tc.name, r, err)
		}
	}
}

// Counted are the runs of days that a time-weighted return counts: from its
// Inception, to its Through, and around the days on which nothing was held,
// valued or not.
func TestTimeWeightedCounted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		values  []Value
		flows   []Flow
		counted []Span
	}{
		{
			"an inception",
			[]Value{{"2024-01-01", 0}, {"2024-01-02", 0}, {"2024-01-03", 1000}, {"2024-01-04", 1100}},
			[]Flow{{"2024-01-03", 1000}},
			[]Span{{"2024-01-02", "2024-01-04"}},
		},
		{
			"a through",
			[]Value{{"2024-01-01", 1000}, {"2024-01-05", 0}, {"2024-01-09", 0}},
			[]Flow{{"2024-01-03", -1050}},
			[]Span{{"2024-01-01", "2024-01-03"}},
		},
		{
			"a through that ends a joined run",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", 1100}, {"2024-01-10", 0}},
			[]Flow{{"2024-01-05", -100}},
			[]Span{{"2024-01-01", "2024-01-05"}},
		},
		{
			"nothing held on some days",
			[]Value{
				{"2024-01-01", 1000},
				{"2024-01-02", 1100},
				{"2024-01-03", 0},
				{"2024-01-04", 0},
				{"2024-01-05", 0},
				{"2024-01-06", 500},
				{"2024-01-07", 550},
			},
			[]Flow{{"2024-01-03", -1100}, {"2024-01-06", 500}},
			[]Span{{"2024-01-01", "2024-01-03"}, {"2024-01-05", "2024-01-07"}},
		},
		{
			"nothing held on some days without a value",
			[]Value{{"2024-01-01", 1000}, {"2024-01-10", 0}, {"2024-01-20", 1100}},
			[]Flow{{"2024-01-03", -1050}, {"2024-01-15", 1000}},
			[]Span{{"2024-01-01", "2024-01-03"}, {"2024-01-14", "2024-01-20"}},
		},
	} {
		r, err := timeWeighted(t, tc.values, tc.flows)
		if err != nil || r.Undefined != "" || !slices.Equal(r.Counted, tc.counted) {
			t.Errorf("%s: %+v, %v; want Counted %v", tc.name, r, err, tc.counted)
		}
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
	// Doubled over the 119,069 days from 1700 to 2026: 2^(365/119069) - 1
	// a year, over more days than a time.Duration holds.
	m, err = MoneyWeighted(Value{"1700-01-01", 1000}, Value{"2026-01-01", 2000}, nil)
	if err != nil || m.Undefined != "" || !near(m.Annual, 0.002127066643597684822, 1e-12) || !near(m.Period, 1, 1e-9) {
		t.Errorf("over more than 292 years: %+v, %v", m, err)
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

// A money-weighted return that has no number gives its Cause, and its
// Undefined is the text of XIRR's error. Base and Last, the first
// and the last day of the cash, are set when no rate fits it or several
// do, and are "" when it is all of one sign or there is none. A period
// that starts with nothing and each of whose days' cash adds up to 0 has
// no cash, NoCash, though XIRR gives such cash ErrNoSignChange, by
// errors.Is and by its text, and cash all of one sign is not it.
func TestMoneyWeightedCauses(t *testing.T) {
	for _, tc := range []struct {
		name       string
		start, end Value
		flows      []Flow
		cause      string
		base, last nytime.Date
		undefined  string
		roots      int
	}{
		// TestMoneyWeighted's.
		{
			"all paid in",
			Value{"2021-01-01", 0},
			Value{"2023-01-01", 0},
			[]Flow{{"2022-01-01", 230}},
			NoSignChange, "", "", ErrNoSignChange.Error(), 0,
		},
		// The start value paid is the only cash.
		{
			"a loss of all",
			Value{"2024-01-01", 1000},
			Value{"2024-01-02", 0},
			nil,
			NoSignChange, "", "", ErrNoSignChange.Error(), 0,
		},
		{
			"nothing at either end, and no flow",
			Value{"2025-01-01", 0},
			Value{"2025-01-03", 0},
			nil,
			NoCash, "", "", ErrNoSignChange.Error(), 0,
		},
		{
			"a deposit on the last day of all its value",
			Value{"2025-01-01", 0},
			Value{"2025-01-03", 1000},
			[]Flow{{"2025-01-03", 1000}},
			NoCash, "", "", ErrNoSignChange.Error(), 0,
		},
		// TestXIRRCloseRoots' account's.
		{
			"three rates",
			Value{"2021-01-01", 1000},
			Value{"2024-01-01", 1818.30},
			[]Flow{{"2022-01-01", -3702}, {"2023-01-01", 4515.20}},
			MultipleRoots, "2021-01-01", "2024-01-01", "several rates of return fit the cash: 10%, 10.2%, 50%", 3,
		},
		// X-1's cash, from a start of nothing the day before: 100.00 in, 230.00
		// out a year on, and 132.00 in a year after that, all of it lost.
		{
			"X-1",
			Value{"2020-12-31", 0},
			Value{"2023-01-01", 0},
			[]Flow{{"2021-01-01", 100}, {"2022-01-01", -230}, {"2023-01-01", 132}},
			MultipleRoots, "2021-01-01", "2023-01-01", "several rates of return fit the cash: 10%, 20%", 2,
		},
		// The cash of TestXIRRCloseRoots that only comes near 0, from 100.00
		// held, in a period that ends half a year after its last flow.
		{
			"no rate",
			Value{"2021-01-01", 100},
			Value{"2023-06-30", 0},
			[]Flow{{"2022-01-01", -230}, {"2023-01-01", 133}},
			NoRoot, "2021-01-01", "2023-01-01", ErrNoRoot.Error(), 0,
		},
	} {
		m, err := MoneyWeighted(tc.start, tc.end, tc.flows)
		if err != nil || m.Cause != tc.cause || m.Base != tc.base || m.Last != tc.last || m.Undefined != tc.undefined ||
			len(m.Roots) != tc.roots {
			t.Errorf("%s: %+v, %v", tc.name, m, err)
		}
	}
	for _, cash := range [][]Flow{nil, {{"2025-01-03", -1000}, {"2025-01-03", 1000}}} {
		if _, err := XIRR(cash); !errors.Is(err, ErrNoSignChange) || err.Error() != ErrNoSignChange.Error() || !errors.Is(err, errNoCash) {
			t.Errorf("no cash, %v: %v", cash, err)
		}
	}
	if _, err := XIRR([]Flow{{"2021-01-01", -100}, {"2022-01-01", -50}}); errors.Is(err, errNoCash) {
		t.Errorf("all paid: %v", err)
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

// The days that each return runs over. A time-weighted return is over
// (Inception or From, Through or To], Inception set when the portfolio
// held nothing until a day after From, Through set when it held nothing
// after a day before To, and counts Held of those days: all of them, or
// fewer, its Counted saying which, when it held nothing on some. One that
// has no number sets none of them, and names the days of its sub-period
// that has none. Days on which nothing was held do not make a
// time-weighted return approximate; only its Gaps do. A money-weighted
// return is over (Base, Last], the first and the last day of its cash,
// which in a period that starts with nothing is a day after the
// time-weighted return's Inception, as the time-weighted return counts a
// deposit into nothing from the start of its day.
func TestSpans(t *testing.T) {
	type twr struct {
		inception, through nytime.Date
		span, held         int
		approximate        bool
		cause              string
		from, to           nytime.Date
	}
	type mwr struct {
		base, last nytime.Date
		cause      string
	}
	for _, tc := range []struct {
		name   string
		values []Value
		flows  []Flow
		twr    twr
		mwr    mwr
	}{
		{
			"no flows",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", 1010}, {"2024-12-31", 1100}},
			nil,
			twr{span: 365, held: 365},
			mwr{base: "2024-01-01", last: "2024-12-31"},
		},
		{
			"a single day",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", 1030}},
			nil,
			twr{span: 1, held: 1},
			mwr{base: "2024-01-01", last: "2024-01-02"},
		},
		{
			"from nothing",
			[]Value{{"2024-01-01", 0}, {"2024-01-02", 0}, {"2024-01-03", 1000}, {"2024-01-04", 1100}},
			[]Flow{{"2024-01-03", 1000}},
			twr{inception: "2024-01-02", span: 2, held: 2},
			mwr{base: "2024-01-03", last: "2024-01-04"},
		},
		{
			"from nothing, the deposit the day after From",
			[]Value{{"2024-01-01", 0}, {"2024-01-02", 1000}, {"2024-01-03", 1100}},
			[]Flow{{"2024-01-02", 1000}},
			twr{span: 2, held: 2},
			mwr{base: "2024-01-02", last: "2024-01-03"},
		},
		{
			"from nothing, the deposit between two values",
			[]Value{{"2025-01-01", 0}, {"2025-01-10", 1100}},
			[]Flow{{"2025-01-06", 1000}},
			twr{inception: "2025-01-05", span: 5, held: 5, approximate: true},
			mwr{base: "2025-01-06", last: "2025-01-10"},
		},
		{
			"emptied before its end",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", 1100}, {"2024-01-03", 0}, {"2024-01-04", 0}},
			[]Flow{{"2024-01-03", -1100}},
			twr{through: "2024-01-03", span: 2, held: 2},
			mwr{base: "2024-01-01", last: "2024-01-03"},
		},
		{
			"emptied between two values",
			[]Value{{"2024-01-01", 1000}, {"2024-01-05", 0}, {"2024-01-09", 0}},
			[]Flow{{"2024-01-03", -1050}},
			twr{through: "2024-01-03", span: 2, held: 2, approximate: true},
			mwr{base: "2024-01-01", last: "2024-01-03"},
		},
		// Held counts 4 of the 6 days, and Counted leave out the other 2:
		// the 4th and the 5th, on which nothing was held between the
		// withdrawal and the deposit.
		{
			"emptied and refilled",
			[]Value{
				{"2024-01-01", 1000},
				{"2024-01-02", 1100},
				{"2024-01-03", 0},
				{"2024-01-04", 0},
				{"2024-01-05", 0},
				{"2024-01-06", 500},
				{"2024-01-07", 550},
			},
			[]Flow{{"2024-01-03", -1100}, {"2024-01-06", 500}},
			twr{span: 6, held: 4},
			mwr{base: "2024-01-01", last: "2024-01-07"},
		},
		// X-1's cash: 100.00 held, 230.00 out a year on, which empties it,
		// and 132.00 in a year after that, all of it lost on its day.
		{
			"emptied, and refilled on the last day",
			[]Value{{"2021-01-01", 100}, {"2022-01-01", 0}, {"2023-01-01", 0}},
			[]Flow{{"2022-01-01", -230}, {"2023-01-01", 132}},
			twr{span: 730, held: 366, approximate: true},
			mwr{base: "2021-01-01", last: "2023-01-01", cause: MultipleRoots},
		},
		{
			"a loss of all",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", 0}},
			nil,
			twr{span: 1, held: 1},
			mwr{cause: NoSignChange},
		},
		{
			"a loss of all before its end",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", 0}, {"2024-01-03", 0}},
			nil,
			twr{through: "2024-01-02", span: 1, held: 1},
			mwr{cause: NoSignChange},
		},
		{
			"a loss of more than all",
			[]Value{{"2024-01-01", 1000}, {"2024-01-02", -50}, {"2024-01-03", 100}},
			nil,
			twr{cause: LostAll, from: "2024-01-01", to: "2024-01-02"},
			mwr{base: "2024-01-01", last: "2024-01-03"},
		},
		// The rate that fits the cash more than doubles 1,000.00 in the 2
		// days to the withdrawal of 2,000.00, which over the 30 days of the
		// cash is past the most that XIRR searches.
		{
			"capital below 0",
			[]Value{{"2024-05-31", 1000}, {"2024-06-30", 100}},
			[]Flow{{"2024-06-02", -2000}},
			twr{cause: NoCapital, from: "2024-05-31", to: "2024-06-30"},
			mwr{base: "2024-05-31", last: "2024-06-30", cause: NoRoot},
		},
		{
			"nothing held",
			[]Value{{"2024-01-01", 0}, {"2024-01-31", 0}},
			nil,
			twr{cause: NothingHeld, from: "2024-01-01", to: "2024-01-31"},
			mwr{cause: NoCash},
		},
		// The days are counted as any others when there are more of them
		// than a time.Duration holds.
		{
			"over more than 292 years",
			[]Value{{"1700-01-01", 1000}, {"2026-01-01", 2000}},
			nil,
			twr{span: 119069, held: 119069},
			mwr{base: "1700-01-01", last: "2026-01-01"},
		},
		{
			"a deposit into nothing on the last day",
			[]Value{{"2025-01-01", 0}, {"2025-01-02", 0}, {"2025-01-03", 1000}},
			[]Flow{{"2025-01-03", 1000}},
			twr{inception: "2025-01-02", span: 1, held: 1},
			mwr{cause: NoCash},
		},
	} {
		r, err := timeWeighted(t, tc.values, tc.flows)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := twr{
			inception: r.Inception, through: r.Through, held: r.Held, approximate: r.Approximate(),
			cause: r.Cause, from: r.UndefinedFrom, to: r.UndefinedTo,
		}
		if r.Cause == "" {
			start, end := r.From, r.To
			if r.Inception != "" {
				start = r.Inception
			}
			if r.Through != "" {
				end = r.Through
			}
			if got.span, err = Days(start, end); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if r.Held > got.span {
				t.Errorf("%s: Held %d is more than the %d days it is over", tc.name, r.Held, got.span)
			}
		}
		if got != tc.twr {
			t.Errorf("%s: time-weighted %+v, want %+v", tc.name, got, tc.twr)
		}
		m, err := MoneyWeighted(tc.values[0], tc.values[len(tc.values)-1], tc.flows)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := (mwr{base: m.Base, last: m.Last, cause: m.Cause}); got != tc.mwr {
			t.Errorf("%s: money-weighted %+v, want %+v", tc.name, got, tc.mwr)
		}
	}
}

// Days counts the calendar days of (from, to]: over a leap day, and over
// the days on which New York's clocks change, as over any other; less
// than 0 when to is before from; and over more than the 292 years that a
// time.Duration holds, as over fewer. It fails on what is not a day.
func TestDays(t *testing.T) {
	for _, tc := range []struct {
		from, to nytime.Date
		want     int
	}{
		{"2024-01-01", "2024-01-01", 0},
		{"2024-01-01", "2024-01-02", 1},
		{"2023-01-01", "2023-12-31", 364},
		{"2024-01-01", "2024-12-31", 365},
		{"2024-02-28", "2024-03-01", 2},
		{"2025-02-28", "2025-03-01", 1},
		{"2026-03-07", "2026-03-09", 2},
		{"2026-10-31", "2026-11-02", 2},
		{"2024-01-02", "2024-01-01", -1},
		{"1700-01-01", "2026-01-01", 119069},
		{"0001-01-01", "9999-12-31", 3652058},
		{"9999-12-31", "0001-01-01", -3652058},
	} {
		if got, err := Days(tc.from, tc.to); err != nil || got != tc.want {
			t.Errorf("%s to %s: %d, %v; want %d", tc.from, tc.to, got, err, tc.want)
		}
	}
	for _, d := range [][2]nytime.Date{{"2024-1-1", "2024-01-02"}, {"2024-01-01", ""}} {
		if _, err := Days(d[0], d[1]); err == nil {
			t.Errorf("%s to %s was taken", d[0], d[1])
		}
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
