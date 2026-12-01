package valuation

import (
	"reflect"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// stretchOf returns the one stretch of account 1 of rows, uncounted and
// snapshots, over the days that cov covers.
func stretchOf(t *testing.T, cov covered, rows, uncounted []history.ValRow, snapshots ...history.ValSnapshot) Stretch {
	t.Helper()
	ss := accounts(t, inputOf(rows, uncounted, snapshots...))[1].stretches(cov)
	if len(ss) != 1 {
		t.Fatalf("%d stretches, want 1: %+v", len(ss), ss)
	}
	return ss[0]
}

// A stretch between two consecutive admitted anchors is what the rows do
// not explain of the difference between them: it agrees when that is 0,
// within what History's four places and the rounding of market values
// allow; when it does not, the rows that may explain it are listed; and it
// can be crossed when its days are covered and no row of unknown amount or
// quantity was posted inside it.
func TestStretch(t *testing.T) {
	t.Run("RM's example 2", testStretchRM2)
	t.Run("History's places", testStretchHistoryPlaces)
	t.Run("cash rounding", testStretchCashRounding)
	t.Run("crossable", testStretchCrossable)
}

// RM's example 2 (the method's research, §5.5): S1, fetched at 20:30 New
// York on 2026-05-01, holds 7,548.21 and 110 VTI, and S2, a week later,
// 7,797.81 and 114 VTI. Between them a deposit of 1,000.00 and a buy of 4
// VTI for 1,000.40 count, so 250.00 is what the rows do not explain, and
// the held-out MoneyLink Deposit of 250.00 between them explains it, with
// the command that counts it; a gone row of 99.00 does not. Two held-out
// deposits of 100.00 and 150.00 explain it together. Every day is covered,
// so the stretch is crossable, and it does not agree.
func testStretchRM2(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := coveredBy(dayRun{"2026-05-01", "2026-05-08"})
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
}

// What the rows do not explain of a stretch may be 50 millionths of an
// instrument for each History row of it posted between the anchors, since
// History writes four places, and none for an API row: a History buy of
// 1.2346 VTI, against 1.234650 or 1.234549 held, agrees, its difference
// kept; against 1.234651 it does not, unless two History rows bought it;
// an API row of 1.2346, against 1.234601, does not.
func testStretchHistoryPlaces(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := coveredBy(dayRun{"2026-05-01", "2026-05-08"})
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
}

// What the rows do not explain of the cash may be a cent a position of
// each anchor whose cash is its liquidation value less its positions'
// market values, and none of one whose cash is its cashBalance: with one
// position each, 2 cents agree and 3 do not; with the second's cash its
// cashBalance, 1 cent agrees and 2 do not.
func testStretchCashRounding(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := coveredBy(dayRun{"2026-05-01", "2026-05-08"})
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
// quantity was posted between their fetches. A row of unknown amount
// posted between them makes it neither crossable nor agree, and is its
// candidate, as does one posted at the very instant the second was
// fetched, which it holds; one posted at the instant the first was
// fetched, which the first holds, and one of unknown quantity posted
// after the second change nothing. A day not covered makes it
// uncrossable, though it agrees; so does an undated row of unknown when.
// An anchor taken in session stands for its session in this.
func testStretchCrossable(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := coveredBy(dayRun{"2026-05-01", "2026-05-04"}, dayRun{"2026-05-05", "2026-05-08"})
	s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000)
	s2 := snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 100000)
	unknown := func(ref string, day nytime.Date, posted time.Time) history.ValRow {
		x := apiRow(ref, day, posted, 0)
		x.AmountCents = nil
		return x
	}
	between := unknown("T1", "2026-05-05", at("2026-05-05", 11, 0))
	atFirst := unknown("T2", "2026-05-01", s1.FetchedAt)
	atSecond := unknown("T5", "2026-05-08", s2.FetchedAt)
	after := apiRow("T3", "2026-05-11", at("2026-05-11", 11, 0), 0, history.ValMove{Instrument: "VTI"})
	undated := apiRow("T4", "", time.Time{}, 100)
	s := stretchOf(t, week, []history.ValRow{between}, nil, s1, s2)
	want := Stretch{AccountID: 1, From: "S1", To: "S2", Candidates: []Candidate{{
		Ref: "T1", Why: "unknown_row", Settle: "schwabtx edit T1 -count no, if it moved nothing; else none yet: open question U10",
	}}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("a row of unknown amount between:\n%+v\nwant\n%+v", s, want)
	}
	if s := stretchOf(t, week, []history.ValRow{atFirst, after}, nil, s1, s2); !s.Crossable || !s.Agrees {
		t.Errorf("rows of unknown amount or quantity at the first's fetch and after the second's: %+v, want crossable and agrees", s)
	}
	if s := stretchOf(t, week, []history.ValRow{atSecond}, nil, s1, s2); s.Crossable || s.Agrees {
		t.Errorf("a row of unknown amount at the second's fetch: %+v, want neither crossable nor agrees", s)
	}
	gap := coveredBy(dayRun{"2026-05-01", "2026-05-04"}, dayRun{"2026-05-06", "2026-05-08"})
	if s := stretchOf(t, gap, nil, nil, s1, s2); s.Crossable || !s.Agrees {
		t.Errorf("05-05 not covered: %+v, want agrees and not crossable", s)
	}
	if s := stretchOf(t, week, []history.ValRow{undated}, nil, s1, s2); s.Crossable || s.Agrees {
		t.Errorf("an undated row: %+v, want neither crossable nor agrees", s)
	}
	during := snapshotOf(t, "S2", 1, at("2026-05-11", 11, 0), 100000)
	if s := stretchOf(t, week, nil, nil, s1, during); s.Crossable {
		t.Errorf("to a snapshot in the session of 2026-05-11, which is not covered: %+v, want not crossable", s)
	}
	if s := stretchOf(t, coveredBy(dayRun{"2026-05-01", "2026-05-11"}), nil, nil, s1, during); !s.Crossable {
		t.Errorf("to a snapshot in the session of 2026-05-11, covered: %+v, want crossable", s)
	}
}
