package valuation

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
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
// both reasons', while an option and a bond unpriced are two. An issue's
// text does not grow with its days: of the marks whose sign is not the
// quantity's at ten anchors, S11 to S20, it says the cause once, naming
// how many anchors and the first and the last, beside the text of the
// option's days between its anchors' days. The cause of a run of days that
// no carrier covers is the run that its text names, so that two runs are
// two issues, each with the fix of its days. One cause on days apart is
// one issue of two runs. A run is of calendar days, and holds a weekend
// and the days around it. A cause that a day gives twice counts once. An
// issue counts the days that give its cause alone; a day of two causes
// counts for neither. The issues are by account, as the series holds
// them, then by the days of their cause alone, most first, then by the
// days, then by their first day; a day that is not missing is in none.
func TestIssues(t *testing.T) {
	t.Parallel()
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
	// signs are, on each day to 2026-05-10, the mark of OPT whose sign is
	// not the quantity's of an anchor of that day, S11 to S20, and then the
	// option unpriced between its anchors' days.
	signs := map[nytime.Date][]Reason{"2026-05-11": {option}, "2026-05-12": {option}}
	for k, c := range days[:10] {
		ref := fmt.Sprintf("S%d", 11+k)
		signs[c.day] = []Reason{{
			Code: "unpriced", IDs: []string{"OPT"}, Refs: []string{ref},
			Text: ref + " values its -2 of OPT at " + formatCents(int64(310+k)) + ", whose sign is not the quantity's, which is no price",
		}}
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
		series(4, signs),
	}}
	run := func(from, to nytime.Date) [2]nytime.Date { return [2]nytime.Date{from, to} }
	byMark := "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import"
	want := []Issue{
		{
			AccountID: 1, Code: "unpriced", IDs: []string{"OPT"}, Refs: []string{"S2"},
			Runs: [][2]nytime.Date{run("2026-05-05", "2026-05-07"), run("2026-05-11", "2026-05-11")}, Days: 4, Recovers: 3,
			Text: optionMark.Text + "; " + option.Text, Fix: byMark,
		},
		{
			AccountID: 1, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-05-08", "2026-05-10")}, Days: 3, Recovers: 3, Text: gapB.Text,
			Fix: notWholeFix("2026-05-09"),
		},
		{
			AccountID: 1, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-05-02", "2026-05-04")}, Days: 3, Recovers: 2, Text: gapA.Text,
			Fix: notWholeFix("2026-05-03"),
		},
		{
			AccountID: 1, Code: "no_price_read", IDs: []string{"VTI"}, Runs: [][2]nytime.Date{run("2026-05-12", "2026-05-12")}, Days: 1, Recovers: 1,
			Text: unread.Text, Fix: "schwabtx prices -symbols VTI -from 2026-05-12",
		},
		{
			AccountID: 1, Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1"}, Runs: [][2]nytime.Date{run("2026-05-04", "2026-05-04")},
			Days: 1, Text: zero("S1", "10").Text, Fix: zeroFix("2026-05-04"),
		},
		{AccountID: 1, Code: "unpriced", IDs: []string{"BND"}, Runs: [][2]nytime.Date{run("2026-05-11", "2026-05-11")}, Days: 1, Text: bond.Text, Fix: byMark},
		{
			AccountID: 2, Code: "no_anchor", Refs: []string{"S2"}, Runs: [][2]nytime.Date{run("2026-05-01", "2026-05-12")}, Days: 12, Recovers: 12,
			Text: noAnchor.Text, Fix: "a snapshot with current balances: schwabtx snapshot, then schwabtx import",
		},
		{
			AccountID: 3, Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1", "S4", "S7"},
			Runs: [][2]nytime.Date{run("2026-05-01", "2026-05-04"), run("2026-05-08", "2026-05-10")}, Days: 7, Recovers: 4,
			Text: "S1, S4 and S7 value 00507V109 at 0, which is no price", Fix: zeroFix("2026-05-01"),
		},
		{
			AccountID: 3, Code: "no_candle", IDs: []string{"VTI"}, Refs: []string{"P1"},
			Runs: [][2]nytime.Date{run("2026-05-05", "2026-05-10"), run("2026-05-12", "2026-05-12")}, Days: 7, Recovers: 4,
			Text: "P1 asked for VTI's sessions of these days and served no candle of them with a close above 0, as of a halt, " +
				"and no other session's close stands for them",
			Fix: "schwabtx prices -symbols VTI -from 2026-05-05, which reads the sessions of its days again; none for a halt",
		},
		{
			AccountID: 4, Code: "unpriced", IDs: []string{"OPT"}, Refs: []string{"S11", "S12", "S13", "S14", "S15", "S16", "S17", "S18", "S19", "S20"},
			Runs: [][2]nytime.Date{run("2026-05-01", "2026-05-12")}, Days: 12, Recovers: 12,
			Text: "10 anchors from S11 to S20 value OPT at a figure whose sign is not the quantity's, which is no price; " + option.Text, Fix: byMark,
		},
	}
	if got, _, err := issuesOf(s, Options{}); err != nil || !reflect.DeepEqual(got, want) {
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

// An issue's text says its cause in words that do not grow with its days,
// as the engine's reasons give them: ten snapshots, S1 to S10, taken after
// each session of two weeks, each valuing the short put OPT at a positive
// figure, whose sign is not the quantity's, and 00507V109 at 0, leave every
// day of the two weeks missing for both, and give two issues, each of the
// ten anchors, whose texts name how many anchors and the first and the
// last, not each anchor's sentence.
func TestIssuesOfDailySnapshots(t *testing.T) {
	t.Parallel()
	instruments := map[string]history.ValInstrument{
		"OPT":       {ID: "OPT", Kind: "option", Symbol: "XYZ   260619P00045000", Multiplier: 100},
		"00507V109": {ID: "00507V109", Kind: "cusip", Symbol: "00507V109"},
	}
	sessions, err := nyse.Between("2026-05-04", "2026-05-15")
	if err != nil {
		t.Fatal(err)
	}
	var snapshots []history.ValSnapshot
	var refs []string
	for k, s := range sessions {
		ref := fmt.Sprintf("S%d", k+1)
		refs = append(refs, ref)
		snapshots = append(snapshots, snapshotOf(t, ref, 1, nyAt(t, s.Date, 16, 5), 100000, held{"OPT", -2_000_000, -1.55}, held{"00507V109", 5_000_000, 0}))
	}
	s := valued(t, pricedInput(nil, instruments, nil, snapshots...), "2026-05-04", "2026-05-17", nyAt(t, "2026-05-18", 12, 0), nil)
	sameDays(t, "ten daily snapshots", s, map[string]string{
		"2026-05-04": "missing at S1 zero_mark unpriced", "2026-05-05": "missing at S2 zero_mark unpriced",
		"2026-05-06": "missing at S3 zero_mark unpriced", "2026-05-07": "missing at S4 zero_mark unpriced",
		"2026-05-08..2026-05-10": "missing at S5 zero_mark unpriced", "2026-05-11": "missing at S6 zero_mark unpriced",
		"2026-05-12": "missing at S7 zero_mark unpriced", "2026-05-13": "missing at S8 zero_mark unpriced",
		"2026-05-14": "missing at S9 zero_mark unpriced", "2026-05-15..2026-05-17": "missing at S10 zero_mark unpriced",
	})
	runs := [][2]nytime.Date{{"2026-05-04", "2026-05-17"}}
	want := []Issue{
		{
			AccountID: 1, Code: "unpriced", IDs: []string{"OPT"}, Refs: refs, Runs: runs, Days: 14,
			Text: "10 anchors from S1 to S10 value OPT at a figure whose sign is not the quantity's, which is no price",
			Fix:  "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		},
		{
			AccountID: 1, Code: "zero_mark", IDs: []string{"00507V109"}, Refs: refs, Runs: runs, Days: 14,
			Text: "10 anchors from S1 to S10 value 00507V109 at 0, which is no price",
			Fix:  zeroFix("2026-05-04"),
		},
	}
	if !reflect.DeepEqual(s.Issues, want) {
		t.Errorf("the issues of ten daily snapshots are")
		for _, is := range s.Issues {
			t.Errorf("  %+v", is)
		}
		t.Errorf("want")
		for _, is := range want {
			t.Errorf("  %+v", is)
		}
	}
}

// The reason no_anchor of an account is worked out once, and each of its
// days holds it (noAnchor): of an account of 200 snapshots, each refused
// for want of a liquidation value, each of its 300 days is missing for one
// reason that names the 200, by refs that every day shares and past whose
// end no append writes, so that what its days cost grows with the days and
// the snapshots, and not with their product.
func TestNoAnchorOnce(t *testing.T) {
	t.Parallel()
	sessions, err := nyse.Between("2025-06-02", "2026-06-30")
	if err != nil {
		t.Fatal(err)
	}
	var snapshots []history.ValSnapshot
	var refs, parts []string
	for k, s := range sessions[:200] {
		ref := fmt.Sprintf("S%d", k+1)
		v := snapshotOf(t, ref, 1, nyAt(t, s.Date, 16, 5), 100000)
		v.LiquidationCents = nil
		snapshots = append(snapshots, v)
		refs, parts = append(refs, ref), append(parts, ref+" (no_liquidation_value)")
	}
	s, err := Compute(inputOf(nil, nil, snapshots...), Options{From: "2025-06-01", To: "2026-03-27", Now: nyAt(t, "2026-07-01", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	want := Reason{Code: "no_anchor", Refs: refs, Text: "none of the account's snapshots anchors it: " + strings.Join(parts, ", ")}
	days := s.Accounts[0].Days
	if len(days) != 300 {
		t.Fatalf("the series holds %d days, want 300", len(days))
	}
	for _, d := range days {
		if d.Mark != Missing || len(d.Reasons) != 1 || !reflect.DeepEqual(d.Reasons[0], want) {
			t.Fatalf("%s is %s for %+v, want missing for %+v", d.Day, d.Mark, d.Reasons, want)
		}
		if r := d.Reasons[0].Refs; &r[0] != &days[0].Reasons[0].Refs[0] || cap(r) != len(r) {
			t.Fatalf("%s's reason no_anchor holds refs of its own, or room past them to append to", d.Day)
		}
	}
}

// An issue adds each ref that its days' reasons name once, by a set of the
// refs that it holds, so that what issuesOf costs grows with the refs that
// the reasons name, and not with that times the refs of the issue: of an
// account missing no_anchor on each of 200 days, by a reason that names
// each of its 1,024 snapshots, issuesOf looks at each ref of each day once,
// 204,800 in all, where a scan of the issue's refs for each would look at
// about 200 million. It counts the refs that it looks at, as windows counts
// the rows that it visits, which holds on any machine, at any speed.
func TestIssuesOfManyRefs(t *testing.T) {
	t.Parallel()
	const days, snapshots = 200, 1024
	refs := make([]string, snapshots)
	for k := range refs {
		refs[k] = fmt.Sprintf("S%d", k+1)
	}
	r := Reason{Code: "no_anchor", Refs: refs, Text: "none of the account's snapshots anchors it"}
	as := AccountSeries{AccountID: 1}
	for k := range days {
		as.Days = append(as.Days, Day{Day: mustAddDays("2026-01-01", k), Mark: Missing, Reasons: []Reason{r}})
	}
	want := Issue{
		AccountID: 1, Code: "no_anchor", Refs: refs, Runs: [][2]nytime.Date{{"2026-01-01", mustAddDays("2026-01-01", days-1)}},
		Days: days, Recovers: days, Text: r.Text, Fix: "a snapshot with current balances: schwabtx snapshot, then schwabtx import",
	}
	got, looks, err := issuesOf(&Series{Accounts: []AccountSeries{as}}, Options{})
	if err != nil || !reflect.DeepEqual(got, []Issue{want}) {
		t.Fatalf("the issues of %d snapshots are %+v (%v), want %+v", snapshots, got, err, want)
	}
	if most := days * snapshots; looks > most {
		t.Errorf("the issues of %d days of %d snapshots look at %d refs, more than %d, once each ref of each day", days, snapshots, looks, most)
	}
}

// Each code's issue names its fix (§9 of the design): the command, with the
// instrument, row or first day that it needs; or "none:" and why nothing
// can; or "none yet:" and the rule to come, or the open question of
// docs/ROADMAP.md, named "open question" and its label, that would. So
// each fix names a command of schwabtx or starts "none:" or "none yet:",
// which a case of each code that fix tells apart shows. Of the basis of a
// price, a read of the prices after the split's fifth session settles
// split_not_in_prices, but for a change of the closes about the split other
// than the split of them that shows it, which no later read can settle,
// and nothing yet does; an imported History export the row that
// split_without_row and a failing check may lack, and an edit that keeps
// two companies' keys apart a reused ticker. A mark of 0 is settled by
// your decision that the instrument was worth nothing from a day on or
// before the issue's first, and one that a mark or a trade contradicts by
// a later day, or by none. A share event is no share
// event once you book its row a transfer, and its basis is else settled by
// nothing yet; and a spin-off's parent, whatever it is, by nothing yet but
// the answer to open question S6. A doubt is settled by
// the edit that counts its row as it should, with schwabtx status -review
// -all, which lists the flags for information too, where its flag may be
// one, as tda_history and not_in_files are; by -same when the two symbols
// of a row are one security's; and, of what the store cannot know, the
// sign of an option's end or when a row was posted, by an export that
// holds the opening row, or by nothing; a check of a path's holdings by
// the export of the row that the store lacks, or by nothing yet, for what
// a probe must settle. A stretch that does not agree is settled by the
// commands of its candidates that explain it, or of every candidate when
// none does, or, with none, by an import of the History of its days; and,
// of a stretch from the account's start, A2:start, by withdrawing your
// start too, when the account held something before it. Days
// that no carrier covers are filled by a History export of them, or by a
// transactions -json file that holds a row from before the first of them
// that a path to the missing days crosses, since such a file covers only
// the days strictly between its oldest row's day and its newest's. That is
// the later of their first day, when they have one, and the first day that
// such a path crosses: the market date of the latest admitted anchor on or
// before the issue's first day, as S1's 2026-07-31, of a path forward into
// 2026-08-04 to 2026-11-05, and S0's 2025-11-03, of a path forward into the
// days to 2025-12-31, which have no first day; or, when no admitted
// anchor's market date is on or before it, the day after it, which the path
// back crosses first, as of account 2, whose S4, of a market date before
// it, is refused. The days before an account's history are filled too,
// when it held nothing before a day, by your decision that it started
// then, the -start of the account's own ref; a contradicted start by a
// start no later than what contradicts it, or by none; and an end that
// does not stand by the issues beside it, an end on the day the account
// emptied, or none.
func TestIssueFixes(t *testing.T) {
	t.Parallel()
	anchor := func(ref string, market nytime.Date, admitted bool) Anchor {
		return Anchor{Snapshot: ref, MarketDate: market, Admitted: admitted}
	}
	s := &Series{Accounts: []AccountSeries{
		{AccountID: 1, Anchors: []Anchor{anchor("S0", "2025-11-03", true), anchor("S1", "2026-07-31", true), anchor("S2", "2026-11-06", true)}},
		{AccountID: 2, Anchors: []Anchor{anchor("S4", "2026-05-01", false), anchor("S5", "2026-05-08", true)}},
	}, Stretches: []Stretch{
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
		{AccountID: 2, From: "A2:start", To: "S5", Candidates: []Candidate{
			{Ref: "T9", Why: "pending", Settle: "schwabtx edit T9 -count no, if Schwab did not book it"},
		}},
	}}
	var tried []string
	for _, c := range []struct {
		issue Issue
		fix   string
	}{
		{Issue{Code: "no_anchor", Refs: []string{"S3"}}, "a snapshot with current balances: schwabtx snapshot, then schwabtx import"},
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
		{
			Issue{AccountID: 2, Code: "disagrees", Refs: []string{"A2:start", "S5"}},
			"schwabtx edit T9 -count no, if Schwab did not book it; or schwabtx edit A2 -start auto, which withdraws your decision, " +
				"when the account held something before the day it names",
		},
		{
			Issue{Code: "unknown_row", Refs: []string{"T7"}},
			"schwabtx edit T7 -count no, if it moved nothing; else none yet: open question U10, " +
				"whether the series rounds an amount or a quantity that the store could not read",
		},
		{
			Issue{
				Code: "not_whole", Runs: [][2]nytime.Date{{"2026-08-04", "2026-11-05"}},
				Text: "no carrier covers 2026-08-04 to 2026-11-05, so no path crosses it",
			},
			notWholeFix("2026-07-31"),
		},
		{
			Issue{
				Code: "not_whole", Runs: [][2]nytime.Date{{"2025-11-04", "2025-12-31"}},
				Text: "no carrier covers the days to 2025-12-31, so no path crosses it",
			},
			notWholeFix("2025-11-03"),
		},
		{
			Issue{
				AccountID: 2, Code: "not_whole", Runs: [][2]nytime.Date{{"2026-05-01", "2026-05-03"}},
				Text: "no carrier covers 2026-05-04 to 2026-05-06, so no path crosses it",
			},
			notWholeFix("2026-05-02"),
		},
		{
			Issue{AccountID: 2, Code: "before_history"},
			"export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; " +
				"or, when the account held nothing before a day, as before it was opened, schwabtx edit A2 -start DATE, DATE that day, " +
				"which values every day before it at 0",
		},
		{
			Issue{Code: "start_contradicted", Refs: []string{"T1", "S2"}},
			"schwabtx edit A1 -start DATE, DATE no later than the first day that the rows and snapshots of the issue's text show the account " +
				"holding something; or schwabtx edit A1 -start auto, which withdraws your decision",
		},
		{
			Issue{AccountID: 2, Code: "end_not_empty", IDs: []string{"XYZ"}},
			"the issues beside it, so that the day the account ended is exact or rebuilt and holds nothing at its end; or schwabtx edit A2 -end DATE, " +
				"DATE the day the account emptied, from which every day is worth 0; or schwabtx edit A2 -end auto, which withdraws your decision",
		},
		{Issue{Code: "before_calendar"}, "none: no session's closes price a day before 2000-01-03, the NYSE calendar's first session"},
		{
			Issue{Code: "fund_unverified", IDs: []string{"SWPPX"}},
			"none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		},
		{
			Issue{Code: "unpriced", IDs: []string{"912797LB1"}},
			"none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		},
		{Issue{Code: "future", IDs: []string{"/ESZ26"}}, "none: the series does not value a future, or an option on one"},
		{
			Issue{Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1", "S7"}, Runs: [][2]nytime.Date{{"2026-11-06", "2026-11-08"}, {"2026-11-10", "2026-11-10"}}},
			zeroFix("2026-11-06"),
		},
		{
			Issue{Code: "worthless_contradicted", IDs: []string{"00507V109"}, Refs: []string{"S9", "T3"}},
			"schwabtx edit K:… -worthless DATE, of each key of 00507V109 whose decision the issue's text names, DATE after the last day on which " +
				"the snapshots and rows that it names value or move it at other than 0; or schwabtx edit K:… -worthless auto, of each of them, " +
				"which withdraws your decision",
		},
		{
			Issue{Code: "no_price_read", IDs: []string{"AAPL"}, Runs: [][2]nytime.Date{{"2026-05-08", "2026-05-10"}}},
			"schwabtx prices -symbols AAPL -from 2026-05-08",
		},
		{
			Issue{Code: "no_candle", IDs: []string{"AAPL"}, Runs: [][2]nytime.Date{{"2026-05-08", "2026-05-10"}}},
			"schwabtx prices -symbols AAPL -from 2026-05-08, which reads the sessions of its days again; none for a halt",
		},
		{
			Issue{Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"T1"}},
			"schwabtx edit T1 -category transfer_in, or -category transfer_out, when the row is a transfer of shares; else none yet: a decision " +
				"of the event's basis, which a later version of the series' rules adds, or open question S6, whether Schwab adjusts its daily closes " +
				"for a stock dividend",
		},
		{
			Issue{Code: "spin_off_parent", IDs: []string{"GE"}, Refs: []string{"C1.1"}},
			"none yet: open question S6, whether Schwab adjusts the daily closes of a spin-off's parent, as GE may be, for the spin-off, " +
				"which MMM's daily bars around its spin-off of 2024-04-01 would show",
		},
		{
			Issue{Code: "spin_off_window", IDs: []string{"SOLV"}, Refs: []string{"C1.1"}},
			"none yet: the spin-off's ex-date, which no row of the store gives (open question S6)",
		},
		{
			Issue{Code: "quantity_basis_unknown", IDs: []string{"VTI"}, Refs: []string{"C1.2"}},
			"none yet: a decision of the quantity of C1.2, which a later version of the series' rules adds; " +
				"schwabtx status -review names the export that gives it another",
		},
		{
			Issue{Code: "id_conflict", IDs: []string{"XYZ"}},
			"schwabtx edit K:… -same K:…, of two keys of XYZ that are one security; if they are two, none yet: the series joins securities by their ids " +
				"(open question U3)",
		},
		{
			Issue{Code: "waiting_row", Refs: []string{"C1.3"}},
			"schwabtx edit C1.3 -link T… with the API row that is it, or -link none to count it from the file; schwabtx status -review lists it",
		},
		{
			Issue{Code: "linked_api_uncounted", Refs: []string{"C1.4"}},
			"schwabtx edit C1.4 -link none, which counts it from the file; or schwabtx edit T… -count yes, of the API row that it is linked to, if that stands",
		},
		{Issue{Code: "doubtful_row", Refs: []string{"C1.5"}}, "schwabtx status -review -all, then the edit of C1.5 that the issue's text names"},
		{
			Issue{Code: "pending_row", Refs: []string{"T6"}},
			"schwabtx edit T6 -count no, if Schwab did not book it; else a stretch over it whose snapshots agree, as, when it is posted after " +
				"the account's last snapshot, one to a snapshot taken after it: schwabtx snapshot, then schwabtx import",
		},
		{
			Issue{Code: "sweep_unpaired", Refs: []string{"T7"}},
			"schwabtx edit T7 -pair REF2, REF2 its opposite; else none yet: open question S7, where a swept balance sits in a snapshot",
		},
		{
			Issue{Code: "money_market_cash", Refs: []string{"T8"}},
			"none yet: open question S8, whether a MONEY_MARKET row moves a money market fund's shares",
		},
		{
			Issue{Code: "option_end_sign", IDs: []string{"XYZ260619P00045000"}, Refs: []string{"C1.6"}},
			"export the account's History of the days of the option's opening trade on schwab.com, of every type and no symbol, then " +
				"schwabtx import -all-types FILE, whose opening row settles its sign; else none yet: open question S3, the sign that History writes " +
				"of an option's end",
		},
		{
			Issue{Code: "tda_trade", Refs: []string{"C1.7"}},
			"schwabtx status -review -all, which lists C1.7; none yet for the shares that it traded, which no row of the store moves " +
				"(open question S12)",
		},
		{
			Issue{Code: "symbol_unsure", Refs: []string{"C1.8"}},
			"schwabtx edit K:… -same K:…, if one security changed its ticker; else schwabtx edit K:… -differ K:…, as schwabtx status -review names the keys",
		},
		{
			Issue{Code: "posting_assumed", Refs: []string{"S2", "C1.9"}},
			"none: the store does not know when C1.9 was posted, and only a stretch from S2 whose snapshots agree, to a snapshot whose own rows " +
				"are placed with certainty, shows it",
		},
		{
			Issue{Code: "negative_holding", IDs: []string{"XYZ"}},
			"export the account's History on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE, for a row that the store " +
				"lacks; schwabtx edit K:… -same K:…, for a key of the same security that a row moves; or, of the event that the issue's text names, " +
				"none yet: an option's end, or a change of identity, which a later version of the series' rules chains",
		},
		{
			Issue{Code: "option_without_end", IDs: []string{"XYZ260619P00045000"}},
			"export the account's History of the days of the option's end on schwab.com, of every type and no symbol, then schwabtx import " +
				"-all-types FILE, which holds its Expired, Assigned or Exercised row; else none yet: open question S10, whether every option's end " +
				"has a row",
		},
		{
			Issue{Code: "assignment_unaligned", IDs: []string{"XYZ220218P00045000", "XYZ"}, Refs: []string{"C2.10", "C2.11"}},
			"none yet: aligning an assignment's or an exercise's trade with its option's end waits for a later version of the series' rules " +
				"(open question S4)",
		},
		{Issue{Code: "sweep_split", Refs: []string{"T9", "T10"}}, "none yet: open question S7, where a swept balance sits in a snapshot"},
		{
			Issue{Code: "split_ratio_unknown", IDs: []string{"VTI"}, Refs: []string{"C1.1"}},
			"none yet: a decision of the split's ratio, which a later version of the series' rules adds; " +
				"or, when the rows around the credit lack one, export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE",
		},
		{
			Issue{Code: "split_not_in_prices", IDs: []string{"VTI"}, Refs: []string{"C1.1", "P1"}},
			"schwabtx prices -symbols VTI, run after the fifth session after the split's credit has closed, when the issue's text names it; " +
				"none yet when it says that no later read of its prices can show whether the basis read holds the credit's split: " +
				"a decision of the split, which a later version of the series' rules adds",
		},
		{
			Issue{Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"P1", "P2"}},
			"export the account's History of the days around the split on schwab.com, of every type and no symbol, then " +
				"schwabtx import -all-types FILE, which holds the row that credits the account's shares; none yet when the account held none of it " +
				"across the split, as when it sold it before, or when the store could not read the day of the row that tells of the split, " +
				"as the issue's text says",
		},
		{
			Issue{Code: "adjustment_unknown", IDs: []string{"VTI"}, Refs: []string{"P1", "P2"}},
			"none yet: open question Q8, whether Schwab adjusts its daily closes for anything but a split; a split's ratio strictly between " +
				"0.8 and 1.25 is taken for a split once a row of the store credits it, as an imported History export's Stock Split row does",
		},
		{
			Issue{Code: "basis_mismatch", IDs: []string{"VTI"}, Refs: []string{"T1", "P1"}},
			"export the account's History on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE, for a split " +
				"that the store holds no row of; or schwabtx edit K:… -differ K:…, for a ticker that two companies used",
		},
		{
			Issue{Code: "price_check_failed", IDs: []string{"VTI"}, Refs: []string{"S1", "P1"}},
			"export the account's History on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE, for a split " +
				"that the store holds no row of; or schwabtx edit K:… -differ K:…, for a ticker that two companies used",
		},
	} {
		if c.issue.AccountID == 0 {
			c.issue.AccountID = 1
		}
		got := s.fix(&c.issue)
		if got != c.fix {
			t.Errorf("%s %v %v: the fix is\n%q, want\n%q", c.issue.Code, c.issue.IDs, c.issue.Refs, got, c.fix)
		}
		if !strings.HasPrefix(got, "none:") && !strings.HasPrefix(got, "none yet:") && !schwabtxCommand.MatchString(got) {
			t.Errorf("%s: the fix %q names no command of schwabtx, and does not start none: or none yet:", c.issue.Code, got)
		}
		tried = append(tried, c.issue.Code)
	}
	for _, code := range switchCodes(t, "issues.go", "fix") {
		if !slices.Contains(tried, code) {
			t.Errorf("no case tries the fix of %s", code)
		}
	}
}

// schwabtxCommand matches a command of schwabtx in a text.
var schwabtxCommand = regexp.MustCompile(`\bschwabtx [a-z]+\b`)

// zeroFix returns the fix of zero_mark of 00507V109 whose first day is
// first.
func zeroFix(first nytime.Date) string {
	return "schwabtx edit K:… -worthless DATE, of a key of 00507V109, when it was worth nothing from DATE, as a delisted security that Schwab " +
		"values at 0 may be: DATE on or before " + string(first) + ", the issue's first day; else none: the store holds no other price of it on those days"
}

// notWholeFix returns the fix of not_whole whose paths cross from the day
// from.
func notWholeFix(from nytime.Date) string {
	return "export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then " +
		"schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, " +
		"N enough days back that the file holds a row of the account from before " + string(from) + ", the first day that a path to the " +
		"missing days crosses, or from before the first of the days that no carrier covers when that is later: such a file covers only " +
		"the days strictly between its oldest row's day and its newest's"
}
