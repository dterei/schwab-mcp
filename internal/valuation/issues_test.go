package valuation

import (
	"reflect"
	"testing"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The issues group each account's reasons of its missing days by cause
// (§8.2 step 12, DU §4.11): one issue for each reason, as its code, ids,
// refs and text name it, so that two runs of days that no carrier covers
// are two issues, as are an option and a bond unpriced, while one reason
// on days apart is one issue of two runs. A run is of calendar days, and
// holds a weekend and the days around it. A reason that a day gives twice
// counts once. An issue recovers the days whose only reason is its; a day
// of two reasons recovers for neither. The issues are by account, as the
// series holds them, then by the days recovered, most first, then by the
// days, then by their first day; a day that is not missing is in none.
func TestIssues(t *testing.T) {
	gapA := Reason{Code: "not_whole", Text: "no carrier covers 2026-05-02 to 2026-05-04, so no path crosses it"}
	gapB := Reason{Code: "not_whole", Text: "no carrier covers 2026-05-08 to 2026-05-10, so no path crosses it"}
	option := Reason{Code: "unpriced", IDs: []string{"OPT"}, Text: "OPT is an option"}
	bond := Reason{Code: "unpriced", IDs: []string{"BND"}, Text: "BND is a bond"}
	zero := Reason{Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1"}, Text: "S1 values its 10 of 00507V109 at 0, which is no price"}
	unread := Reason{Code: "no_price_read", IDs: []string{"VTI"}, Text: "the store holds no read of VTI's daily prices that served candles"}
	noAnchor := Reason{Code: "no_anchor", Refs: []string{"S2"}, Text: "none of the account's snapshots anchors it: S2 (no_liquidation_value)"}
	days, err := calendar("2026-05-01", "2026-05-12")
	if err != nil {
		t.Fatal(err)
	}
	// series returns an account's days, missing for the reasons of each day
	// that reasons give, else exact.
	series := func(id int64, reasons map[nytime.Date][]Reason) AccountSeries {
		as := AccountSeries{AccountID: id}
		for _, c := range days {
			d := Day{Day: c.day, Mark: Exact, Reasons: reasons[c.day]}
			if len(d.Reasons) > 0 {
				d.Mark = Missing
			}
			as.Days = append(as.Days, d)
		}
		return as
	}
	all := map[nytime.Date][]Reason{}
	for _, c := range days {
		all[c.day] = []Reason{noAnchor}
	}
	s := &Series{Accounts: []AccountSeries{
		series(1, map[nytime.Date][]Reason{
			"2026-05-02": {gapA},
			"2026-05-03": {gapA},
			"2026-05-04": {gapA, zero},
			"2026-05-06": {option},
			"2026-05-07": {option, option},
			"2026-05-08": {gapB},
			"2026-05-09": {gapB},
			"2026-05-10": {gapB},
			"2026-05-11": {option, bond},
			"2026-05-12": {unread},
		}),
		series(2, all),
	}}
	run := func(from, to nytime.Date) [2]nytime.Date { return [2]nytime.Date{from, to} }
	want := []Issue{
		{
			AccountID: 1, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-05-08", "2026-05-10")}, Days: 3, Recovers: 3, Text: gapB.Text,
			Fix: "export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then " +
				"schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > f.json, N the days back to the day " +
				"before the first of them, then schwabtx import f.json",
		},
		{
			AccountID: 1, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-05-02", "2026-05-04")}, Days: 3, Recovers: 2, Text: gapA.Text,
			Fix: "export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then " +
				"schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > f.json, N the days back to the day " +
				"before the first of them, then schwabtx import f.json",
		},
		{
			AccountID: 1, Code: "unpriced", IDs: []string{"OPT"}, Runs: [][2]nytime.Date{run("2026-05-06", "2026-05-07"), run("2026-05-11", "2026-05-11")},
			Days: 3, Recovers: 2, Text: option.Text,
			Fix: "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		},
		{
			AccountID: 1, Code: "no_price_read", IDs: []string{"VTI"}, Runs: [][2]nytime.Date{run("2026-05-12", "2026-05-12")}, Days: 1, Recovers: 1,
			Text: unread.Text, Fix: "schwabtx prices -symbols VTI -from 2026-05-12",
		},
		{
			AccountID: 1, Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1"}, Runs: [][2]nytime.Date{run("2026-05-04", "2026-05-04")},
			Days: 1, Text: zero.Text, Fix: "none yet: open question U5, whether a holding that Schwab values at 0 is worth 0",
		},
		{
			AccountID: 1, Code: "unpriced", IDs: []string{"BND"}, Runs: [][2]nytime.Date{run("2026-05-11", "2026-05-11")}, Days: 1, Text: bond.Text,
			Fix: "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		},
		{
			AccountID: 2, Code: "no_anchor", Refs: []string{"S2"}, Runs: [][2]nytime.Date{run("2026-05-01", "2026-05-12")}, Days: 12, Recovers: 12,
			Text: noAnchor.Text, Fix: "a snapshot with current balances: schwabtx snapshot, then schwabtx import",
		},
	}
	if got := issuesOf(s); !reflect.DeepEqual(got, want) {
		t.Errorf("the issues are")
		for _, is := range got {
			t.Errorf("  %+v", is)
		}
		t.Errorf("want")
		for _, is := range want {
			t.Errorf("  %+v", is)
		}
	}
}

// Each code's issue names its fix (§9 of the design): the command, with the
// instrument, row or first day that it needs; or "none:" and why nothing
// can; or "none yet:" and the open question that would. A stretch that does
// not agree is settled by the commands of its candidates that explain it,
// or of every candidate when none does, or, with none, by an import of the
// History of its days.
func TestIssueFixes(t *testing.T) {
	s := &Series{Stretches: []Stretch{
		{AccountID: 1, From: "S1", To: "S2", Candidates: []Candidate{
			{Ref: "C1.1", Why: "held_out", Settle: "schwabtx edit C1.1 -link none, if no API row is it", Explains: true},
			{Ref: "T2", Why: "pending", Settle: "schwabtx edit T2 -count no, if Schwab did not book it"},
			{Ref: "C1.3", Why: "held_out", Settle: "schwabtx edit C1.3 -link none, if no API row is it", Explains: true},
		}},
		{AccountID: 1, From: "S2", To: "S3", Candidates: []Candidate{
			{Ref: "T4", Why: "pending", Settle: "schwabtx edit T4 -count no, if Schwab did not book it"},
			{Ref: "T5", Why: "late_api_row", Settle: "schwabtx edit T5 -link T… with the API row that is it, else -reject T…"},
		}},
		{AccountID: 1, From: "S3", To: "S4"},
	}}
	for _, c := range []struct {
		issue Issue
		fix   string
	}{
		{Issue{Code: "disagrees", Refs: []string{"S1", "S2"}}, "schwabtx edit C1.1 -link none, if no API row is it; or schwabtx edit C1.3 -link none, if no API row is it"},
		{
			Issue{Code: "disagrees", Refs: []string{"S2", "S3"}},
			"schwabtx edit T4 -count no, if Schwab did not book it; or schwabtx edit T5 -link T… with the API row that is it, else -reject T…",
		},
		{
			Issue{Code: "disagrees", Refs: []string{"S3", "S4"}},
			"no row that the store holds may explain it: export the account's History of its days on schwab.com, of every type and no symbol, " +
				"then schwabtx import -all-types FILE",
		},
		{Issue{Code: "unknown_row", Refs: []string{"T7"}}, "schwabtx edit T7 -count no, if it moved nothing; else none yet: open question U10"},
		{Issue{Code: "before_history"}, "export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE"},
		{Issue{Code: "before_calendar"}, "none: no session's closes price a day before 2000-01-03, the NYSE calendar's first session"},
		{
			Issue{Code: "fund_unverified", IDs: []string{"SWPPX"}},
			"none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		},
		{Issue{Code: "future", IDs: []string{"/ESZ26"}}, "none: the series does not value a future, or an option on one"},
		{
			Issue{Code: "no_candle", IDs: []string{"AAPL"}, Runs: [][2]nytime.Date{{"2026-05-08", "2026-05-10"}}},
			"schwabtx prices -symbols AAPL -from 2026-05-08, which reads the session again; none for a halt",
		},
		{
			Issue{Code: "basis_unhandled", IDs: []string{"VTI"}},
			"none yet: a later version of the series' rules works out the basis of VTI's closes across a split or a share event; " +
				"when its read of prices may not hold one yet, schwabtx prices -symbols VTI, run after the fifth session after it",
		},
	} {
		c.issue.AccountID = 1
		if got := s.fix(&c.issue); got != c.fix {
			t.Errorf("%s %v %v: the fix is\n%q, want\n%q", c.issue.Code, c.issue.IDs, c.issue.Refs, got, c.fix)
		}
	}
}
