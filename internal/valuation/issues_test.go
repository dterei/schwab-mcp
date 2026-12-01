package valuation

import (
	"reflect"
	"testing"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The issues group each account's reasons of its missing days by cause
// (§8.2 step 12, DU §4.11). The cause of an instrument's price is its code
// and the instrument, whichever anchors, reads or sessions its reasons
// name: Schwab's marks of 0 at S1, S4 and S7 are one zero_mark issue of
// their three refs, and the sessions of one read without a candle with a
// close, as of a halt, one no_candle issue, each with a text of its cause;
// an option unpriced on its anchor's day, for a mark whose sign is not the
// quantity's, and between its anchors' days is one issue, whose text holds
// both reasons', while an option and a bond unpriced are two. The cause of
// a run of days that no carrier covers is the run that its text names, so
// that two runs are two issues. One cause on days apart is one issue of
// two runs. A run is of calendar days, and holds a weekend and the days
// around it. A cause that a day gives twice counts once. An issue counts
// the days that give its cause alone; a day of two causes counts for
// neither. The issues are by account, as the series holds them, then by
// the days of their cause alone, most first, then by the days, then by
// their first day; a day that is not missing is in none.
func TestIssues(t *testing.T) {
	gapA := Reason{Code: "not_whole", Text: "no carrier covers 2026-05-02 to 2026-05-04, so no path crosses it"}
	gapB := Reason{Code: "not_whole", Text: "no carrier covers 2026-05-08 to 2026-05-10, so no path crosses it"}
	option := Reason{Code: "unpriced", IDs: []string{"OPT"}, Text: "OPT is an option"}
	optionMark := Reason{
		Code: "unpriced", IDs: []string{"OPT"}, Refs: []string{"S2"},
		Text: "S2 values its -2 of OPT at 3.10, whose sign is not the quantity's, which is no price",
	}
	bond := Reason{Code: "unpriced", IDs: []string{"BND"}, Text: "BND is a bond"}
	zero := func(ref, micros string) Reason {
		return Reason{Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{ref}, Text: ref + " values its " + micros + " of 00507V109 at 0, which is no price"}
	}
	halt := func(session nytime.Date) Reason {
		return Reason{
			Code: "no_candle", IDs: []string{"VTI"}, Refs: []string{"P1"},
			Text: "P1 asked for VTI's session of " + string(session) + " and served no candle of it, as of a halt, and no other session's close stands for it",
		}
	}
	noClose := Reason{
		Code: "no_candle", IDs: []string{"VTI"}, Refs: []string{"P1"},
		Text: "P1 served a candle of VTI's session of 2026-05-07 without a close above 0, and no other session's close stands for it",
	}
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
			"2026-05-04": {gapA, zero("S1", "10")},
			"2026-05-05": {optionMark},
			"2026-05-06": {option},
			"2026-05-07": {option, option},
			"2026-05-08": {gapB},
			"2026-05-09": {gapB},
			"2026-05-10": {gapB},
			"2026-05-11": {option, bond},
			"2026-05-12": {unread},
		}),
		series(2, all),
		series(3, map[nytime.Date][]Reason{
			"2026-05-01": {zero("S1", "10")},
			"2026-05-02": {zero("S1", "10")},
			"2026-05-03": {zero("S1", "10")},
			"2026-05-04": {zero("S4", "12")},
			"2026-05-05": {halt("2026-05-05")},
			"2026-05-06": {halt("2026-05-06")},
			"2026-05-07": {noClose},
			"2026-05-08": {zero("S7", "12"), halt("2026-05-08")},
			"2026-05-09": {zero("S7", "12"), halt("2026-05-08")},
			"2026-05-10": {zero("S7", "12"), halt("2026-05-08")},
			"2026-05-12": {halt("2026-05-12")},
		}),
	}}
	run := func(from, to nytime.Date) [2]nytime.Date { return [2]nytime.Date{from, to} }
	notWhole := "export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then " +
		"schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > f.json, then schwabtx import f.json, " +
		"N enough days back that the file holds a row of the account from before those days: such a file covers only the days strictly " +
		"between its oldest row's day and its newest's"
	byMark := "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import"
	zeroFix := "none yet: open question U5, whether a holding that Schwab values at 0 is worth 0"
	want := []Issue{
		{
			AccountID: 1, Code: "unpriced", IDs: []string{"OPT"}, Refs: []string{"S2"},
			Runs: [][2]nytime.Date{run("2026-05-05", "2026-05-07"), run("2026-05-11", "2026-05-11")}, Days: 4, Recovers: 3,
			Text: optionMark.Text + "; " + option.Text, Fix: byMark,
		},
		{AccountID: 1, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-05-08", "2026-05-10")}, Days: 3, Recovers: 3, Text: gapB.Text, Fix: notWhole},
		{AccountID: 1, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-05-02", "2026-05-04")}, Days: 3, Recovers: 2, Text: gapA.Text, Fix: notWhole},
		{
			AccountID: 1, Code: "no_price_read", IDs: []string{"VTI"}, Runs: [][2]nytime.Date{run("2026-05-12", "2026-05-12")}, Days: 1, Recovers: 1,
			Text: unread.Text, Fix: "schwabtx prices -symbols VTI -from 2026-05-12",
		},
		{
			AccountID: 1, Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1"}, Runs: [][2]nytime.Date{run("2026-05-04", "2026-05-04")},
			Days: 1, Text: zero("S1", "10").Text, Fix: zeroFix,
		},
		{AccountID: 1, Code: "unpriced", IDs: []string{"BND"}, Runs: [][2]nytime.Date{run("2026-05-11", "2026-05-11")}, Days: 1, Text: bond.Text, Fix: byMark},
		{
			AccountID: 2, Code: "no_anchor", Refs: []string{"S2"}, Runs: [][2]nytime.Date{run("2026-05-01", "2026-05-12")}, Days: 12, Recovers: 12,
			Text: noAnchor.Text, Fix: "a snapshot with current balances: schwabtx snapshot, then schwabtx import",
		},
		{
			AccountID: 3, Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1", "S4", "S7"},
			Runs: [][2]nytime.Date{run("2026-05-01", "2026-05-04"), run("2026-05-08", "2026-05-10")}, Days: 7, Recovers: 4,
			Text: "S1, S4 and S7 value 00507V109 at 0, which is no price", Fix: zeroFix,
		},
		{
			AccountID: 3, Code: "no_candle", IDs: []string{"VTI"}, Refs: []string{"P1"},
			Runs: [][2]nytime.Date{run("2026-05-05", "2026-05-10"), run("2026-05-12", "2026-05-12")}, Days: 7, Recovers: 4,
			Text: "P1 asked for VTI's sessions of these days and served no candle of them with a close above 0, as of a halt, " +
				"and no other session's close stands for them",
			Fix: "schwabtx prices -symbols VTI -from 2026-05-05, which reads the sessions of its days again; none for a halt",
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
// History of its days. Days that no carrier covers, whether or not they
// have a first day, are filled by a History export of them, or by a
// transactions -json file that holds a row from before them, since such a
// file covers only the days strictly between its oldest row's day and its
// newest's; a file that reaches only the day before them covers their
// first day only when it holds a row of that earlier day.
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
		{
			Issue{Code: "not_whole", Text: "no carrier covers 2026-08-04 to 2026-11-05, so no path crosses it"},
			"export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then " +
				"schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > f.json, then schwabtx import f.json, " +
				"N enough days back that the file holds a row of the account from before those days: such a file covers only the days " +
				"strictly between its oldest row's day and its newest's",
		},
		{
			Issue{Code: "not_whole", Text: "no carrier covers the days to 2025-12-31, so no path crosses it"},
			"export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then " +
				"schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > f.json, then schwabtx import f.json, " +
				"N enough days back that the file holds a row of the account from before those days: such a file covers only the days " +
				"strictly between its oldest row's day and its newest's",
		},
		{Issue{Code: "before_history"}, "export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE"},
		{Issue{Code: "before_calendar"}, "none: no session's closes price a day before 2000-01-03, the NYSE calendar's first session"},
		{
			Issue{Code: "fund_unverified", IDs: []string{"SWPPX"}},
			"none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		},
		{Issue{Code: "future", IDs: []string{"/ESZ26"}}, "none: the series does not value a future, or an option on one"},
		{
			Issue{Code: "no_candle", IDs: []string{"AAPL"}, Runs: [][2]nytime.Date{{"2026-05-08", "2026-05-10"}}},
			"schwabtx prices -symbols AAPL -from 2026-05-08, which reads the sessions of its days again; none for a halt",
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
