package valuation

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// totalSummary writes the total's day d as its mark, its value or, when
// missing, its known part, and the refs that its reasons name, as
// "exact 425.90" or "missing known 360.00 account_missing A2 A3".
func totalSummary(d Day) string {
	parts := []string{string(d.Mark), worth(d.Cents)}
	if d.Mark == Missing {
		parts = []string{string(d.Mark), "known", worth(d.KnownCents)}
	}
	for _, r := range d.Reasons {
		parts = append(append(parts, r.Code), r.Refs...)
	}
	return strings.Join(parts, " ")
}

// sameTotal checks that the total's days of s are summarized as want says,
// by totalSummary, day by day.
func sameTotal(t *testing.T, what string, s *Series, want map[nytime.Date]string) {
	t.Helper()
	if len(s.Total) != len(want) {
		t.Errorf("%s: the total holds %d days, want %d", what, len(s.Total), len(want))
	}
	for _, d := range s.Total {
		if got := totalSummary(d); got != want[d.Day] {
			t.Errorf("%s: the total of %s is %q, want %q", what, d.Day, got, want[d.Day])
		}
	}
}

// accountDays checks that the days of the account of the id in s are
// summarized as want says, as sameDays does account 1's.
func accountDays(t *testing.T, what string, s *Series, id int64, want map[string]string) {
	t.Helper()
	i := slices.IndexFunc(s.Accounts, func(as AccountSeries) bool { return as.AccountID == id })
	if i < 0 {
		t.Fatalf("%s: the series holds no account %d", what, id)
	}
	one := *s
	one.Accounts = s.Accounts[i : i+1]
	sameDays(t, what, &one, want)
}

// The total of a set (D31, RM example 5) is the sum of its accounts'
// values, exact when every account is exact and rebuilt when none is
// missing, the worst of their marks; else it is missing, naming each
// account that is, and shows the known part, the values of the others and
// the known parts of those missing, when every account has one. On
// 2026-05-05 account 1 is exact, account 2 rebuilt and account 3 holds a
// fund that nothing prices between its anchors' days, so that the total is
// missing because of account 3, with the value of the rest and its cash.
// Account 2's history, as the store holds it, starts on 2026-05-04 with a
// deposit: the day before, it is rebuilt at 0, empty_before_history, and
// the days before that are before_history, so that the total is missing
// before the eve of its youngest account's history, naming it, and shows
// no known part, since account 2's cash is not known. On 2026-05-04,
// account 3's anchor's day, no account is missing and account 2 is
// rebuilt, so that the total is rebuilt; on 2026-05-06 every account is
// exact, and so is the total. The total's cash is the accounts' cash, and
// its flows are known on a day that a carrier covers for every account. A
// set of no account has no total, and a total that does not fit in cents
// is missing, unpriced.
func TestTotal(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	vti := readOf(t, "P1", "2026-04-27", "2026-05-06", at("2026-05-07", 7, 0), map[nytime.Date]float64{
		"2026-04-30": 249, "2026-05-01": 250, "2026-05-04": 251, "2026-05-05": 252, "2026-05-06": 253,
	})
	fund := func(v history.ValSnapshot) history.ValSnapshot { return typed(v, "FUNDX", mutualFund) }
	rows := []history.ValRow{
		ofAccount2(apiRow("T21", "2026-05-04", at("2026-05-04", 10, 0), 200000)),
		ofAccount2(apiRow("T22", "2026-05-05", at("2026-05-05", 10, 0), -125000, vtiMove(5_000_000))),
	}
	in := inputOf(rows, nil,
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 1_000_000, held{"VTI", 100_000_000, 250}),
		fund(snapshotOf(t, "S2", 3, at("2026-05-04", 16, 5), 100000, held{"FUNDX", 50_000_000, 85})),
		snapshotOf(t, "S3", 1, at("2026-05-04", 16, 5), 1_000_000, held{"VTI", 100_000_000, 251}),
		snapshotOf(t, "S4", 1, at("2026-05-05", 16, 5), 1_000_000, held{"VTI", 100_000_000, 252}),
		fund(snapshotOf(t, "S5", 3, at("2026-05-06", 16, 5), 100000, held{"FUNDX", 50_000_000, 85.5})),
		snapshotOf(t, "S6", 1, at("2026-05-06", 16, 5), 1_000_000, held{"VTI", 100_000_000, 253}),
		snapshotOf(t, "S7", 2, at("2026-05-06", 16, 5), 75000, held{"VTI", 5_000_000, 253}),
	)
	coveringOf(in, 1, "api", dayRun{"2026-04-27", "2026-05-10"})
	coveringOf(in, 2, "api", dayRun{"2026-05-04", "2026-05-10"})
	coveringOf(in, 3, "api", dayRun{"2026-04-27", "2026-05-10"})
	in.Instruments = map[string]history.ValInstrument{
		"VTI":   {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1},
		"FUNDX": {ID: "FUNDX", Kind: "stock", Symbol: "FUNDX", AssetType: mutualFund, Multiplier: 1},
	}
	in.Prices = map[string]*history.ValPrices{"VTI": vti}
	s := valued(t, in, "2026-05-01", "2026-05-06", at("2026-05-07", 12, 0), nil)
	accountDays(t, "account 1", s, 1, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "exact at S3",
		"2026-05-05":             "exact at S4",
		"2026-05-06":             "exact at S6",
	})
	accountDays(t, "account 2", s, 2, map[string]string{
		"2026-05-01..2026-05-02": "missing before_history",
		"2026-05-03":             "rebuilt back S7 one_sided empty_before_history",
		"2026-05-04..2026-05-05": "rebuilt back S7 one_sided",
		"2026-05-06":             "exact at S7",
	})
	accountDays(t, "account 3", s, 3, map[string]string{
		"2026-05-01..2026-05-03": "missing back S2 fund_unverified",
		"2026-05-04":             "exact at S2",
		"2026-05-05":             "missing forward S2 fund_unverified",
		"2026-05-06":             "exact at S5",
	})
	sameTotal(t, "three accounts", s, map[nytime.Date]string{
		"2026-05-01": "missing known nothing account_missing A2 A3",
		"2026-05-02": "missing known nothing account_missing A2 A3",
		"2026-05-03": "missing known 36000.00 account_missing A3",
		"2026-05-04": "rebuilt 42350.00",
		"2026-05-05": "missing known 38210.00 account_missing A3",
		"2026-05-06": "exact 42590.00",
	})
	want := Reason{Code: "account_missing", Refs: []string{"A2", "A3"}, Text: "Schwab ...002 and Schwab ...003 have no value on the day, which the set's total needs"}
	if r := s.Total[0].Reasons; !reflect.DeepEqual(r, []Reason{want}) {
		t.Errorf("the total of 2026-05-01 is missing for %+v, want %+v", r, want)
	}
	want = Reason{Code: "account_missing", Refs: []string{"A3"}, Text: "Schwab ...003 has no value on the day, which the set's total needs"}
	if r := s.Total[4].Reasons; !reflect.DeepEqual(r, []Reason{want}) {
		t.Errorf("the total of 2026-05-05 is missing for %+v, want %+v", r, want)
	}
	for i, c := range []struct {
		cash    string
		covered bool
	}{
		{"nothing", false}, {"nothing", false}, {"11000.00", false}, {"13000.00", true}, {"11750.00", true}, {"11750.00", true},
	} {
		if d := s.Total[i]; worth(d.CashCents) != c.cash || d.Covered != c.covered || d.Anchor != "" || d.Path != "" || d.Schwab != nil ||
			len(d.Notes) > 0 || len(d.Holdings) > 0 {
			t.Errorf("the total of %s: %+v, want its cash %s, covered %v, and no anchor, path, figure, note or holding", d.Day, d, c.cash, c.covered)
		}
	}

	days, err := calendar("2026-05-01", "2026-05-02")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range totalOf(nil, days) {
		if want := []Reason{{Code: "no_account", Text: "the set holds no account, so it has no total"}}; d.Mark != Missing || !reflect.DeepEqual(d.Reasons, want) || d.Covered {
			t.Errorf("the total of no account on %s: %+v, want missing, %+v", d.Day, d, want)
		}
	}
	huge := func(id int64) AccountSeries {
		as := AccountSeries{AccountID: id}
		for _, c := range days {
			as.Days = append(as.Days, Day{Day: c.day, Mark: Exact, Cents: new(int64(6e18)), CashCents: new(int64(0)), Covered: true})
		}
		return as
	}
	for _, d := range totalOf([]AccountSeries{huge(1), huge(2)}, days) {
		if d.Mark != Missing || d.Cents != nil || d.KnownCents != nil || len(d.Reasons) != 1 || d.Reasons[0].Code != "unpriced" {
			t.Errorf("a total of 12e18 cents on %s: %+v, want missing, unpriced", d.Day, d)
		}
	}
}

// Compute values a set of two accounts end to end, from one input of the
// store: each account's days, priced by the closes of the reads of prices
// and, on its anchors' days, beside Schwab's figure; the stretches; the
// total; the flows; and the issues. Account 1 receives a deposit and
// journals 500.00 to account 2; AAPL has no candle of 2026-05-05, as of a
// halt, so that account 2, which holds it, is missing that day, and so is
// the total, with the known part. Each account's flows are its own, the
// journal's among them, and the total's are the deposit only: the journal's
// two sides are internal to the set and cancel. A flow before the series'
// first day is no flow of it. The series carries the version of its rules
// and its days, To being the last day ended at Now.
func TestCompute(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	rows := []history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), 100000),
		apiRow("T2", "2026-05-05", at("2026-05-05", 11, 0), -50000),
		ofAccount2(apiRow("T3", "2026-05-05", at("2026-05-05", 11, 0), 50000)),
	}
	in := inputOf(rows, nil,
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 500000, held{"VTI", 10_000_000, 250.4}),
		snapshotOf(t, "S2", 2, at("2026-05-01", 16, 5), 100000, held{"AAPL", 2_000_000, 200}),
		snapshotOf(t, "S3", 1, at("2026-05-06", 16, 5), 550000, held{"VTI", 10_000_000, 253}),
		snapshotOf(t, "S4", 2, at("2026-05-06", 16, 5), 150000, held{"AAPL", 2_000_000, 203}),
	)
	coveringOf(in, 1, "api", dayRun{"2026-04-27", "2026-05-10"})
	coveringOf(in, 2, "api", dayRun{"2026-04-27", "2026-05-10"})
	in.Instruments = map[string]history.ValInstrument{
		"VTI":  {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1},
		"AAPL": {ID: "AAPL", Kind: "stock", Symbol: "AAPL", AssetType: "EQUITY", Multiplier: 1},
	}
	in.Prices = map[string]*history.ValPrices{
		"VTI": readOf(t, "P1", "2026-04-27", "2026-05-06", at("2026-05-07", 7, 0), map[nytime.Date]float64{
			"2026-05-01": 250, "2026-05-04": 251, "2026-05-05": 252, "2026-05-06": 253,
		}),
		"AAPL": readOf(t, "P2", "2026-04-27", "2026-05-06", at("2026-05-07", 7, 0), map[nytime.Date]float64{
			"2026-05-01": 200, "2026-05-04": 201, "2026-05-06": 203,
		}),
	}
	flow := func(account int64, ref string, day nytime.Date, cents int64, internal bool) history.CashFlow {
		return history.CashFlow{AccountID: account, Ref: ref, Day: day, Category: "deposit", Cents: new(cents), CashCents: new(cents), Internal: internal}
	}
	in.Flows = &history.FlowReport{Flows: []history.CashFlow{
		flow(1, "T0", "2026-04-20", 25000, false),
		flow(1, "T1", "2026-05-04", 100000, false),
		flow(1, "T2", "2026-05-05", -50000, true),
		flow(2, "T3", "2026-05-05", 50000, true),
	}}
	s, err := Compute(in, Options{From: "2026-05-01", Now: at("2026-05-07", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != Version || s.From != "2026-05-01" || s.To != "2026-05-06" {
		t.Errorf("the series is of the rules %d, from %s to %s; want %d, 2026-05-01 to 2026-05-06", s.Version, s.From, s.To, Version)
	}
	accountDays(t, "account 1", s, 1, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1",
		"2026-05-06":             "exact at S3",
	})
	accountDays(t, "account 2", s, 2, map[string]string{
		"2026-05-01..2026-05-03": "exact at S2",
		"2026-05-04":             "rebuilt forward S2",
		"2026-05-05":             "missing forward S2 no_candle",
		"2026-05-06":             "exact at S4",
	})
	for i, want := range []map[nytime.Date]string{
		{"2026-05-01": "7500.00", "2026-05-03": "7500.00", "2026-05-04": "8510.00", "2026-05-05": "8020.00", "2026-05-06": "8030.00"},
		{"2026-05-01": "1400.00", "2026-05-03": "1400.00", "2026-05-04": "1402.00", "2026-05-05": "nothing", "2026-05-06": "1906.00"},
	} {
		for _, d := range s.Accounts[i].Days {
			if w, ok := want[d.Day]; ok && worth(d.Cents) != w {
				t.Errorf("account %d is worth %s on %s, want %s", s.Accounts[i].AccountID, worth(d.Cents), d.Day, w)
			}
		}
	}
	sameTotal(t, "two accounts", s, map[nytime.Date]string{
		"2026-05-01": "exact 8900.00",
		"2026-05-02": "exact 8900.00",
		"2026-05-03": "exact 8900.00",
		"2026-05-04": "rebuilt 9912.00",
		"2026-05-05": "missing known 9520.00 account_missing A2",
		"2026-05-06": "exact 9936.00",
	})
	figure := s.Accounts[0].Days[0].Schwab
	if figure == nil || figure.Snapshot != "S1" || worth(figure.LiquidationCents) != "7504.00" || worth(figure.DiffCents) != "-4.00" ||
		figure.PriceCents != -400 || figure.WindowCents != 0 {
		t.Errorf("account 1's 2026-05-01 beside Schwab's figure: %+v, want S1's 7,504.00, 4.00 above it in prices", figure)
	}
	if len(s.Stretches) != 2 || !s.Stretches[0].Agrees || !s.Stretches[1].Agrees {
		t.Errorf("the stretches: %+v, want S1 to S3 and S2 to S4, each agreeing", s.Stretches)
	}
	refs := func(flows []history.CashFlow) []string {
		var out []string
		for _, f := range flows {
			out = append(out, f.Ref)
		}
		return out
	}
	for _, c := range []struct {
		what string
		got  []history.CashFlow
		want []string
	}{
		{"account 1's", s.Accounts[0].Flows, []string{"T1", "T2"}},
		{"account 2's", s.Accounts[1].Flows, []string{"T3"}},
		{"the total's", s.TotalFlows, []string{"T1"}},
	} {
		if got := refs(c.got); !slices.Equal(got, c.want) {
			t.Errorf("%s flows are %v, want %v", c.what, got, c.want)
		}
	}
	want := []Issue{{
		AccountID: 2, Code: "no_candle", IDs: []string{"AAPL"}, Refs: []string{"P2"},
		Runs: [][2]nytime.Date{{"2026-05-05", "2026-05-05"}}, Days: 1, Recovers: 1,
		Text: "P2 asked for AAPL's session of 2026-05-05 and served no candle of it, as of a halt, and no other session's close stands for it",
		Fix:  "schwabtx prices -symbols AAPL -from 2026-05-05, which reads the sessions of its days again; none for a halt",
	}}
	if !reflect.DeepEqual(s.Issues, want) {
		t.Errorf("the issues are\n%+v\nwant\n%+v", s.Issues, want)
	}
	again, err := Compute(in, Options{From: "2026-05-01", Now: at("2026-05-07", 12, 0)})
	if err != nil || !reflect.DeepEqual(again, s) {
		t.Errorf("the same input, valued again, gives another series (%v)", err)
	}
}

// ComputeContext gives what Compute gives while its context lives, and
// once the context has ended, cancelled or past its deadline, it stops
// and returns the context's error and no series. Its last step that goes
// through the days, the issues, stops too: a context that ends as the
// issues begin to be grouped, every day marked, ends the work there.
func TestComputeContext(t *testing.T) {
	t.Parallel()
	now := nyAt(t, "2026-11-11", 12, 0)
	o := Options{From: "2026-11-02", Now: now, Holdings: []nytime.Date{"2026-11-06"}}
	want, err := Compute(demoInput(t), o)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ComputeContext(t.Context(), demoInput(t), o); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ComputeContext of a live context gives another series than Compute (%v)", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), now)
	defer stop()
	for _, c := range []struct {
		what string
		ctx  context.Context
		want error
	}{
		{"a cancelled context", cancelled, context.Canceled},
		{"a context past its deadline", expired, context.DeadlineExceeded},
	} {
		if s, err := ComputeContext(c.ctx, demoInput(t), o); s != nil || !errors.Is(err, c.want) {
			t.Errorf("ComputeContext of %s gives %v and the error %v, want no series and %v", c.what, s != nil, err, c.want)
		}
	}
	late, end := context.WithCancel(t.Context())
	defer end()
	o.grouping = end
	if s, err := ComputeContext(late, demoInput(t), o); s != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("ComputeContext of a context that ends as the issues begin gives %v and the error %v, want no series and %v",
			s != nil, err, context.Canceled)
	}
}
