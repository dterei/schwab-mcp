package valuation

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// stretchOf returns the one stretch of account 1 of rows, uncounted and
// snapshots, the API covering the days of cov.
func stretchOf(t *testing.T, cov []dayRun, rows, uncounted []history.ValRow, snapshots ...history.ValSnapshot) Stretch {
	t.Helper()
	ss := accounts(t, covering(inputOf(rows, uncounted, snapshots...), "api", cov...))[1].stretches
	if len(ss) != 1 {
		t.Fatalf("%d stretches, want 1: %+v", len(ss), ss)
	}
	return ss[0]
}

// A stretch between two consecutive admitted anchors is what the rows do
// not explain of the difference between them: it agrees when that is 0,
// within what History's four places and the rounding of market values
// allow; when it does not, the rows that may explain it are listed; and it
// is crossable when every day of it is covered, no counted row of unknown
// amount or quantity was posted between its anchors, and its account has no
// counted row of unknown day.
func TestStretch(t *testing.T) {
	t.Parallel()
	t.Run("RM's example 2", testStretchRM2)
	t.Run("History's places", testStretchHistoryPlaces)
	t.Run("cash rounding", testStretchCashRounding)
	t.Run("crossable", testStretchCrossable)
	t.Run("a row posted near an anchor", testStretchNearAnchor)
	t.Run("refused and twin anchors", testStretchRefusedAndTwins)
}

// RM's example 2 (the method's research, §5.5): S1, fetched at 20:30 New
// York on 2026-05-01, holds 7,548.21 and 110 VTI, and S2, a week later,
// 7,797.81 and 114 VTI. Between them a deposit of 1,000.00 and a buy of 4
// VTI for 1,000.40 count, so 250.00 is what the rows do not explain, and
// the held-out MoneyLink Deposit of 250.00 between them explains it, with
// the command that counts it; a gone row of 99.00 does not. Two held-out
// deposits of 100.00 and 150.00 explain it together. Every day is covered,
// so the stretch is crossable, and it does not agree.
//
// A candidate explains Δ taken one way only, otherwise than the stretch
// takes it. Counting a held-out deposit takes it out of Δ, so one of
// 250.00 does not explain S2 holding 250.00 less than the rows give, and
// of two held-out deposits of 500.00 and 250.00 against 250.00 only the
// second does. Not counting a counted deposit puts it back: a
// near_duplicate deposit of 250.00, posted between the fetches though
// dated before S1, is a candidate, and explains S2 holding 250.00 less,
// but not 250.00 more, than the rows give. A sweep of 250.00 in, flagged
// unpaired_sweep, is taken as not counted too, and explains S2 holding
// 250.00 less, though its command pairs it, which leaves it counted.
func testStretchRM2(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := []dayRun{{"2026-05-01", "2026-05-08"}}
	s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 754821, held{"VTI", 110_000_000, 250})
	s2 := snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 779781, held{"VTI", 114_000_000, 250})
	rows := []history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), 100000),
		apiRow("T2", "2026-05-05", at("2026-05-05", 11, 0), -100040, vtiMove(4_000_000)),
	}
	heldOut := func(ref string, cents int64) history.ValRow {
		x := fileRow(ref, "2026-05-06", "2026-05-06", cents)
		x.Kind, x.CountedWhy, x.Flags = "MoneyLink Deposit", "held_out", []string{"held_out"}
		return x
	}
	gone := apiRow("T3", "2026-05-07", at("2026-05-07", 10, 0), 9900)
	gone.CountedWhy, gone.Flags = "gone", []string{"gone"}
	s := stretchOf(t, week, rows, []history.ValRow{heldOut("C1.1", 25000), gone}, s1, s2)
	want := Stretch{
		AccountID: 1, From: "S1", To: "S2", Crossable: true, CashCents: 25000,
		Candidates: []Candidate{
			{Ref: "C1.1", Why: "held_out", Settle: "schwabtx edit C1.1 -link none, if no API row is it", Explains: true},
			{Ref: "T3", Why: "gone", Settle: "schwabtx edit T3 -count yes, if it stands"},
		},
	}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("RM's example 2:\n%+v\nwant\n%+v", s, want)
	}
	s = stretchOf(t, week, rows, []history.ValRow{heldOut("C1.1", 10000), heldOut("C1.2", 15000)}, s1, s2)
	if len(s.Candidates) != 2 || !s.Candidates[0].Explains || !s.Candidates[1].Explains {
		t.Errorf("two held-out deposits of 100.00 and 150.00: %+v, want both to explain it", s.Candidates)
	}

	// withCash returns S2 holding cents; explains returns the Explains of
	// each candidate of s, by its ref and why.
	withCash := func(cents int64) history.ValSnapshot {
		return snapshotOf(t, "S2", 1, s2.FetchedAt, cents, held{"VTI", 114_000_000, 250})
	}
	explains := func(s Stretch) map[string]bool {
		out := map[string]bool{}
		for _, c := range s.Candidates {
			out[c.Ref+" "+c.Why] = c.Explains
		}
		return out
	}
	duplicate := apiRow("T9", "2026-04-28", at("2026-05-04", 7, 10), 25000)
	duplicate.Kind, duplicate.Flags = "ACH_RECEIPT", []string{"near_duplicate"}
	sweep := apiRow("T8", "2026-05-06", at("2026-05-06", 10, 0), 25000)
	sweep.Kind, sweep.Flags = "JOURNAL", []string{"unpaired_sweep"}
	for _, c := range []struct {
		what      string
		rows      []history.ValRow
		uncounted []history.ValRow
		cash      int64
		delta     int64
		want      map[string]bool
	}{
		{
			"a held-out deposit of 250.00, and S2 250.00 short", rows,
			[]history.ValRow{heldOut("C1.1", 25000)},
			729781, -25000,
			map[string]bool{"C1.1 held_out": false},
		},
		{
			"held-out deposits of 500.00 and 250.00, and S2 250.00 over", rows,
			[]history.ValRow{heldOut("C1.2", 50000), heldOut("C1.3", 25000)},
			779781, 25000,
			map[string]bool{"C1.2 held_out": false, "C1.3 held_out": true},
		},
		{
			"a near_duplicate deposit of 250.00, and S2 250.00 over", append(slices.Clone(rows), duplicate), nil, 804781, 25000,
			map[string]bool{"T9 near_duplicate": false},
		},
		{
			"a near_duplicate deposit of 250.00, and S2 250.00 short", append(slices.Clone(rows), duplicate), nil, 754781, -25000,
			map[string]bool{"T9 near_duplicate": true},
		},
		{
			"an unpaired_sweep of 250.00 in, and S2 250.00 short", append(slices.Clone(rows), sweep), nil, 754781, -25000,
			map[string]bool{"T8 unpaired_sweep": true},
		},
	} {
		s := stretchOf(t, week, c.rows, c.uncounted, s1, withCash(c.cash))
		if s.Agrees || s.CashCents != c.delta || len(s.Micros) > 0 || !reflect.DeepEqual(explains(s), c.want) {
			t.Errorf("%s: %+v, want Δ %d and the candidates' Explains %v", c.what, s, c.delta, c.want)
		}
	}
	s = stretchOf(t, week, append(slices.Clone(rows), sweep), nil, s1, withCash(754781))
	if want := "schwabtx edit T8 -pair REF2, REF2 its opposite"; len(s.Candidates) != 1 || s.Candidates[0].Settle != want {
		t.Errorf("an unpaired_sweep of 250.00 in, and S2 250.00 short: %+v, want T8 settled by %q", s.Candidates, want)
	}
}

// What the rows do not explain of a stretch may be 50 millionths of an
// instrument for each History row of it posted between the anchors, since
// History writes four places, and none for an API row: a History buy of
// 1.2346 VTI, against 1.234650 or 1.234550 held, agrees, its difference
// kept; against 1.234651 or 1.234549 it does not, unless two History rows
// bought it; an API row of 1.2346, against 1.234601, does not. A History
// row "as of" a day before S1's and posted between the anchors is posted
// inside the stretch, and earns its 50 millionths, as does a History row
// written 0.0000, which may be up to 50 millionths: against 50 more held
// it agrees, and against 51 it does not. Held out, a row written 0.0000
// explains a stretch 40 millionths over, were it counted.
func testStretchHistoryPlaces(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := []dayRun{{"2026-05-01", "2026-05-08"}}
	s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000, held{"VTI", 110_000_000, 250})
	buy := func(rows ...history.ValRow) []history.ValRow { return rows }
	for _, c := range []struct {
		what   string
		rows   []history.ValRow
		holds  int64
		agrees bool
	}{
		{"one History row, 50 under", buy(fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(1_234_600))), 111_234_650, true},
		{"one History row, 51 under", buy(fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(1_234_600))), 111_234_651, false},
		{"one History row, 51 over", buy(fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(1_234_600))), 111_234_549, false},
		{"one History row, 50 over", buy(fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(1_234_600))), 111_234_550, true},
		{"two History rows, 51 under", buy(
			fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(617_300)),
			fileRow("C1.2", "2026-05-06", "2026-05-06", 0, vtiMove(617_300))), 111_234_651, true},
		{"an API row, 1 under", buy(apiRow("T1", "2026-05-05", at("2026-05-05", 11, 0), 0, vtiMove(1_234_600))), 111_234_601, false},
		{
			"a History row as of a day before S1's, posted between, 50 under",
			buy(fileRow("C1.1", "2026-04-30", "2026-05-05", 0, vtiMove(1_234_600))), 111_234_650, true,
		},
		{"a History row written 0.0000, 50 under", buy(fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(0))), 110_000_050, true},
		{"a History row written 0.0000, 51 under", buy(fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(0))), 110_000_051, false},
	} {
		s2 := snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 100000, held{"VTI", c.holds, 250})
		s := stretchOf(t, week, c.rows, nil, s1, s2)
		var bought int64
		for _, x := range c.rows {
			bought += *x.Moves[0].Micros
		}
		if diff := c.holds - 110_000_000 - bought; !s.Crossable || s.Agrees != c.agrees || s.CashCents != 0 ||
			!reflect.DeepEqual(s.Micros, map[string]int64{"VTI": diff}) {
			t.Errorf("%s: %+v, want agrees %v with VTI %d", c.what, s, c.agrees, diff)
		}
	}
	zero := fileRow("C1.2", "2026-05-05", "2026-05-05", 0, vtiMove(0))
	zero.CountedWhy, zero.Flags = "held_out", []string{"held_out"}
	s2 := snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 100000, held{"VTI", 110_000_040, 250})
	want := Stretch{
		AccountID: 1, From: "S1", To: "S2", Crossable: true, Micros: map[string]int64{"VTI": 40},
		Candidates: []Candidate{{Ref: "C1.2", Why: "held_out", Settle: "schwabtx edit C1.2 -link none, if no API row is it", Explains: true}},
	}
	if s := stretchOf(t, week, nil, []history.ValRow{zero}, s1, s2); !reflect.DeepEqual(s, want) {
		t.Errorf("a History row written 0.0000, held out, and 40 under:\n%+v\nwant\n%+v", s, want)
	}
}

// What the rows do not explain of the cash may be a cent a position of
// each anchor whose cash is its liquidation value less its positions'
// market values, and none of one whose cash is its cashBalance: with one
// position each, 2 cents agree and 3 do not; with the second's cash its
// cashBalance, 1 cent agrees and 2 do not.
func testStretchCashRounding(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := []dayRun{{"2026-05-01", "2026-05-08"}}
	fromLiquidation := func(v history.ValSnapshot) history.ValSnapshot {
		v.CashBalanceCents = nil
		delete(v.Figures, "cashBalance")
		return v
	}
	s1 := fromLiquidation(snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000, held{"VTI", 1_000_000, 250}))
	for _, c := range []struct {
		off     int64
		balance bool
		agrees  bool
	}{
		{2, false, true}, {3, false, false}, {-2, false, true}, {1, true, true}, {2, true, false},
	} {
		s2 := snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 100000+c.off, held{"VTI", 1_000_000, 250})
		if !c.balance {
			s2 = fromLiquidation(s2)
		}
		if s := stretchOf(t, week, nil, nil, s1, s2); s.Agrees != c.agrees || s.CashCents != c.off {
			t.Errorf("%d cents off, the second's cash its cashBalance %v: %+v, want agrees %v", c.off, c.balance, s, c.agrees)
		}
	}
}

// A stretch can be crossed when every day from its first anchor's market
// date to its second's is covered and no row of unknown amount or
// quantity was posted between their fetches, whatever its day. A row of
// unknown amount posted between them makes it neither crossable nor agree,
// and is its candidate, as does one dated before the first's market date
// and posted between them, and one posted at the very instant the second
// was fetched, which it holds; one posted at the instant the first was
// fetched, which the first holds, one of unknown quantity posted after the
// second, and one of unknown amount dated between them and posted after
// the second change nothing. A row of unknown quantity posted between
// them makes it neither crossable nor agree, and is its candidate, while
// its known amount still enters the sums and the second's opening
// holdings. A day not covered makes it uncrossable, though it agrees; an
// undated row of unknown when makes it neither crossable nor agree, and is
// its candidate. An anchor taken in session stands for its session in
// this. One taken on a session's day from 04:00, before the session
// opens, which may hold rows booked on that day, needs that day covered
// too; one taken before 04:00, as at 00:05 on a Monday, when only fills of
// the overnight session may have posted that day, does not, nor one taken
// at 00:05 on a Saturday, a day without a session.
func testStretchCrossable(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := []dayRun{{"2026-05-01", "2026-05-04"}, {"2026-05-05", "2026-05-08"}}
	s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000)
	s2 := snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 100000)
	unknown := func(ref string, day nytime.Date, posted time.Time) history.ValRow {
		x := apiRow(ref, day, posted, 0)
		x.AmountCents = nil
		return x
	}
	between := unknown("T1", "2026-05-05", at("2026-05-05", 11, 0))
	early := unknown("T6", "2026-04-28", at("2026-05-04", 7, 10))
	atFirst := unknown("T2", "2026-05-01", s1.FetchedAt)
	atSecond := unknown("T5", "2026-05-08", s2.FetchedAt)
	after := apiRow("T3", "2026-05-11", at("2026-05-11", 11, 0), 0, history.ValMove{Instrument: "VTI"})
	late := unknown("T7", "2026-05-05", at("2026-05-11", 11, 0))
	undated := apiRow("T4", "", time.Time{}, 100)
	s := stretchOf(t, week, []history.ValRow{between}, nil, s1, s2)
	want := Stretch{AccountID: 1, From: "S1", To: "S2", Candidates: []Candidate{{
		Ref: "T1", Why: "unknown_row",
		Settle: "schwabtx edit T1 -count no, if it moved nothing; else none yet: open question U10, " +
			"whether the series rounds an amount or a quantity that the store could not read",
	}}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("a row of unknown amount between:\n%+v\nwant\n%+v", s, want)
	}
	if s := stretchOf(t, week, []history.ValRow{early}, nil, s1, s2); s.Crossable || s.Agrees ||
		!slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == "T6" && c.Why == "unknown_row" }) {
		t.Errorf("a row of unknown amount dated before the first's market date and posted between: %+v, want neither crossable nor agrees", s)
	}
	if s := stretchOf(t, week, []history.ValRow{atFirst, after, late}, nil, s1, s2); !s.Crossable || !s.Agrees {
		t.Errorf("rows of unknown amount or quantity at the first's fetch, after the second's, and dated between and posted after: %+v, "+
			"want crossable and agrees", s)
	}
	if s := stretchOf(t, week, []history.ValRow{atSecond}, nil, s1, s2); s.Crossable || s.Agrees {
		t.Errorf("a row of unknown amount at the second's fetch: %+v, want neither crossable nor agrees", s)
	}
	shares := apiRow("T8", "2026-05-05", at("2026-05-05", 11, 0), -10000, history.ValMove{Instrument: "VTI"})
	a := accounts(t, covering(inputOf([]history.ValRow{shares}, nil, s1, snapshotOf(t, "S2", 1, s2.FetchedAt, 90000)), "api", week...))[1]
	ss := a.stretches
	want = Stretch{AccountID: 1, From: "S1", To: "S2", Candidates: []Candidate{{
		Ref: "T8", Why: "unknown_row",
		Settle: "schwabtx edit T8 -count no, if it moved nothing; else none yet: open question U10, " +
			"whether the series rounds an amount or a quantity that the store could not read",
	}}}
	if len(ss) != 1 || !reflect.DeepEqual(ss[0], want) {
		t.Errorf("a row of unknown quantity between:\n%+v\nwant\n%+v", ss, want)
	}
	if sums, open := a.sums.at("2026-05-06"), anchorOf(t, a, "S2").open; !sums.equal(holdings{cash: -10000}) || !open.equal(holdings{cash: 100000}) {
		t.Errorf("a row of unknown quantity between: the sums at 2026-05-06 are %+v and S2's opening holdings %+v, want its amount in both", sums, open)
	}
	gap := []dayRun{{"2026-05-01", "2026-05-04"}, {"2026-05-06", "2026-05-08"}}
	if s := stretchOf(t, gap, nil, nil, s1, s2); s.Crossable || !s.Agrees {
		t.Errorf("05-05 not covered: %+v, want agrees and not crossable", s)
	}
	if s := stretchOf(t, week, []history.ValRow{undated}, nil, s1, s2); s.Crossable || s.Agrees ||
		!slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == "T4" && c.Why == "unknown_row" }) {
		t.Errorf("an undated row: %+v, want neither crossable nor agrees, and it a candidate", s)
	}
	during := snapshotOf(t, "S2", 1, at("2026-05-11", 11, 0), 100000)
	if s := stretchOf(t, week, nil, nil, s1, during); s.Crossable {
		t.Errorf("to a snapshot in the session of 2026-05-11, which is not covered: %+v, want not crossable", s)
	}
	if s := stretchOf(t, []dayRun{{"2026-05-01", "2026-05-11"}}, nil, nil, s1, during); !s.Crossable {
		t.Errorf("to a snapshot in the session of 2026-05-11, covered: %+v, want crossable", s)
	}
	morning := snapshotOf(t, "S2", 1, at("2026-05-11", 8, 0), 100000)
	if s := stretchOf(t, week, nil, nil, s1, morning); s.Crossable {
		t.Errorf("to a snapshot taken on 2026-05-11 before the open, which is not covered: %+v, want not crossable", s)
	}
	if s := stretchOf(t, []dayRun{{"2026-05-01", "2026-05-11"}}, nil, nil, s1, morning); !s.Crossable {
		t.Errorf("to a snapshot taken on 2026-05-11 before the open, covered: %+v, want crossable", s)
	}
	if s := stretchOf(t, week, nil, nil, s1, snapshotOf(t, "S2", 1, at("2026-05-09", 0, 5), 100000)); !s.Crossable {
		t.Errorf("to a snapshot taken at 00:05 on Saturday 2026-05-09: %+v, want crossable", s)
	}
	for _, c := range []struct {
		hour, minute int
		crossable    bool
	}{{0, 5, true}, {3, 59, true}, {4, 0, false}} {
		v := snapshotOf(t, "S2", 1, at("2026-05-11", c.hour, c.minute), 100000)
		if s := stretchOf(t, week, nil, nil, s1, v); s.Crossable != c.crossable {
			t.Errorf("to a snapshot taken at %02d:%02d on Monday 2026-05-11, which is not covered: %+v, want crossable %v", c.hour, c.minute, s, c.crossable)
		}
	}
}

// A row whose posting window holds an anchor's fetch, which the posting
// rule may place on the wrong side of it, is a candidate of the stretch on
// either side of that anchor, as R4's two cases show. Interest of 3.21
// dated 2026-04-30 and posted 2026-05-01 was posted at about 21:00 on
// 04-30, before S1, fetched at 00:05 on 05-01, which holds it, while the
// rule places it after S1. Held out, the stretch before S1 is 3.21 over,
// and the row explains it, were it counted and posted before S1, while the
// stretch after agrees. Its command counts it, but the rule places it
// after S1 still: counted, the stretch before S1 is 3.21 over as it was,
// and the one after 3.21 short, and the row, which S1 places by
// assumption, explains each, posted before S1. So its Settle says that,
// counted, the rule places it after S1, outside the stretch. Were S2 to
// hold 3.21 more than S1 as well, the stretch after S1, where the rule
// places the row, would list it held out with its command alone. A row of
// 05-01 was posted after S1, fetched at 16:05 that day, which does not
// hold it, while the rule places it before S1. Held out, the stretch after
// S1 is 3.21 over, and the row explains it, its Settle saying that the
// rule places it before S1; counted, the stretch before S1 is 3.21 short
// and the one after 3.21 over, and the row explains each, posted after S1.
func testStretchNearAnchor(t *testing.T) {
	// snapshot returns a snapshot of account 1 fetched at five past hour on d.
	snapshot := func(ref string, d nytime.Date, hour int, cents int64) history.ValSnapshot {
		return snapshotOf(t, ref, 1, nyAt(t, d, hour, 5), cents)
	}
	days := []dayRun{{"2026-04-29", "2026-05-04"}}
	// holdOut returns x held out; explainedBy, C1.1 as the one candidate,
	// which explains its stretch; and stretch, a crossable stretch of
	// account 1, which agrees when it leaves no cents unexplained.
	holdOut := func(x history.ValRow) history.ValRow {
		x.CountedWhy, x.Flags = "held_out", []string{"held_out"}
		return x
	}
	explainedBy := func(why, settle string) []Candidate {
		return []Candidate{{Ref: "C1.1", Why: why, Settle: settle, Explains: true}}
	}
	held := explainedBy("held_out", "schwabtx edit C1.1 -link none, if no API row is it")
	// outside is held where the rule places C1.1 outside the stretch, side
	// (before or after) S1.
	outside := func(side string) []Candidate {
		return explainedBy("held_out", "schwabtx edit C1.1 -link none, if no API row is it; counted, the posting rule places it "+
			side+" S1, outside this stretch, but the store does not know when it was posted")
	}
	assumed := explainedBy("posting_assumed", "none: the store does not know when C1.1 was posted")
	stretch := func(from, to string, cents int64, candidates []Candidate) Stretch {
		return Stretch{AccountID: 1, From: from, To: to, Crossable: true, Agrees: cents == 0, CashCents: cents, Candidates: candidates}
	}
	for _, c := range []struct {
		what             string
		x                history.ValRow
		snapshots        []history.ValSnapshot
		heldOut, counted []Stretch
	}{
		{
			"a 00:05 snapshot after interest as of the evening before", fileRow("C1.1", "2026-04-30", "2026-05-01", 321),
			[]history.ValSnapshot{
				snapshot("S0", "2026-04-29", 16, 1_000_000),
				snapshot("S1", "2026-05-01", 0, 1_000_321),
				snapshot("S2", "2026-05-01", 16, 1_000_321),
			},
			[]Stretch{stretch("S0", "S1", 321, outside("after")), stretch("S1", "S2", 0, nil)},
			[]Stretch{stretch("S0", "S1", 321, assumed), stretch("S1", "S2", -321, assumed)},
		},
		{
			"the same, S2 holding 3.21 more than S1", fileRow("C1.1", "2026-04-30", "2026-05-01", 321),
			[]history.ValSnapshot{
				snapshot("S0", "2026-04-29", 16, 1_000_000),
				snapshot("S1", "2026-05-01", 0, 1_000_321),
				snapshot("S2", "2026-05-01", 16, 1_000_642),
			},
			[]Stretch{stretch("S0", "S1", 321, outside("after")), stretch("S1", "S2", 321, held)},
			[]Stretch{stretch("S0", "S1", 321, assumed), stretch("S1", "S2", 0, nil)},
		},
		{
			"a 16:05 snapshot and a row of that day", fileRow("C1.1", "2026-05-01", "2026-05-01", 321),
			[]history.ValSnapshot{
				snapshot("S0", "2026-04-29", 16, 1_000_000),
				snapshot("S1", "2026-05-01", 16, 1_000_000),
				snapshot("S2", "2026-05-04", 16, 1_000_321),
			},
			[]Stretch{stretch("S0", "S1", 0, nil), stretch("S1", "S2", 321, outside("before"))},
			[]Stretch{stretch("S0", "S1", -321, assumed), stretch("S1", "S2", 321, assumed)},
		},
	} {
		if got := accounts(t, covering(inputOf(nil, []history.ValRow{holdOut(c.x)}, c.snapshots...), "api", days...))[1].stretches; !reflect.DeepEqual(got, c.heldOut) {
			t.Errorf("%s, the row held out:\n%+v\nwant\n%+v", c.what, got, c.heldOut)
		}
		if got := accounts(t, covering(inputOf([]history.ValRow{c.x}, nil, c.snapshots...), "api", days...))[1].stretches; !reflect.DeepEqual(got, c.counted) {
			t.Errorf("%s, the row counted:\n%+v\nwant\n%+v", c.what, got, c.counted)
		}
	}
}

// Stretches lie between consecutive admitted anchors (D17): a refused
// snapshot between two admitted ones ends no stretch, so that one stretch
// joins its neighbours; of two snapshots of one instant that agree, the
// first ends the stretch before them and starts the one after, and no
// stretch lies between them.
func testStretchRefusedAndTwins(t *testing.T) {
	week := []dayRun{{"2026-05-01", "2026-05-08"}}
	// snapshot returns a snapshot of 1,000.00 and 10 VTI fetched at 20:30
	// New York on d, and stretches the stretches of snapshots.
	snapshot := func(ref string, d nytime.Date) history.ValSnapshot {
		return snapshotOf(t, ref, 1, nyAt(t, d, 20, 30), 100000, held{"VTI", 10_000_000, 250})
	}
	stretches := func(snapshots ...history.ValSnapshot) []Stretch {
		return accounts(t, covering(inputOf(nil, nil, snapshots...), "api", week...))[1].stretches
	}
	refused := snapshot("S2", "2026-05-05")
	refused.LiquidationCents = nil
	delete(refused.Figures, "liquidationValue")
	want := []Stretch{{AccountID: 1, From: "S1", To: "S3", Crossable: true, Agrees: true}}
	if got := stretches(snapshot("S1", "2026-05-01"), refused, snapshot("S3", "2026-05-08")); !reflect.DeepEqual(got, want) {
		t.Errorf("S2 refused between S1 and S3:\n%+v\nwant\n%+v", got, want)
	}
	twin := func(ref string) history.ValSnapshot {
		v := snapshot(ref, "2026-05-05")
		v.Flags = []string{"snapshot_conflict"}
		return v
	}
	want = []Stretch{
		{AccountID: 1, From: "S1", To: "S2", Crossable: true, Agrees: true},
		{AccountID: 1, From: "S2", To: "S4", Crossable: true, Agrees: true},
	}
	if got := stretches(snapshot("S1", "2026-05-01"), twin("S2"), twin("S3"), snapshot("S4", "2026-05-08")); !reflect.DeepEqual(got, want) {
		t.Errorf("S2 and S3, of one instant, agreeing, between S1 and S4:\n%+v\nwant\n%+v", got, want)
	}
}
