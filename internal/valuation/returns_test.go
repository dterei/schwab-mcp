package valuation

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
)

// The tests of the returns' input build a series as the engine's other
// tests do, and give what Returns gives of it to internal/returns.

// stocksInput returns an input of rows and snapshots, as inputOf gives it,
// that api covers from first to last for each account, of the stocks that
// prices read, and of flows, as Store.Flows gives them.
func stocksInput(first, last nytime.Date, rows []history.ValRow, prices map[string]*history.ValPrices, flows *history.FlowReport,
	snapshots ...history.ValSnapshot,
) *history.ValuationInput {
	in := inputOf(rows, nil, snapshots...)
	for _, a := range in.Accounts {
		coveringOf(in, a.ID, "api", dayRun{first, last})
	}
	in.Instruments, in.Prices, in.Flows = map[string]history.ValInstrument{}, prices, flows
	for id := range prices {
		in.Instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id, AssetType: "EQUITY", Multiplier: 1}
	}
	return in
}

// cashFlow returns a flow of cash of the account of the id, of the row ref
// of the category, as Store.Flows gives one.
func cashFlow(account int64, ref string, day nytime.Date, category string, cents int64) history.CashFlow {
	return history.CashFlow{
		AccountID: account, Account: fmt.Sprintf("Schwab ...%03d", account), Ref: ref, Day: day, Category: category,
		Cents: new(cents), CashCents: new(cents),
	}
}

// percent writes the time-weighted return that internal/returns gives of
// in, as a percent with the places given, failing the test if it gives
// none, or bridges a gap.
func percent(t *testing.T, what string, in ReturnsInput, places int) string {
	t.Helper()
	r, err := returns.TimeWeighted(in.Values, in.Flows)
	if err != nil || r.Undefined != "" {
		t.Fatalf("%s: internal/returns gives no time-weighted return: %v %s", what, err, r.Undefined)
	}
	if len(r.Gaps) > 0 {
		t.Errorf("%s: the return bridges %+v, want no gap", what, r.Gaps)
	}
	return fmt.Sprintf("%.*f%%", places, r.Return*100)
}

// refusedCodes returns the codes of in's refusals.
func refusedCodes(in ReturnsInput) []string {
	out := make([]string, len(in.Refused))
	for i, r := range in.Refused {
		out[i] = r.Code
	}
	return out
}

// TestReturnsGoodFriday holds RM example 6: a deposit on Good Friday, a
// day without a session, is a day of the series like any other, so that
// every calendar day has a value and the time-weighted return through
// internal/returns, 0.666667%, bridges no gap; and the gain is what the
// account made, 10.00, every flow of the period known.
func TestReturnsGoodFriday(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	in := stocksInput("2026-03-30", "2026-04-10", []history.ValRow{apiRow("T1", "2026-04-03", at("2026-04-03", 10, 0), 50000)},
		map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-04-01", "2026-04-06", at("2026-04-07", 7, 0), map[nytime.Date]float64{
			"2026-04-01": 99, "2026-04-02": 100, "2026-04-06": 101,
		})},
		&history.FlowReport{Flows: []history.CashFlow{cashFlow(1, "T1", "2026-04-03", "deposit", 50000)}},
		snapshotOf(t, "S1", 1, at("2026-04-02", 16, 5), 0, held{"VTI", 10_000_000, 100}),
		snapshotOf(t, "S2", 1, at("2026-04-06", 16, 5), 50000, held{"VTI", 10_000_000, 101}))
	s, err := Compute(in, Options{From: "2026-04-02", To: "2026-04-06", Now: at("2026-04-07", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	r := s.Returns(1, "2026-04-02", "2026-04-06")
	want := []returns.Value{
		{Day: "2026-04-02", Amount: 1000},
		{Day: "2026-04-03", Amount: 1500},
		{Day: "2026-04-04", Amount: 1500},
		{Day: "2026-04-05", Amount: 1500},
		{Day: "2026-04-06", Amount: 1510},
	}
	if !slices.Equal(r.Values, want) || !slices.Equal(r.Flows, []returns.Flow{{Day: "2026-04-03", Amount: 500}}) {
		t.Errorf("the values are %v and the flows %v, want %v and a deposit of 500 on Good Friday", r.Values, r.Flows, want)
	}
	if got := percent(t, "RM example 6", r, 6); got != "0.666667%" {
		t.Errorf("RM example 6: the time-weighted return is %s, want 0.666667%%", got)
	}
	if len(r.Refused) > 0 || worth(r.GainCents) != "10.00" || r.InCents != 50000 || r.OutCents != 0 || r.Unknown != 0 || !r.FlowsKnown ||
		len(r.Notes) > 0 {
		t.Errorf("RM example 6: a gain of %s, %s in, %s out, %d unknown, flows known %v, refused %+v, notes %+v; want a gain of 10.00, "+
			"500.00 in, the flows known, nothing refused and no note", worth(r.GainCents), formatCents(r.InCents), formatCents(r.OutCents),
			r.Unknown, r.FlowsKnown, r.Refused, r.Notes)
	}
}

// TestReturnsSplitRow holds RM example 3, a 2-for-1 split credited by a
// row on the payable day, before the ex-date, and a deposit of 10,000.00
// on the ex-date: its time-weighted return from Thursday to Monday is
// 1.3344%, and to Wednesday 2.3377% (DM Appendix A), through
// internal/returns, of the values and flows that Returns gives.
func TestReturnsSplitRow(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	in := basisInput([]history.ValRow{
		apiRow("T1", "2026-06-08", at("2026-06-08", 10, 0), 1_000_000),
		splitRow("2026-06-05", "VTI", 100_000_000),
	}, nil, map[string]*history.ValPrices{"VTI": revised(splitRead(t, "P1", at("2026-06-06", 7, 0)), splitRead(t, "P2", at("2026-06-11", 7, 0)))},
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5}),
		snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 1_000_000, held{"VTI", 200_000_000, 103}))
	in.Flows = &history.FlowReport{Flows: []history.CashFlow{cashFlow(1, "T1", "2026-06-08", "deposit", 1_000_000)}}
	s, err := Compute(in, Options{From: "2026-06-04", To: "2026-06-10", Now: at("2026-06-24", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		to          nytime.Date
		twr, gain   string
		values      int
		description string
	}{
		{"2026-06-08", "1.3344%", "300.00", 5, "RM example 3, Thursday to Monday"},
		{"2026-06-10", "2.3377%", "600.00", 7, "DM Appendix A, Thursday to Wednesday"},
	} {
		r := s.Returns(1, "2026-06-04", c.to)
		if got := percent(t, c.description, r, 4); got != c.twr || len(r.Values) != c.values || worth(r.GainCents) != c.gain {
			t.Errorf("%s: the time-weighted return is %s of %d values, the gain %s; want %s of %d, %s", c.description, got, len(r.Values),
				worth(r.GainCents), c.twr, c.values, c.gain)
		}
	}
}

// TestReturnsDUWeek holds DU's week of two accounts: ...001, rebuilt back
// from a Friday evening's snapshot to 2026-10-28, across a deposit, a
// buy and interest posted in the evening, and forward across a dividend
// "as of" Thursday that History posted on Monday, gains 985.21 to
// 2026-11-10, a time-weighted return of 2.3157%, the days that only
// transactions -json files cover noted; ...002 holds a fund without
// closes, priced by its marks on its snapshots' days only, so that a
// period that starts or ends on another day is refused, naming the nearest
// days that have a value either side, once of a period of one day, and
// fixed by a run of values over the day alone, or by a period whose end
// has a value that keeps its first day on or before its last; and the
// total is refused as long as ...002 has none, fixed by fewer accounts too,
// but on a day that the series does not hold, which names no account.
func TestReturnsDUWeek(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	days := []nytime.Date{
		"2026-10-28", "2026-10-29", "2026-10-30", "2026-11-02", "2026-11-03", "2026-11-04", "2026-11-05", "2026-11-06", "2026-11-09", "2026-11-10",
	}
	vtiCloses := []float64{298.10, 299.00, 301.20, 300.50, 302.00, 303.40, 304.10, 305.00, 306.20, 307.00}
	aaplCloses := []float64{270.00, 271.10, 272.40, 271.80, 273.00, 273.60, 274.00, 275.00, 275.90, 276.50}
	closes := func(cs []float64) map[nytime.Date]float64 {
		out := map[nytime.Date]float64{}
		for i, d := range days {
			out[d] = cs[i]
		}
		return out
	}
	answered := at("2026-11-11", 7, 0)
	dividend := fileRow("C4.1", "2026-11-05", "2026-11-09", 4500)
	dividend.Kind = "Qualified Dividend"
	rows := []history.ValRow{
		apiRow("T1", "2026-10-29", at("2026-10-29", 10, 0), 500000),
		apiRow("T2", "2026-10-30", at("2026-10-30", 21, 18), 321),
		apiRow("T3", "2026-11-02", at("2026-11-02", 10, 0), -600000, history.ValMove{Instrument: "VTI", Micros: new(int64(20_000_000)), Price: new(300.0)}),
		dividend,
		apiRow("T5", "2026-11-09", at("2026-11-09", 10, 0), -305000, history.ValMove{Instrument: "VTI", Micros: new(int64(10_000_000)), Price: new(305.0)}),
	}
	in := stocksInput("2026-10-26", "2026-11-08", rows, map[string]*history.ValPrices{
		"VTI":  readOf(t, "P1", "2026-10-28", "2026-11-10", answered, closes(vtiCloses)),
		"AAPL": readOf(t, "P2", "2026-10-28", "2026-11-10", answered, closes(aaplCloses)),
	}, &history.FlowReport{
		Flows: []history.CashFlow{cashFlow(1, "T1", "2026-10-29", "deposit", 500000)},
		Warnings: []history.FlowWarning{
			{AccountID: 1, From: "2026-11-09", To: "2026-11-10", Code: "not_whole"},
			{AccountID: 2, From: "2026-11-09", To: "2026-11-10", Code: "not_whole"},
		},
	},
		snapshotOf(t, "S1", 1, at("2026-11-06", 21, 5), 1_000_000, held{"VTI", 100_000_000, 305.40}, held{"AAPL", 10_000_000, 274.60}),
		snapshotOf(t, "S2", 1, at("2026-11-10", 21, 5), 699_500, held{"VTI", 110_000_000, 307.00}, held{"AAPL", 10_000_000, 276.80}),
		typed(snapshotOf(t, "S3", 2, at("2026-11-06", 21, 5), 100_000, held{"SWPPX", 50_000_000, 85.00}), "SWPPX", mutualFund),
		typed(snapshotOf(t, "S4", 2, at("2026-11-10", 21, 5), 100_000, held{"SWPPX", 50_000_000, 85.50}), "SWPPX", mutualFund))
	in.Instruments["SWPPX"] = history.ValInstrument{ID: "SWPPX", Kind: "stock", Symbol: "SWPPX", AssetType: mutualFund}
	for _, id := range []int64{1, 2} {
		coveringOf(in, id, "api_file", dayRun{"2026-11-09", "2026-11-10"})
	}
	s, err := Compute(in, Options{From: "2026-10-28", To: "2026-11-10", Now: at("2026-11-11", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	sameValues(t, "DU's week", s, map[string]string{
		"2026-10-28": "37544.79", "2026-11-06..2026-11-08": "43295.00", "2026-11-09": "43436.00", "2026-11-10": "43530.00",
	})

	r := s.Returns(1, "2026-10-28", "2026-11-10")
	if got := percent(t, "DU's week", r, 4); got != "2.3157%" || len(r.Values) != 14 || worth(r.GainCents) != "985.21" || len(r.Refused) > 0 {
		t.Errorf("DU's week: the time-weighted return is %s of %d values, the gain %s, refused %v; want 2.3157%% of 14, 985.21, nothing refused",
			got, len(r.Values), worth(r.GainCents), refusedCodes(r))
	}
	established := Reason{
		Code: "history_not_established", Refs: []string{"A1"},
		Text: "Schwab ...001: the flows of 2026-11-09 to 2026-11-10 are those that only schwabtx transactions -json files give, " +
			"which the sync has not established whole",
	}
	if !reflect.DeepEqual(r.Notes, []Reason{established}) {
		t.Errorf("DU's week: the notes are %+v, want %+v", r.Notes, established)
	}

	for _, c := range []struct {
		account  int64
		from, to nytime.Date
		want     []Refusal
	}{
		{2, "2026-10-28", "2026-11-10", []Refusal{{
			Code: "period_end_missing",
			Text: "Schwab ...002 has no value on 2026-10-28, the period's first day: the nearest day of the series that has one is 2026-11-06, " +
				"after it; none before it has one",
			Fix: "what schwabtx values -from 2026-10-28 -to 2026-10-28 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06",
		}}},
		{2, "2026-11-06", "2026-11-09", []Refusal{{
			Code: "period_end_missing",
			Text: "Schwab ...002 has no value on 2026-11-09, the period's last day: the nearest days of the series that have one are 2026-11-08, " +
				"before it, and 2026-11-10, after it",
			Fix: "what schwabtx values -from 2026-11-09 -to 2026-11-09 -gaps names, which fills the day; or a period whose last day has a value, such as -to 2026-11-08",
		}}},
		{2, "2026-11-09", "2026-11-09", []Refusal{{
			Code: "period_end_missing",
			Text: "Schwab ...002 has no value on 2026-11-09, the period's first and last day: the nearest days of the series that have one are " +
				"2026-11-08, before it, and 2026-11-10, after it",
			Fix: "what schwabtx values -from 2026-11-09 -to 2026-11-09 -gaps names, which fills the day",
		}}},
		{0, "2026-10-28", "2026-11-10", []Refusal{{
			Code: "period_end_missing", Refs: []string{"A2"},
			Text: "the set's total has no value on 2026-10-28, the period's first day: the nearest day of the series that has one is 2026-11-06, " +
				"after it; none before it has one; Schwab ...002 has no value on the day, which the set's total needs",
			Fix: "what schwabtx values -from 2026-10-28 -to 2026-10-28 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06; " +
				"or fewer accounts, those that have a value on the day: -account",
		}}},
		// No day of the period has a value, so that its first day moves
		// earlier and its last later, and never past the other end.
		{2, "2026-11-02", "2026-11-04", []Refusal{
			{
				Code: "period_end_missing",
				Text: "Schwab ...002 has no value on 2026-11-02, the period's first day: the nearest day of the series that has one is 2026-11-06, " +
					"after it; none before it has one",
				Fix: "what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day",
			},
			{
				Code: "period_end_missing",
				Text: "Schwab ...002 has no value on 2026-11-04, the period's last day: the nearest day of the series that has one is 2026-11-06, " +
					"after it; none before it has one",
				Fix: "what schwabtx values -from 2026-11-04 -to 2026-11-04 -gaps names, which fills the day; " +
					"or a period whose last day has a value, such as -to 2026-11-06",
			},
		}},
		// A day that the series does not hold names no account that has no
		// value on it, and so no fewer accounts.
		{0, "2026-10-20", "2026-11-10", []Refusal{{
			Code: "period_end_missing",
			Text: "the set's total has no value on 2026-10-20, the period's first day, which the series does not hold: the nearest day of the " +
				"series that has one is 2026-11-06, after it; none before it has one",
			Fix: "what schwabtx values -from 2026-10-20 -to 2026-10-20 -gaps names, which fills the day; or a period whose first day has a value, " +
				"such as -from 2026-11-06",
		}}},
	} {
		r := s.Returns(c.account, c.from, c.to)
		if !reflect.DeepEqual(r.Refused, c.want) || r.GainCents != nil {
			t.Errorf("A%d from %s to %s: refused %+v, gain %s; want %+v and no gain", c.account, c.from, c.to, r.Refused, worth(r.GainCents), c.want)
		}
	}
	// The total of the days that ...002 has a value of is the sum of the two,
	// and its return bridges ...002's Monday, a day without a flow.
	r = s.Returns(0, "2026-11-06", "2026-11-10")
	if len(r.Refused) > 0 || len(r.Values) != 4 || worth(r.GainCents) != "260.00" {
		t.Errorf("the total from 2026-11-06 to 2026-11-10: refused %+v, %d values, gain %s; want nothing refused, 4 values, 260.00",
			r.Refused, len(r.Values), worth(r.GainCents))
	}
}

// TestReturnsDividendCashBasis holds the cash basis of dividends that the
// package doc states: a dividend of 1.00 a share on 10 VTI, whose close
// drops by it on its ex-date, Tuesday, counts on its pay date, the Tuesday
// after, the day that its row is booked, so that the days between are
// 10.00 short of it, a period that ends between the two gains 10.00 less
// than the account made, and the period after gains 10.00 more, the two
// together what it made.
func TestReturnsDividendCashBasis(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	dividend := apiRow("T1", "2026-11-10", at("2026-11-10", 9, 0), 1000)
	dividend.Kind = "DIVIDEND_OR_INTEREST"
	in := stocksInput("2026-11-03", "2026-11-10", []history.ValRow{dividend},
		map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-11-02", "2026-11-10", at("2026-11-11", 7, 0), map[nytime.Date]float64{
			"2026-11-02": 100, "2026-11-03": 99, "2026-11-04": 99, "2026-11-05": 99, "2026-11-06": 99, "2026-11-09": 99, "2026-11-10": 99,
		})},
		&history.FlowReport{},
		snapshotOf(t, "S1", 1, at("2026-11-02", 16, 5), 0, held{"VTI", 10_000_000, 100}),
		snapshotOf(t, "S2", 1, at("2026-11-10", 16, 5), 1000, held{"VTI", 10_000_000, 99}))
	s, err := Compute(in, Options{From: "2026-11-02", To: "2026-11-10", Now: at("2026-11-11", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	sameValues(t, "a dividend's ex-date to its pay date", s, map[string]string{
		"2026-11-02": "1000.00", "2026-11-03..2026-11-09": "990.00", "2026-11-10": "1000.00",
	})
	for _, c := range []struct {
		from, to nytime.Date
		gain     string
	}{
		{"2026-11-02", "2026-11-06", "-10.00"},
		{"2026-11-06", "2026-11-10", "10.00"},
		{"2026-11-02", "2026-11-10", "0.00"},
	} {
		if r := s.Returns(1, c.from, c.to); len(r.Refused) > 0 || worth(r.GainCents) != c.gain {
			t.Errorf("from %s to %s: the gain is %s, refused %v; want %s, nothing refused", c.from, c.to, worth(r.GainCents), refusedCodes(r), c.gain)
		}
	}
}

// TestReturnsNoAccount holds that the total of a set of no account, as of
// an empty store, is refused at either end of a period, each fixed by the
// import that adds an account, and not by a run of values or fewer
// accounts, which can give it no value.
func TestReturnsNoAccount(t *testing.T) {
	t.Parallel()
	s, err := Compute(&history.ValuationInput{}, Options{From: "2026-05-01", To: "2026-05-04", Now: nyAt(t, "2026-05-05", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	end := func(day nytime.Date, which string) Refusal {
		return Refusal{
			Code: "period_end_missing",
			Text: fmt.Sprintf("the set's total has no value on %s, the period's %s day: no day of the series has one; "+
				"the set holds no account, so it has no total", day, which),
			Fix: "schwabtx import FILE, which adds the accounts of a snapshot or an export",
		}
	}
	for _, c := range []struct {
		from, to nytime.Date
		want     []Refusal
	}{
		{"2026-05-01", "2026-05-04", []Refusal{end("2026-05-01", "first"), end("2026-05-04", "last")}},
		{"2026-05-04", "2026-05-04", []Refusal{end("2026-05-04", "first and last")}},
	} {
		if r := s.Returns(0, c.from, c.to); !reflect.DeepEqual(r.Refused, c.want) || r.GainCents != nil || len(r.Values) > 0 {
			t.Errorf("from %s to %s: refused %+v, gain %s, values %v; want %+v, no gain and no value", c.from, c.to, r.Refused,
				worth(r.GainCents), r.Values, c.want)
		}
	}
}

// TestReturnsFlowsUnknown holds that a period is refused when a day of it
// that no carrier covers, whose flows are not known, follows its first
// day (flows_unknown), naming the days and the History export that would
// cover them, though both ends have a value, and its flows are not known
// (FlowsKnown); and that the first day itself, whose flows its value
// holds, refuses nothing.
func TestReturnsFlowsUnknown(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	in := stocksInput("2026-04-27", "2026-05-01", nil, map[string]*history.ValPrices{
		"VTI": readOf(t, "P1", "2026-04-30", "2026-05-04", at("2026-05-05", 7, 0), map[nytime.Date]float64{"2026-04-30": 100, "2026-05-01": 100, "2026-05-04": 100}),
	}, &history.FlowReport{},
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100_000, held{"VTI", 10_000_000, 100}),
		snapshotOf(t, "S2", 1, at("2026-05-04", 16, 5), 100_000, held{"VTI", 10_000_000, 100}))
	covering(in, "api", dayRun{"2026-05-03", "2026-05-08"})
	s, err := Compute(in, Options{From: "2026-05-01", To: "2026-05-04", Now: at("2026-05-05", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	r := s.Returns(1, "2026-05-01", "2026-05-04")
	want := Refusal{
		Code: "flows_unknown", Refs: []string{"A1"},
		Text: "Schwab ...001: no carrier covers 2026-05-02 of the period, so the flows of those days are not known",
		Fix: "export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; " +
			"or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file " +
			"holds a row of the account from before 2026-05-02: such a file covers only the days strictly between its oldest row's day and its newest's; " +
			"or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, " +
			"if it holds every type and symbol",
	}
	if !reflect.DeepEqual(r.Refused, []Refusal{want}) || r.GainCents != nil || r.Start.Cents == nil || r.End.Cents == nil || r.FlowsKnown {
		t.Errorf("refused %+v, gain %s, from %s to %s, flows known %v; want %+v, no gain, both ends valued, the flows not known",
			r.Refused, worth(r.GainCents), worth(r.Start.Cents), worth(r.End.Cents), r.FlowsKnown, want)
	}
	if r := s.Returns(1, "2026-05-02", "2026-05-04"); len(r.Refused) > 0 || worth(r.GainCents) != "0.00" || !r.FlowsKnown {
		t.Errorf("from 2026-05-02: refused %+v, gain %s, flows known %v; want nothing refused, 0.00 and the flows known", r.Refused,
			worth(r.GainCents), r.FlowsKnown)
	}
}

// TestReturnsUnexplainedStretch holds RM example 2 through Returns: while
// the store holds out C1.1, a MoneyLink deposit of 250.00, the stretch from
// S1 to S2 does not agree and its days are missing, so that a period
// across them, whose ends hold the 250.00 and whose flows do not, is
// refused, of the account and of the total (values_unexplained), naming
// the stretch, what its rows do not explain and the command of the
// candidate that explains it, though the math would bridge the days, with
// a gain of 249.60 that is the deposit, and what flowed in is not known
// (FlowsKnown), as it may not hold the deposit; that a period that ends
// before the stretch, or starts after it, refuses nothing; that a period
// of two of its days, none of which has a value, suggests ends that widen
// it, never one past its other end, and, of the total of a set of one
// account, no fewer accounts (period_end_missing); and that once C1.1
// counts, and the flows hold it, the gain is the buy's cost, -0.40.
func TestReturnsUnexplainedStretch(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	snapshots := []history.ValSnapshot{
		snapshotOf(t, "S0", 1, at("2026-04-24", 20, 30), 754821, held{"VTI", 110_000_000, 250}),
		snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 754821, held{"VTI", 110_000_000, 250}),
		snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 779781, held{"VTI", 114_000_000, 250}),
	}
	rows := []history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), 100000),
		apiRow("T2", "2026-05-05", at("2026-05-05", 11, 0), -100040, vtiMove(4_000_000)),
	}
	deposit := fileRow("C1.1", "2026-05-06", "2026-05-06", 25000)
	deposit.Kind, deposit.CountedWhy, deposit.Flags = "MoneyLink Deposit", "held_out", []string{"held_out"}
	now, vti := at("2026-05-11", 12, 0), flat(map[string]float64{"VTI": 250})

	in := covering(inputOf(rows, []history.ValRow{deposit}, snapshots...), "api", dayRun{"2026-04-20", "2026-05-20"})
	in.Flows = &history.FlowReport{Flows: []history.CashFlow{cashFlow(1, "T1", "2026-05-04", "deposit", 100000)}}
	s := valued(t, in, "2026-04-24", "2026-05-10", now, vti)
	unexplained := Refusal{
		Code: "values_unexplained", Refs: []string{"S1", "S2"},
		Text: "Schwab ...001: S1 to S2 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates " +
			"may explain; the values of the period hold it and its flows do not, so that a return across the stretch would count it as gain or loss",
		Fix: "schwabtx edit C1.1 -link none, if no API row is it",
	}
	for _, account := range []int64{1, 0} {
		r := s.Returns(account, "2026-04-24", "2026-05-08")
		if !reflect.DeepEqual(r.Refused, []Refusal{unexplained}) || r.GainCents != nil || worth(r.Start.Cents) != "35048.21" ||
			worth(r.End.Cents) != "36297.81" || r.InCents != 100000 || r.FlowsKnown {
			t.Errorf("A%d across the stretch: refused %+v, gain %s, from %s to %s, in %s, flows known %v; want %+v, no gain, from 35048.21 "+
				"to 36297.81, in 1000.00, the flows not known", account, r.Refused, worth(r.GainCents), worth(r.Start.Cents), worth(r.End.Cents),
				formatCents(r.InCents), r.FlowsKnown, unexplained)
		}
	}
	for _, c := range []struct {
		from, to nytime.Date
		gain     string
	}{{"2026-04-24", "2026-04-30", "0.00"}, {"2026-05-08", "2026-05-10", "0.00"}} {
		if r := s.Returns(1, c.from, c.to); len(r.Refused) > 0 || worth(r.GainCents) != c.gain {
			t.Errorf("from %s to %s, beside the stretch: refused %+v, gain %s; want nothing refused and %s", c.from, c.to, r.Refused,
				worth(r.GainCents), c.gain)
		}
	}
	// Two days of the stretch: each end moves out of the period, which no
	// day of has a value, never past its other end; and the total of a set
	// of one account suggests no fewer accounts.
	for _, c := range []struct {
		account int64
		label   string
		refs    []string
		missing string
	}{
		{1, "Schwab ...001", nil, ""},
		{0, "the set's total", []string{"A1"}, "; Schwab ...001 has no value on the day, which the set's total needs"},
	} {
		end := func(day nytime.Date, which, suggestion string) Refusal {
			return Refusal{
				Code: "period_end_missing", Refs: c.refs,
				Text: fmt.Sprintf("%s has no value on %s, the period's %s day: the nearest days of the series that have one are 2026-04-30, "+
					"before it, and 2026-05-08, after it%s", c.label, day, which, c.missing),
				Fix: fmt.Sprintf("what schwabtx values -from %s -to %s -gaps names, which fills the day; or a period whose %s day has a value, "+
					"such as %s", day, day, which, suggestion),
			}
		}
		want := []Refusal{end("2026-05-02", "first", "-from 2026-04-30"), end("2026-05-03", "last", "-to 2026-05-08"), unexplained}
		if r := s.Returns(c.account, "2026-05-02", "2026-05-03"); !reflect.DeepEqual(r.Refused, want) {
			t.Errorf("A%d from 2026-05-02 to 2026-05-03: refused %+v, want %+v", c.account, r.Refused, want)
		}
	}

	deposit.CountedWhy, deposit.Flags = "file", nil
	in = covering(inputOf(append(slices.Clone(rows), deposit), nil, snapshots...), "api", dayRun{"2026-04-20", "2026-05-20"})
	in.Flows = &history.FlowReport{Flows: []history.CashFlow{
		cashFlow(1, "T1", "2026-05-04", "deposit", 100000), cashFlow(1, "C1.1", "2026-05-06", "deposit", 25000),
	}}
	s = valued(t, in, "2026-04-24", "2026-05-10", now, vti)
	for _, account := range []int64{1, 0} {
		r := s.Returns(account, "2026-04-24", "2026-05-08")
		if len(r.Refused) > 0 || worth(r.GainCents) != "-0.40" || r.InCents != 125000 || len(r.Values) != 15 {
			t.Errorf("A%d with C1.1 counted: refused %+v, gain %s, in %s, %d values; want nothing refused, -0.40, in 1250.00, 15 values",
				account, r.Refused, worth(r.GainCents), formatCents(r.InCents), len(r.Values))
		}
	}
}

// TestReturnsUnexplainedUncrossable holds RM example 2 through Returns where
// no rebuild crosses the stretch from S1 to S2, which keeps no day missing
// because it does not agree: a period whose values come from snapshots
// either side of it is refused still (values_unexplained), of the account
// and of the total, though the math would bridge its days with a gain of
// 249.60 that is the deposit that the store holds out, C1.1; and a period
// whose values come from one side refuses nothing. With T2's amount
// unknown, the day before T2 is rebuilt forward from S1 and the days after
// it back from S2, and the refusal names what the stretch's rows leave
// unexplained with T2's amount taken as none, and the commands of both
// candidates. With no carrier covering 2026-05-01, S1 stands for its own
// days and the days from 2026-05-06 are rebuilt back from S2, and the
// refusal names the 250.00; once C1.1 counts, and the flows hold it, the
// stretch agrees, though no rebuild crosses it still, and the gain is the
// buy's cost, -0.40.
func TestReturnsUnexplainedUncrossable(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	snapshots := []history.ValSnapshot{
		snapshotOf(t, "S0", 1, at("2026-04-24", 20, 30), 754821, held{"VTI", 110_000_000, 250}),
		snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 754821, held{"VTI", 110_000_000, 250}),
		snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 779781, held{"VTI", 114_000_000, 250}),
	}
	buy := apiRow("T2", "2026-05-05", at("2026-05-05", 11, 0), -100040, vtiMove(4_000_000))
	rows := []history.ValRow{apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), 100000), buy}
	deposit := fileRow("C1.1", "2026-05-06", "2026-05-06", 25000)
	deposit.Kind, deposit.CountedWhy, deposit.Flags = "MoneyLink Deposit", "held_out", []string{"held_out"}
	now, vti := at("2026-05-11", 12, 0), flat(map[string]float64{"VTI": 250})
	flows := []history.CashFlow{cashFlow(1, "T1", "2026-05-04", "deposit", 100000)}
	refusal := func(text, fix string) Refusal {
		return Refusal{
			Code: "values_unexplained", Refs: []string{"S1", "S2"},
			Text: "Schwab ...001: S1 to S2 does not agree, and " + text + "; the values of the period come from either side of it, " +
				"and its flows, which are the rows', may not hold what they differ by, so that a return across the stretch may count it as gain or loss",
			Fix: fix,
		}
	}
	// check holds that each period of across is refused as want, of the
	// account and of the total, and that each of beside gains 0.00.
	check := func(what string, s *Series, want Refusal, across, beside [][2]nytime.Date) {
		t.Helper()
		for _, p := range across {
			for _, account := range []int64{1, 0} {
				if r := s.Returns(account, p[0], p[1]); !reflect.DeepEqual(r.Refused, []Refusal{want}) || r.GainCents != nil {
					t.Errorf("%s: A%d from %s to %s: refused %+v, gain %s; want %+v and no gain", what, account, p[0], p[1], r.Refused,
						worth(r.GainCents), want)
				}
			}
		}
		for _, p := range beside {
			if r := s.Returns(1, p[0], p[1]); len(r.Refused) > 0 || worth(r.GainCents) != "0.00" {
				t.Errorf("%s: from %s to %s, beside the stretch: refused %+v, gain %s; want nothing refused and 0.00", what, p[0], p[1],
					r.Refused, worth(r.GainCents))
			}
		}
	}

	buy.AmountCents = nil
	in := covering(inputOf([]history.ValRow{rows[0], buy}, []history.ValRow{deposit}, snapshots...), "api", dayRun{"2026-04-20", "2026-05-20"})
	in.Flows = &history.FlowReport{Flows: flows}
	s := valued(t, in, "2026-04-24", "2026-05-10", now, vti)
	sameDays(t, "T2's amount unknown", s, map[string]string{
		"2026-04-24..2026-04-26": "exact at S0",
		"2026-04-27..2026-04-30": "rebuilt forward S0",
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "rebuilt forward S1 one_sided",
		"2026-05-05":             "missing unknown_row waiting_row",
		"2026-05-06..2026-05-07": "rebuilt back S2 one_sided",
		"2026-05-08..2026-05-10": "exact at S2",
	})
	check("T2's amount unknown", s, refusal("a row of unknown amount or quantity keeps a rebuild from crossing it: the rows posted between them "+
		"leave -750.40 of cash unexplained, what the store could not read of T2 taken as none",
		"schwabtx edit T2 -count no, if it moved nothing; else none yet: open question U10, "+
			"whether the series rounds an amount or a quantity that the store could not read; "+
			"or schwabtx edit C1.1 -link none, if no API row is it"),
		[][2]nytime.Date{{"2026-04-24", "2026-05-08"}, {"2026-05-01", "2026-05-08"}, {"2026-05-04", "2026-05-06"}},
		[][2]nytime.Date{{"2026-04-24", "2026-05-04"}, {"2026-05-06", "2026-05-10"}})

	covers := []dayRun{{"2026-04-20", "2026-04-30"}, {"2026-05-02", "2026-05-20"}}
	in = covering(inputOf(rows, []history.ValRow{deposit}, snapshots...), "api", covers...)
	in.Flows = &history.FlowReport{Flows: flows}
	s = valued(t, in, "2026-04-24", "2026-05-10", now, vti)
	sameDays(t, "2026-05-01 not covered", s, map[string]string{
		"2026-04-24..2026-04-26": "exact at S0",
		"2026-04-27..2026-04-30": "rebuilt forward S0 one_sided",
		"2026-05-01..2026-05-03": "exact at S1 unconfirmed",
		"2026-05-04..2026-05-05": "missing not_whole waiting_row",
		"2026-05-06..2026-05-07": "rebuilt back S2 one_sided",
		"2026-05-08..2026-05-10": "exact at S2",
	})
	check("2026-05-01 not covered", s, refusal("a day of it that no carrier covers keeps a rebuild from crossing it: the rows posted between them "+
		"leave 250.00 of cash unexplained", "schwabtx edit C1.1 -link none, if no API row is it"),
		[][2]nytime.Date{{"2026-05-01", "2026-05-08"}, {"2026-05-02", "2026-05-06"}},
		[][2]nytime.Date{{"2026-05-01", "2026-05-03"}, {"2026-05-06", "2026-05-10"}})

	deposit.CountedWhy, deposit.Flags = "file", nil
	in = covering(inputOf(append(slices.Clone(rows), deposit), nil, snapshots...), "api", covers...)
	in.Flows = &history.FlowReport{Flows: append(slices.Clone(flows), cashFlow(1, "C1.1", "2026-05-06", "deposit", 25000))}
	s = valued(t, in, "2026-04-24", "2026-05-10", now, vti)
	for _, account := range []int64{1, 0} {
		r := s.Returns(account, "2026-05-01", "2026-05-08")
		if len(r.Refused) > 0 || worth(r.GainCents) != "-0.40" || r.InCents != 125000 {
			t.Errorf("A%d with C1.1 counted: refused %+v, gain %s, in %s; want nothing refused, -0.40, in 1250.00",
				account, r.Refused, worth(r.GainCents), formatCents(r.InCents))
		}
	}
}

// TestReturnsFlowUnvalued holds that a period is refused when the value of
// one of its flows is not known (flow_unvalued), each flow named with why
// and what settles it: shares moved out of an instrument whose read of
// daily prices holds no candle of the row's day, so that the series knows
// no value of them that day, though the day has a value, since the
// account holds none of it at its end; and a deposit whose amount the
// store could not read, which also keeps a rebuild from crossing the
// stretch between the period's two snapshots, so that the period, whose
// ends come from either side of it, is refused as its values may hold the
// deposit (values_unexplained). Its flows are not known (FlowsKnown).
func TestReturnsFlowUnvalued(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	out := apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), 0, history.ValMove{Instrument: "AAPL", Micros: new(int64(-5_000_000))})
	out.Kind, out.Category = "RECEIVE_AND_DELIVER", "transfer_out"
	deposit := apiRow("T2", "2026-05-04", at("2026-05-04", 11, 0), 0)
	deposit.AmountCents = nil
	in := stocksInput("2026-04-27", "2026-05-08", []history.ValRow{out, deposit}, map[string]*history.ValPrices{
		"VTI":  readOf(t, "P1", "2026-04-30", "2026-05-04", at("2026-05-05", 7, 0), map[nytime.Date]float64{"2026-04-30": 100, "2026-05-01": 100, "2026-05-04": 100}),
		"AAPL": readOf(t, "P2", "2026-04-30", "2026-05-04", at("2026-05-05", 7, 0), map[nytime.Date]float64{"2026-04-30": 200, "2026-05-01": 200}),
	}, &history.FlowReport{Flows: []history.CashFlow{
		{
			AccountID: 1, Account: "Schwab ...001", Ref: "T1", Day: "2026-05-04", Category: "transfer_out", CashCents: new(int64(0)),
			Shares: []history.FlowShares{{Symbol: "AAPL", Instrument: "AAPL", QuantityMicros: new(int64(-5_000_000))}},
		},
		{AccountID: 1, Account: "Schwab ...001", Ref: "T2", Day: "2026-05-04", Category: "deposit"},
	}},
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100_000, held{"VTI", 10_000_000, 100}, held{"AAPL", 5_000_000, 200}),
		snapshotOf(t, "S2", 1, at("2026-05-04", 16, 5), 100_000, held{"VTI", 10_000_000, 100}))
	s, err := Compute(in, Options{From: "2026-05-01", To: "2026-05-04", Now: at("2026-05-05", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	r := s.Returns(1, "2026-05-01", "2026-05-04")
	if worth(r.Start.Cents) != "3000.00" || worth(r.End.Cents) != "2000.00" || r.Unknown != 2 || len(r.Flows) > 0 || r.GainCents != nil ||
		r.FlowsKnown {
		t.Fatalf("from %s to %s, %d flows unknown, %d known, gain %s, flows known %v; want 3000.00 to 2000.00, 2 unknown, none known, "+
			"no gain, the flows not known", worth(r.Start.Cents), worth(r.End.Cents), r.Unknown, len(r.Flows), worth(r.GainCents), r.FlowsKnown)
	}
	aapl := s.Accounts[0].valued["T1"].why
	want := []Refusal{
		{
			Code: "values_unexplained", Refs: []string{"S1", "S2"},
			Text: "Schwab ...001: S1 to S2 does not agree, and a row of unknown amount or quantity keeps a rebuild from crossing it: " +
				"the rows posted between them leave nothing unexplained but what the store could not read of T2; the values of the period " +
				"come from either side of it, and its flows, which are the rows', may not hold what they differ by, so that a " +
				"return across the stretch may count it as gain or loss",
			Fix: "schwabtx edit T2 -count no, if it moved nothing; else none yet: open question U10, " +
				"whether the series rounds an amount or a quantity that the store could not read",
		},
		{
			Code: "flow_unvalued", IDs: []string{"AAPL"}, Refs: []string{"T1"},
			Text: "Schwab ...001: T1, a flow of 2026-05-04, has no value: " + aapl[0].Text,
			Fix:  s.fix(&Issue{AccountID: 1, Code: aapl[0].Code, IDs: []string{"AAPL"}, Runs: [][2]nytime.Date{{"2026-05-04", "2026-05-04"}}}),
		},
		{
			Code: "flow_unvalued", Refs: []string{"T2"},
			Text: "Schwab ...001: T2, a flow of 2026-05-04, has no value: the store could not read its amount exactly",
			Fix: "schwabtx edit T2 -count no, if it moved nothing; else none yet: open question U10, " +
				"whether the series rounds an amount or a quantity that the store could not read",
		},
	}
	if len(aapl) != 1 || !slices.Equal(aapl[0].IDs, []string{"AAPL"}) || !reflect.DeepEqual(r.Refused, want) {
		t.Errorf("refused %+v, want %+v", r.Refused, want)
	}
	if aapl[0].Code != "no_candle" || !strings.HasPrefix(want[1].Fix, "schwabtx prices -symbols AAPL -from 2026-05-04") {
		t.Errorf("T1's value is wanting for %+v, fixed by %q; want no_candle, fixed by a read of AAPL's prices from 2026-05-04", aapl[0], want[1].Fix)
	}
}

// TestReturnsFlowsDoNotFit holds that a period whose flows in sum to more
// than cents can hold is refused (flow_unvalued), each flow's value known
// but not their sum, so that its flows are not known (FlowsKnown) and
// InCents and OutCents are 0, no sum of them.
func TestReturnsFlowsDoNotFit(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	in := stocksInput("2026-04-27", "2026-05-08", nil, map[string]*history.ValPrices{
		"VTI": readOf(t, "P1", "2026-04-30", "2026-05-04", at("2026-05-05", 7, 0), map[nytime.Date]float64{"2026-04-30": 100, "2026-05-01": 100, "2026-05-04": 100}),
	}, &history.FlowReport{Flows: []history.CashFlow{
		cashFlow(1, "T1", "2026-05-02", "deposit", 6_000_000_000_000_000_000),
		cashFlow(1, "T2", "2026-05-03", "deposit", 6_000_000_000_000_000_000),
	}},
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100_000, held{"VTI", 10_000_000, 100}),
		snapshotOf(t, "S2", 1, at("2026-05-04", 16, 5), 100_000, held{"VTI", 10_000_000, 100}))
	s, err := Compute(in, Options{From: "2026-05-01", To: "2026-05-04", Now: at("2026-05-05", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	r := s.Returns(1, "2026-05-01", "2026-05-04")
	want := []Refusal{{
		Code: "flow_unvalued", Text: "Schwab ...001: the sum of the period's flows in, or of those out, does not fit in cents",
		Fix: "none: a shorter period: -from, -to",
	}}
	if !reflect.DeepEqual(r.Refused, want) || r.Unknown != 0 || len(r.Flows) != 2 || r.FlowsKnown || r.InCents != 0 || r.OutCents != 0 ||
		r.GainCents != nil {
		t.Errorf("refused %+v, %d flows unknown, %d known, flows known %v, %s in, %s out, gain %s; want %+v, none unknown, 2 known, "+
			"the flows not known, 0.00 in and out, no gain", r.Refused, r.Unknown, len(r.Flows), r.FlowsKnown, formatCents(r.InCents),
			formatCents(r.OutCents), worth(r.GainCents), want)
	}
}

// TestReturnsUnclassifiedRows holds that a period is refused while Flows
// warns of rows of it that the values count and the flows may not
// (flows_unclassified), one refusal of each warning, in the order of
// unclassifiedCodes, naming each row of it, and, of several, the edit of
// each: two rows of cash booked other, a file row that may count twice,
// and a row booked other of an amount that the store could not read, but
// not a flow of such an amount, which has no value (flow_unvalued)
// instead; that a warning of the first day, whose flows its value holds,
// refuses nothing and is noted nothing, while one of no day, which may be
// of any day of the period, refuses, or is noted; and that two journals
// booked without their other side are passed on as one note, in words that
// agree with how many rows it names, as the refusals' are.
func TestReturnsUnclassifiedRows(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	deposit := cashFlow(1, "T5", "2026-05-04", "deposit", 0)
	deposit.Cents, deposit.CashCents = nil, nil
	warn := func(ref string, day nytime.Date, code string) history.FlowWarning {
		return history.FlowWarning{AccountID: 1, Ref: ref, Day: day, Code: code}
	}
	in := stocksInput("2026-04-27", "2026-05-08", nil, map[string]*history.ValPrices{}, &history.FlowReport{
		Flows: []history.CashFlow{deposit, cashFlow(1, "T6", "2026-05-04", "journal", 10000), cashFlow(1, "T7", "2026-05-05", "journal", -10000)},
		Warnings: []history.FlowWarning{
			warn("T1", "2026-05-04", "unclassified_cash"), warn("T2", "2026-05-05", "unclassified_cash"), warn("T3", "2026-05-01", "unclassified_cash"),
			warn("T8", "", "unclassified_cash"),
			warn("C1", "2026-05-05", "late_api_row"),
			warn("T4", "2026-05-05", "unknown_amount"), warn("T5", "2026-05-04", "unknown_amount"),
			warn("T6", "2026-05-04", "unpaired_journal"), warn("T7", "2026-05-05", "unpaired_journal"),
			warn("T9", "", "unexpected_sign"), warn("T10", "2026-05-01", "unexpected_sign"),
		},
	},
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100_000),
		snapshotOf(t, "S2", 1, at("2026-05-05", 16, 5), 100_000))
	s, err := Compute(in, Options{From: "2026-05-01", To: "2026-05-05", Now: at("2026-05-06", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	r := s.Returns(1, "2026-05-01", "2026-05-05")
	unknownRow := "schwabtx edit %s -count no, if it moved nothing; else none yet: open question U10, " +
		"whether the series rounds an amount or a quantity that the store could not read"
	want := []Refusal{
		{
			Code: "flows_unclassified", Refs: []string{"T1", "T2", "T8"},
			Text: "Schwab ...001: T1, T2 and T8 moved cash that nothing classifies, booked other, which the values count and the flows do not, " +
				"so that a deposit or a withdrawal would be gain or loss (unclassified_cash)",
			Fix: "schwabtx edit REF -category deposit or -category withdrawal, if it came in or went out; " +
				"else -category of what it is, such as interest or fee, of each of them",
		},
		{
			Code: "flows_unclassified", Refs: []string{"C1"},
			Text: "Schwab ...001: C1 may be an API row that counts too, so that its money may count twice (late_api_row)",
			Fix:  "schwabtx edit C1 -link T… with the API row that is it, and -count auto if you gave -count yes; else -reject T…",
		},
		{
			Code: "flows_unclassified", Refs: []string{"T4"},
			Text: "Schwab ...001: T4 moved an amount that the store could not read exactly, booked other, which may have come in or gone out " +
				"(unknown_amount)",
			Fix: fmt.Sprintf(unknownRow, "T4"),
		},
		{
			Code: "flow_unvalued", Refs: []string{"T5"},
			Text: "Schwab ...001: T5, a flow of 2026-05-04, has no value: the store could not read its amount exactly",
			Fix:  fmt.Sprintf(unknownRow, "T5"),
		},
	}
	notes := []Reason{
		{Code: "unexpected_sign", Refs: []string{"T9"}, Text: "T9 is a flow of a sign that its category does not have, as a deposit out, counted by its sign"},
		{Code: "unpaired_journal", Refs: []string{"T6", "T7"}, Text: "T6 and T7 are journals that you booked without their other side, counted by their sign"},
	}
	if !reflect.DeepEqual(r.Refused, want) || !reflect.DeepEqual(r.Notes, notes) || r.GainCents != nil || r.Unknown != 1 ||
		formatCents(r.InCents) != "100.00" || formatCents(r.OutCents) != "100.00" {
		t.Errorf("refused %+v, notes %+v, gain %s, %d unknown, in %s, out %s; want %+v, %+v, no gain, 1 unknown, in and out 100.00",
			r.Refused, r.Notes, worth(r.GainCents), r.Unknown, formatCents(r.InCents), formatCents(r.OutCents), want, notes)
	}
}

// TestReturnsFlowsKnown holds that what flowed in and out is what every
// flow of the period moved (FlowsKnown) only while no refusal but
// period_end_missing says that a flow may be missing from it: a deposit of
// 100.00 beside a row of cash booked other, which may be a deposit or a
// withdrawal that the flows do not count, is not all that flowed in
// (flows_unclassified), though the deposit's value is known; without that
// row, a period from a day before the series, which has no value, has
// every flow known, the 100.00 in, and no gain.
func TestReturnsFlowsKnown(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	for _, c := range []struct {
		what     string
		warnings []history.FlowWarning
		from     nytime.Date
		refused  []string
		known    bool
	}{
		{
			"beside a row booked other",
			[]history.FlowWarning{{AccountID: 1, Ref: "T2", Day: "2026-05-04", Code: "unclassified_cash"}},
			"2026-05-01",
			[]string{"flows_unclassified"},
			false,
		},
		{"from a day before the series", nil, "2026-04-27", []string{"period_end_missing"}, true},
	} {
		in := stocksInput("2026-04-27", "2026-05-08", nil, map[string]*history.ValPrices{}, &history.FlowReport{
			Flows: []history.CashFlow{cashFlow(1, "T1", "2026-05-04", "deposit", 10000)}, Warnings: c.warnings,
		},
			snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100_000),
			snapshotOf(t, "S2", 1, at("2026-05-05", 16, 5), 100_000))
		s, err := Compute(in, Options{From: "2026-04-28", To: "2026-05-05", Now: at("2026-05-06", 12, 0)})
		if err != nil {
			t.Fatal(err)
		}
		r := s.Returns(1, c.from, "2026-05-05")
		if !slices.Equal(refusedCodes(r), c.refused) || r.FlowsKnown != c.known || r.InCents != 10000 || r.OutCents != 0 || r.Unknown != 0 ||
			r.GainCents != nil {
			t.Errorf("%s: refused %v, flows known %v, in %s, out %s, %d unknown, gain %s; want refused %v, flows known %v, in 100.00, "+
				"out 0.00, none unknown, no gain", c.what, refusedCodes(r), r.FlowsKnown, formatCents(r.InCents), formatCents(r.OutCents),
				r.Unknown, worth(r.GainCents), c.refused, c.known)
		}
	}
}

// TestReturnsInternalJournal holds that a journal between two accounts of
// the set, which nets on one day, is a flow of each account, out of one
// and into the other, and none of the set's, whose total it leaves as it
// was; and that a flow of another sign than its category's is passed on
// as a note of the account's return and of the set's.
func TestReturnsInternalJournal(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	rows := []history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -50000),
		ofAccount2(apiRow("T2", "2026-05-04", at("2026-05-04", 10, 0), 50000)),
		ofAccount2(apiRow("T3", "2026-05-05", at("2026-05-05", 9, 0), 10000)),
	}
	journal := func(account int64, ref, pair string, cents int64) history.CashFlow {
		f := cashFlow(account, ref, "2026-05-04", "journal", cents)
		f.PairRef, f.PairAccountID, f.Internal = pair, 3-account, true
		return f
	}
	in := stocksInput("2026-04-27", "2026-05-08", rows, map[string]*history.ValPrices{}, &history.FlowReport{
		Flows: []history.CashFlow{journal(1, "T1", "T2", -50000), journal(2, "T2", "T1", 50000), cashFlow(2, "T3", "2026-05-05", "withdrawal", 10000)},
		Warnings: []history.FlowWarning{{
			AccountID: 2, Ref: "T3", Day: "2026-05-05", Code: "unexpected_sign", Text: "a withdrawal of the other sign, counted by its sign", Cents: new(int64(10000)),
		}},
	},
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100_000),
		snapshotOf(t, "S2", 2, at("2026-05-01", 16, 5), 0),
		snapshotOf(t, "S3", 1, at("2026-05-05", 16, 5), 50_000),
		snapshotOf(t, "S4", 2, at("2026-05-05", 16, 5), 60_000))
	s, err := Compute(in, Options{From: "2026-05-01", To: "2026-05-05", Now: at("2026-05-06", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	sign := Reason{
		Code: "unexpected_sign", Refs: []string{"T3"},
		Text: "T3 is a flow of a sign that its category does not have, as a deposit out, counted by its sign",
	}
	for _, c := range []struct {
		account          int64
		flows            []returns.Flow
		in, out, gain    string
		notes            []Reason
		start, end, what string
	}{
		{1, []returns.Flow{{Day: "2026-05-04", Amount: -500}}, "0.00", "500.00", "0.00", nil, "1000.00", "500.00", "...001, out"},
		{2, []returns.Flow{{Day: "2026-05-04", Amount: 500}, {Day: "2026-05-05", Amount: 100}}, "600.00", "0.00", "0.00", []Reason{sign}, "0.00", "600.00", "...002, in"},
		{0, []returns.Flow{{Day: "2026-05-05", Amount: 100}}, "100.00", "0.00", "0.00", []Reason{sign}, "1000.00", "1100.00", "the set, neither"},
	} {
		r := s.Returns(c.account, "2026-05-01", "2026-05-05")
		if !slices.Equal(r.Flows, c.flows) || formatCents(r.InCents) != c.in || formatCents(r.OutCents) != c.out || worth(r.GainCents) != c.gain ||
			!reflect.DeepEqual(r.Notes, c.notes) || worth(r.Start.Cents) != c.start || worth(r.End.Cents) != c.end || len(r.Refused) > 0 {
			t.Errorf("%s: flows %v, in %s, out %s, gain %s, notes %+v, from %s to %s, refused %+v; want flows %v, in %s, out %s, gain %s, "+
				"notes %+v, from %s to %s, nothing refused", c.what, r.Flows, formatCents(r.InCents), formatCents(r.OutCents), worth(r.GainCents),
				r.Notes, worth(r.Start.Cents), worth(r.End.Cents), r.Refused, c.flows, c.in, c.out, c.gain, c.notes, c.start, c.end)
		}
	}
}

// TestReturnsUnclassifiedShares holds revision R1/F1: shares received by a
// RECEIVE_AND_DELIVER row booked other, into a holding of VTI and into a
// holding of none, count in the values, so that a return over the row's
// day is refused (flows_unclassified), naming the row and the edit that
// classifies it, until it is classified transfer_in; then the transfer is
// a flow valued at the series' price of its day, 204.00 a share, as the
// day's holding is, and not at the row's 150.00, so that the return counts
// nothing of the transfer as gain: 1.4625% and 600.00 into the holding of
// VTI, 0.3289% and 100.00 into none.
func TestReturnsUnclassifiedShares(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	prices := map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-06-04", "2026-06-10", at("2026-06-11", 7, 0), map[nytime.Date]float64{
		"2026-06-04": 200, "2026-06-05": 202, "2026-06-08": 204, "2026-06-09": 203, "2026-06-10": 205,
	})}
	for _, c := range []struct {
		what               string
		before             []held
		start, end         string
		twr, gain          string
		valuesWhenRefused  bool
		holdingBeforeShare int64
	}{
		{"into a holding of VTI", []held{{"VTI", 100_000_000, 200}}, "30000.00", "51000.00", "1.4625%", "600.00", false, 100},
		{"into a holding of none", nil, "10000.00", "30500.00", "0.3289%", "100.00", true, 0},
	} {
		for _, classified := range []bool{false, true} {
			row := apiRow("T1", "2026-06-08", at("2026-06-08", 10, 0), 0, vtiMove(100_000_000))
			row.Kind, row.Category = "RECEIVE_AND_DELIVER", "other"
			report := &history.FlowReport{Warnings: []history.FlowWarning{{
				AccountID: 1, Ref: "T1", Day: "2026-06-08", Code: "unclassified_shares",
				Text: "shares moved in or out by a row booked other: if it is a transfer, set its category (schwabtx edit), or a return over this day is not to be trusted",
			}}}
			if classified {
				row.Category = "transfer_in"
				report = &history.FlowReport{Flows: []history.CashFlow{{
					AccountID: 1, Account: "Schwab ...001", Ref: "T1", Day: "2026-06-08", Category: "transfer_in", Kind: "RECEIVE_AND_DELIVER",
					Cents: new(int64(1_500_000)), CashCents: new(int64(0)),
					Shares: []history.FlowShares{{Symbol: "VTI", Instrument: "VTI", QuantityMicros: new(int64(100_000_000)), Price: new(150.0)}},
				}}}
			}
			in := stocksInput("2026-06-01", "2026-06-12", []history.ValRow{row}, prices, report,
				snapshotOf(t, "S1", 1, at("2026-06-04", 16, 5), 1_000_000, c.before...),
				snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 1_000_000, held{"VTI", 100_000_000 + c.holdingBeforeShare*1_000_000, 205}))
			s, err := Compute(in, Options{From: "2026-06-04", To: "2026-06-10", Now: at("2026-06-11", 12, 0)})
			if err != nil {
				t.Fatal(err)
			}
			r := s.Returns(1, "2026-06-04", "2026-06-10")
			what := fmt.Sprintf("%s, classified %t", c.what, classified)
			if !classified {
				want := Refusal{
					Code: "flows_unclassified", Refs: []string{"T1"},
					Text: "Schwab ...001: T1 moved shares in or out, booked other, which the values count and the flows do not, " +
						"so that a transfer's value would be gain or loss (unclassified_shares)",
					Fix: "schwabtx edit T1 -category transfer_in or -category transfer_out, if it moved them in or out; " +
						"else -category of what it is, such as buy, sell or dividend",
				}
				if i := slices.Index(refusedCodes(r), "flows_unclassified"); i < 0 || !reflect.DeepEqual(r.Refused[i], want) || r.GainCents != nil {
					t.Errorf("%s: refused %+v, gain %s; want %+v among them and no gain", what, r.Refused, worth(r.GainCents), want)
				}
				if c.valuesWhenRefused && (worth(r.Start.Cents) != c.start || worth(r.End.Cents) != c.end || len(r.Refused) != 1) {
					t.Errorf("%s: from %s to %s, refused %v; want %s to %s, refused flows_unclassified alone",
						what, worth(r.Start.Cents), worth(r.End.Cents), refusedCodes(r), c.start, c.end)
				}
				continue
			}
			valued := Reason{
				Code: "flow_valued", IDs: []string{"VTI"}, Refs: []string{"T1"},
				Text: "T1 moved shares in or out, valued at the series' prices of its day, as the holdings are, and not at the row's own prices, " +
					"so that the return counts no difference of the two as gain or loss",
			}
			if got := percent(t, what, r, 4); got != c.twr || worth(r.GainCents) != c.gain || len(r.Refused) > 0 ||
				!slices.Equal(r.Flows, []returns.Flow{{Day: "2026-06-08", Amount: 20400}}) || r.InCents != 2_040_000 ||
				!reflect.DeepEqual(r.Notes, []Reason{valued}) || worth(r.Start.Cents) != c.start || worth(r.End.Cents) != c.end {
				t.Errorf("%s: %s, a gain of %s, from %s to %s, flows %v, notes %+v, refused %+v; want %s, a gain of %s, from %s to %s, "+
					"a flow of 20400.00 noted flow_valued", what, got, worth(r.GainCents), worth(r.Start.Cents), worth(r.End.Cents), r.Flows, r.Notes,
					r.Refused, c.twr, c.gain, c.start, c.end)
			}
		}
	}
}

// TestReturnsSharesWithCash holds that a flow of shares with cash, 10 VTI
// transferred in with 100.00, is valued at the series' price of its day,
// 204.00 a share, plus that cash, 2140.00 in all, so that the cash counts
// as what flowed in and not as gain: from 30000.00 to 32650.00, a gain of
// 510.00.
func TestReturnsSharesWithCash(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	row := apiRow("T1", "2026-06-08", at("2026-06-08", 10, 0), 10000, vtiMove(10_000_000))
	row.Kind, row.Category = "RECEIVE_AND_DELIVER", "transfer_in"
	in := stocksInput("2026-06-01", "2026-06-12", []history.ValRow{row}, map[string]*history.ValPrices{
		"VTI": readOf(t, "P1", "2026-06-04", "2026-06-10", at("2026-06-11", 7, 0), map[nytime.Date]float64{
			"2026-06-04": 200, "2026-06-05": 202, "2026-06-08": 204, "2026-06-09": 203, "2026-06-10": 205,
		}),
	}, &history.FlowReport{Flows: []history.CashFlow{{
		AccountID: 1, Account: "Schwab ...001", Ref: "T1", Day: "2026-06-08", Category: "transfer_in", Kind: "RECEIVE_AND_DELIVER",
		Cents: new(int64(160_000)), CashCents: new(int64(10_000)),
		Shares: []history.FlowShares{{Symbol: "VTI", Instrument: "VTI", QuantityMicros: new(int64(10_000_000)), Price: new(150.0)}},
	}}},
		snapshotOf(t, "S1", 1, at("2026-06-04", 16, 5), 1_000_000, held{"VTI", 100_000_000, 200}),
		snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 1_010_000, held{"VTI", 110_000_000, 205}))
	s, err := Compute(in, Options{From: "2026-06-04", To: "2026-06-10", Now: at("2026-06-11", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	r := s.Returns(1, "2026-06-04", "2026-06-10")
	if len(r.Refused) > 0 || !slices.Equal(r.Flows, []returns.Flow{{Day: "2026-06-08", Amount: 2140}}) || r.InCents != 214_000 ||
		worth(r.GainCents) != "510.00" || worth(r.Start.Cents) != "30000.00" || worth(r.End.Cents) != "32650.00" {
		t.Errorf("refused %+v, flows %v, in %s, gain %s, from %s to %s; want nothing refused, a flow of 2140.00 in, a gain of 510.00, "+
			"from 30000.00 to 32650.00", r.Refused, r.Flows, formatCents(r.InCents), worth(r.GainCents), worth(r.Start.Cents), worth(r.End.Cents))
	}
}
