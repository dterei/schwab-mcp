package valuation

import (
	"slices"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A holding below 0 by more than History's places voids the path that holds
// it (D28, DC example A): a buy of 10 XYZ on Monday 2026-05-04, its sale
// missing, and an anchor on 2026-05-20 that holds none leave the path back
// from it holding -10 before Monday, from the first day it gives, where no
// row opens a short: the row at fault may be on any day between there and
// the anchor, so that every day of the path is missing, negative_holding,
// one issue of the instrument, and the anchor's own days are not. A Sell
// Short of 10 on Monday, which opens the short that the anchor holds, and an
// anchor that holds it short with no row of it, the short opened before the
// history, explain the run below 0; so does an anchor before it that holds
// it short, forward.
func TestNegativeHolding(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-22", 12, 0)
	xyz := func(micros int64) history.ValMove {
		return history.ValMove{Instrument: "XYZ", Micros: new(micros), Price: new(50.0)}
	}
	buy := apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -50000, xyz(10_000_000))
	short := fileRow("C1.1", "2026-05-04", "2026-05-04", 50000, xyz(-10_000_000))
	short.Kind, short.Moves[0].OpensShort = "Sell Short", true
	cover := func(in *history.ValuationInput) *history.ValuationInput {
		return covering(in, "api", dayRun{"2026-04-20", "2026-05-31"})
	}
	pr := func() *prices { return flat(map[string]float64{"XYZ": 50}) }
	s := valued(t, cover(inputOf([]history.ValRow{buy}, nil, snapshotOf(t, "S1", 1, at("2026-05-20", 16, 5), 100000))), "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a sale missing", s, map[string]string{
		"2026-05-01..2026-05-19": "missing negative_holding", "2026-05-20": "exact at S1", "2026-05-21": "rebuilt forward S1 one_sided",
	})
	want := Reason{
		Code: "negative_holding", IDs: []string{"XYZ"},
		Text: "a path holds XYZ below 0, by more than History's places allow, from a day on which no row opens a short of it, and not up to an anchor " +
			"that holds it short: likely a row of it that the store lacks, or one that it holds too many; the row at fault may be on any day between " +
			"there and the path's anchor, so that none of the path's days is known",
	}
	if r := reasonOf(t, s, "2026-05-10", "negative_holding"); !sameReason(r, want) {
		t.Errorf("a sale missing: the reason is\n%+v, want\n%+v", r, want)
	}
	if len(s.Issues) != 1 || s.Issues[0].Days != 19 || s.Issues[0].Recovers != 19 {
		t.Errorf("a sale missing: the issues are %+v, want one of 19 days", s.Issues)
	}

	shortAt := func(ref string, when time.Time) history.ValSnapshot {
		return snapshotOf(t, ref, 1, when, 150000, held{"XYZ", -10_000_000, 50})
	}
	s = valued(t, cover(inputOf([]history.ValRow{short}, nil, shortAt("S1", at("2026-05-20", 16, 5)))), "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a Sell Short", s, map[string]string{
		"2026-05-01..2026-05-19": "rebuilt back S1 one_sided", "2026-05-20": "exact at S1", "2026-05-21": "rebuilt forward S1 one_sided",
	})
	s = valued(t, cover(inputOf(nil, nil, shortAt("S1", at("2026-05-20", 16, 5)))), "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a short before the history", s, map[string]string{
		"2026-05-01..2026-05-19": "rebuilt back S1 one_sided", "2026-05-20": "exact at S1", "2026-05-21": "rebuilt forward S1 one_sided",
	})
	s = valued(t, cover(inputOf(nil, nil, shortAt("S0", at("2026-05-01", 16, 5)))), "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a short, forward", s, map[string]string{"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-21": "rebuilt forward S0 one_sided"})
}

// History writes a reverse split, a change of identity, as two rows of two
// securities (D24): the new shares in under the ticker and the old ones out
// under their CUSIP. Of a reverse split of 1 for 2 of XYZ on 2026-06-05,
// with an anchor two sessions before it holding 100 at 10.00, whose read
// of 20.00 holds the split, the CUSIP falls to -100 on the path forward
// from the anchor, which nothing explains: the path is void, naming the
// change of identity; and the anchor's mark, half the close, fails its
// check near 1/2, so that its own day is not priced either.
func TestReverseSplitRows(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	reverse := fileRow("C1.1", "2026-06-05", "2026-06-05", 0, history.ValMove{Instrument: "XYZ", Micros: new(int64(50_000_000))})
	old := fileRow("C1.2", "2026-06-05", "2026-06-05", 0, history.ValMove{Instrument: "123456789", Micros: new(int64(-100_000_000))})
	reverse.Kind, reverse.Category, old.Kind, old.Category = "Reverse Split", "other", "Reverse Split", "other"
	in := basisInput([]history.ValRow{reverse, old}, nil, map[string]*history.ValPrices{"XYZ": flatRead(t, 20)},
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"XYZ", 100_000_000, 10}))
	in.Instruments["123456789"] = history.ValInstrument{ID: "123456789", Kind: "cusip", Symbol: "123456789", Multiplier: 1}
	s := valued(t, in, "2026-06-03", "2026-06-09", at("2026-06-24", 12, 0), nil)
	sameDays(t, "a reverse split's two rows", s, map[string]string{
		"2026-06-03": "missing at S1 basis_mismatch", "2026-06-04..2026-06-09": "missing negative_holding",
	})
	want := Reason{
		Code: "negative_holding", IDs: []string{"123456789"},
		Text: "a path holds 123456789 below 0, by more than History's places allow, from a day on which no row opens a short of it, and not up to " +
			"an anchor that holds it short: likely a change of its identity, which History writes as two rows of two securities, the new one's shares " +
			"in and the old CUSIP's out (D24); the row at fault may be on any day between there and the path's anchor, so that none of the path's days is known",
	}
	if r := reasonOf(t, s, "2026-06-04", "negative_holding"); !sameReason(r, want) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, want)
	}
	if s.Accounts[0].Splits != nil {
		t.Errorf("the splits are %+v, want none", s.Accounts[0].Splits)
	}
}

// An option held on a rebuilt day after its expiration lacks the row of
// its end (D28): a call bought before the history, which an anchor holds
// on Friday 2026-05-01, expiring the Friday after, is held on the path
// forward to 2026-05-09 on, which are missing option_without_end, and
// unpriced before, where no mark prices it. An anchor's own day is not
// checked: an anchor of 2026-05-12 that holds a put expired on 2026-05-08,
// as Schwab's snapshots may, stands for its day, priced by its mark, and
// the path back from it holds the put after its expiration. An opening sale
// while the path holds the option long, of a covered call written on
// Monday and expired without a row by Friday, which the path back from an
// anchor after it holds long before Monday, means that a row of its end is
// missing (R2): every day of the path to its expiration is missing
// option_without_end, and the days after it, which hold none, are not.
func TestOptionWithoutEnd(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-21", 12, 0)
	const call, put = "XYZ260508C00050000", "XYZ260508P00045000"
	instruments := map[string]history.ValInstrument{
		call: {ID: call, Kind: "option", Symbol: "XYZ   260508C00050000", Multiplier: 100, Expiration: "2026-05-08", PutCall: "CALL", Underlying: "XYZ", Strike: 50},
		put:  {ID: put, Kind: "option", Symbol: "XYZ   260508P00045000", Multiplier: 100, Expiration: "2026-05-08", PutCall: "PUT", Underlying: "XYZ", Strike: 45},
	}
	cover := func(in *history.ValuationInput) *history.ValuationInput {
		in = covering(in, "api", dayRun{"2026-04-20", "2026-05-31"})
		in.Instruments = instruments
		return in
	}
	option := func(ref string, when time.Time, id string, micros int64, price float64) history.ValSnapshot {
		return typed(snapshotOf(t, ref, 1, when, 100000, held{id, micros, price}), id, "OPTION")
	}
	s := valued(t, cover(inputOf(nil, nil, option("S0", at("2026-05-01", 16, 5), call, 1_000_000, 300))), "2026-05-01", "2026-05-12", now, nil)
	sameDays(t, "a call held past its expiration", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-08": "missing forward S0 unpriced",
		"2026-05-09..2026-05-12": "missing option_without_end",
	})
	want := Reason{
		Code: "option_without_end", IDs: []string{call},
		Text: call + " expired on 2026-05-08, and a path holds it after then: a row of its end, Expired, Assigned or Exercised, is missing",
	}
	if r := reasonOf(t, s, "2026-05-09", "option_without_end"); !sameReason(r, want) {
		t.Errorf("a call held past its expiration: the reason is\n%+v, want\n%+v", r, want)
	}

	s = valued(t, cover(inputOf(nil, nil, option("S1", at("2026-05-12", 16, 5), put, -1_000_000, 5))), "2026-05-04", "2026-05-12", now, nil)
	sameDays(t, "a put that an anchor holds after its expiration", s, map[string]string{
		"2026-05-04..2026-05-08": "missing back S1 unpriced", "2026-05-09..2026-05-11": "missing option_without_end", "2026-05-12": "exact at S1",
	})

	written := fileRow("C1.1", "2026-05-04", "2026-05-04", 30000, history.ValMove{Instrument: call, Micros: new(int64(-1_000_000)), Price: new(3.0), OpensShort: true})
	written.Kind = "Sell to Open"
	s = valued(t, cover(inputOf([]history.ValRow{written}, nil, snapshotOf(t, "S1", 1, at("2026-05-12", 16, 5), 130000))), "2026-05-01", "2026-05-12", now, nil)
	sameDays(t, "a covered call written while the path holds it long", s, map[string]string{
		"2026-05-01..2026-05-08": "missing option_without_end", "2026-05-09..2026-05-11": "rebuilt back S1 one_sided", "2026-05-12": "exact at S1",
	})
	want = Reason{
		Code: "option_without_end", IDs: []string{call},
		Text: "an opening row of " + call + " goes against what a path holds of it just before it, an opening sale while long or an opening buy " +
			"while short: a row of its end is missing, so that what the path holds of it to its expiration, 2026-05-08, is not known",
	}
	if r := reasonOf(t, s, "2026-05-05", "option_without_end"); !sameReason(r, want) {
		t.Errorf("a covered call: the reason is\n%+v, want\n%+v", r, want)
	}
}

// An assignment's stock trade that History books on a later day than the
// option's end leaves the days between holding neither (D28, RM example
// 4): a put of XYZ at 45.00 written on 2022-01-12, Assigned +1 on
// 2022-02-18, and a buy of 100 XYZ at 45.00 on 2022-02-23, which an anchor
// of 2022-02-25 holds. On the path back from it, the days from the
// assignment to the day before the buy, 2022-02-21 a holiday among them,
// are missing (assignment_unaligned), not 500.00 too high; the days before
// the assignment hold the put short, which no mark prices, a run below 0
// that its opening sale, before the series' first day, explains; and the
// days from the buy on are rebuilt.
func TestAssignmentWindow(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	const put = "XYZ220218P00045000"
	in := covering(inputOf([]history.ValRow{
		func() history.ValRow {
			x := fileRow("C2.9", "2022-01-12", "2022-01-12", 31000, history.ValMove{Instrument: put, Micros: new(int64(-1_000_000)), Price: new(3.1), OpensShort: true})
			x.Kind = "Sell to Open"
			return x
		}(),
		func() history.ValRow {
			x := fileRow("C2.10", "2022-02-18", "2022-02-18", 0, history.ValMove{Instrument: put, Micros: new(int64(1_000_000))})
			x.Kind, x.Category = "Assigned", "other"
			return x
		}(),
		fileRow("C2.11", "2022-02-23", "2022-02-23", -450000, history.ValMove{Instrument: "XYZ", Micros: new(int64(100_000_000)), Price: new(45.0)}),
	}, nil, snapshotOf(t, "S1", 1, at("2022-02-25", 16, 5), 31000, held{"XYZ", 100_000_000, 40})), "api", dayRun{"2022-01-01", "2022-03-31"})
	in.Instruments = map[string]history.ValInstrument{
		put:   {ID: put, Kind: "option", Symbol: "XYZ   220218P00045000", Multiplier: 100, Expiration: "2022-02-18", PutCall: "PUT", Underlying: "XYZ", Strike: 45},
		"XYZ": {ID: "XYZ", Kind: "stock", Symbol: "XYZ"},
	}
	s := valued(t, in, "2022-02-15", "2022-02-25", at("2022-02-26", 12, 0), flat(map[string]float64{"XYZ": 40}))
	sameDays(t, "RM example 4", s, map[string]string{
		"2022-02-15..2022-02-17": "missing back S1 unpriced", "2022-02-18..2022-02-22": "missing assignment_unaligned",
		"2022-02-23..2022-02-24": "rebuilt back S1 one_sided", "2022-02-25": "exact at S1",
	})
	want := Reason{
		Code: "assignment_unaligned", IDs: []string{put, "XYZ"}, Refs: []string{"C2.10", "C2.11"},
		Text: "C2.10 ends " + put + " on 2022-02-18, and C2.11 trades 100 of XYZ at its strike on 2022-02-23, as an assignment or an exercise brings, " +
			"so that on the days between, the account holds neither (S4)",
	}
	if r := reasonOf(t, s, "2022-02-18", "assignment_unaligned"); !sameReason(r, want) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, want)
	}
}

// A sweep and its opposite booked a day apart leave the day between to
// neither path that has one side and not the other (D28, sweep_split): a
// sweep of 500.00 out on Monday and back on Tuesday, between anchors of
// Friday and Wednesday that agree, leaves Monday missing, and the other
// days rebuilt.
func TestSweepSplit(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	out := apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -50000)
	back := apiRow("T2", "2026-05-05", at("2026-05-05", 10, 0), 50000)
	out.Kind, out.PairKind, out.PairRef, out.PairAccountID = "JOURNAL", "sweep", "T2", 1
	back.Kind, back.PairKind, back.PairRef, back.PairAccountID = "JOURNAL", "sweep", "T1", 1
	in := covering(inputOf([]history.ValRow{out, back}, nil, snapshotOf(t, "S0", 1, at("2026-05-01", 16, 5), 100000),
		snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000)), "api", dayRun{"2026-04-20", "2026-05-31"})
	s := valued(t, in, "2026-05-01", "2026-05-06", at("2026-05-07", 12, 0), flat(nil))
	sameDays(t, "a sweep pair a day apart", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S0", "2026-05-04": "missing sweep_split", "2026-05-05": "rebuilt forward S0", "2026-05-06": "exact at S1",
	})
	want := Reason{
		Code: "sweep_split", Refs: []string{"T1", "T2"},
		Text: "T1 and T2, a sweep and its opposite, are booked on 2026-05-04 and 2026-05-05, so that on the days between, one of them moves " +
			"the account's cash and the other does not, though where a swept balance sits is not known (S7)",
	}
	if r := reasonOf(t, s, "2026-05-04", "sweep_split"); !sameReason(r, want) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, want)
	}
}

// Cash below 0 at the end of a day of a CASH account is noted, never a
// reason (D28, negative_cash): a buy on Monday before a deposit on Tuesday
// leaves Monday's cash at -100.00, noted, and a MARGIN account's at the same
// is not.
func TestNegativeCash(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	rows := []history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -20000, history.ValMove{Instrument: "AAA", Micros: new(int64(2_000_000)), Price: new(100.0)}),
		apiRow("T2", "2026-05-05", at("2026-05-05", 10, 0), 20000),
	}
	for _, typ := range []string{"CASH", "MARGIN"} {
		in := covering(inputOf(rows, nil, snapshotOf(t, "S0", 1, at("2026-05-01", 16, 5), 10000)), "api", dayRun{"2026-04-20", "2026-05-31"})
		in.Accounts[0].Type = typ
		s := valued(t, in, "2026-05-04", "2026-05-05", at("2026-05-06", 12, 0), flat(map[string]float64{"AAA": 100}))
		monday, tuesday := dayOf(t, s, "2026-05-04"), dayOf(t, s, "2026-05-05")
		noted := slices.Contains(codes(monday.Notes), "negative_cash")
		if monday.Mark != Rebuilt || *monday.CashCents != -10000 || noted != (typ == "CASH") || slices.Contains(codes(tuesday.Notes), "negative_cash") {
			t.Errorf("a %s account: Monday is %s, its cash %s, noted %v; Tuesday noted %v", typ, monday.Mark, worth(monday.CashCents), monday.Notes, tuesday.Notes)
		}
	}
}
