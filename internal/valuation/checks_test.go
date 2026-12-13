package valuation

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// sameMarks checks that each day that the series of in from the first day
// to the second of each of windows gives, valued at now and priced by pr,
// has the mark, the path, the reasons and the value that the series of the
// first of windows, which holds every day of the others, gives it: that a
// day's mark does not depend on which days the series asks for.
func sameMarks(t *testing.T, what string, in *history.ValuationInput, now time.Time, pr func() *prices, windows ...[2]nytime.Date) {
	t.Helper()
	whole := valued(t, in, windows[0][0], windows[0][1], now, pr())
	for _, w := range windows[1:] {
		s := valued(t, in, w[0], w[1], now, pr())
		for _, d := range s.Accounts[0].Days {
			if want := dayOf(t, whole, d.Day); summary(d) != summary(want) || worth(d.Cents) != worth(want.Cents) {
				t.Errorf("%s, valued from %s to %s: %s is %q worth %s; valued from %s to %s, %q worth %s",
					what, w[0], w[1], d.Day, summary(d), worth(d.Cents), windows[0][0], windows[0][1], summary(want), worth(want.Cents))
			}
		}
	}
}

// A holding below 0 by more than History's places voids the path that holds
// it (D28, DC example A): a buy of 10 XYZ on Monday 2026-05-04, its sale
// missing, and an anchor on 2026-05-20 that holds none leave the path back
// from it holding -10 before Monday, from the first day it gives, where no
// row opens a short: the row at fault may be on any day between there and
// the anchor, so that every day of the path is missing, negative_holding,
// one issue of the instrument, however few of its days the series asks
// for, and the anchor's own days are not, whose window holds no row of it.
// Forward from an anchor on Monday at 16:05 that holds 10, a journal of -10
// posted at 17:00 that Monday, one row too many, and a sale of 10 on Tuesday
// void the path forward from Tuesday on, and Monday, whose window holds the
// journal. A Sell Short of 10 on Monday, which opens the short that the
// anchor holds, and an anchor that holds it short with no row of it, the
// short opened before the history, explain the run below 0; so does an
// anchor before it that holds it short, forward; and an anchor whose market
// date the run holds that holds it short as much as the path does, which
// need not be the path's own: of an anchor on Monday that holds none and a
// sale on Tuesday that opens nothing, one on Friday that holds -10; of an
// anchor on Monday that holds -10 from before the history, a day that no
// carrier covers on Wednesday and a buy of 10 on Thursday, the path back
// from an anchor on Friday that holds none. One that holds another short,
// -5, explains nothing; and a short covered and sold again by a sale that
// opens nothing runs below 0 again on no anchor's market date.
func TestNegativeHolding(t *testing.T) {
	t.Parallel()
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
	in := cover(inputOf([]history.ValRow{buy}, nil, snapshotOf(t, "S1", 1, at("2026-05-20", 16, 5), 100000)))
	s := valued(t, in, "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a sale missing", s, map[string]string{
		"2026-05-01..2026-05-19": "missing negative_holding", "2026-05-20": "exact at S1", "2026-05-21": "rebuilt forward S1 one_sided",
	})
	want := Reason{
		Code: "negative_holding", IDs: []string{"XYZ"},
		Text: "a path holds XYZ below 0, by more than History's places allow, from a day on which no row opens a short of it, and on the market date " +
			"of no anchor that holds it short as much as the path does: likely a row of it that the store lacks, or one that it holds too many; " +
			"the row at fault may be on any day between there and the path's anchor, so that none of the path's days is known",
	}
	if r := reasonOf(t, s, "2026-05-10", "negative_holding"); !sameReason(r, want) {
		t.Errorf("a sale missing: the reason is\n%+v, want\n%+v", r, want)
	}
	if len(s.Issues) != 1 || s.Issues[0].Days != 19 || s.Issues[0].Recovers != 19 {
		t.Errorf("a sale missing: the issues are %+v, want one of 19 days", s.Issues)
	}
	sameMarks(t, "a sale missing", in, now, pr, [2]nytime.Date{"2026-05-01", "2026-05-21"}, [2]nytime.Date{"2026-05-11", "2026-05-21"},
		[2]nytime.Date{"2026-05-12", "2026-05-12"}, [2]nytime.Date{"2026-05-19", "2026-05-20"})

	journal := apiRow("T1", "2026-05-04", at("2026-05-04", 17, 0), 0, xyz(-10_000_000))
	journal.Kind = "JOURNAL"
	in = cover(inputOf([]history.ValRow{journal, apiRow("T2", "2026-05-05", at("2026-05-05", 10, 0), 50000, xyz(-10_000_000))}, nil,
		snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000, held{"XYZ", 10_000_000, 50})))
	s = valued(t, in, "2026-05-04", "2026-05-07", now, pr())
	sameDays(t, "a row too many in an anchor's window", s, map[string]string{"2026-05-04..2026-05-07": "missing negative_holding"})
	if len(s.Issues) != 1 || s.Issues[0].Days != 4 {
		t.Errorf("a row too many in an anchor's window: the issues are %+v, want one of 4 days", s.Issues)
	}
	sameMarks(t, "a row too many in an anchor's window", in, now, pr, [2]nytime.Date{"2026-05-04", "2026-05-07"}, [2]nytime.Date{"2026-05-04", "2026-05-04"})

	shortAt := func(ref string, when time.Time, micros int64) history.ValSnapshot {
		return snapshotOf(t, ref, 1, when, 100000-micros/200, held{"XYZ", micros, 50})
	}
	s = valued(t, cover(inputOf([]history.ValRow{short}, nil, shortAt("S1", at("2026-05-20", 16, 5), -10_000_000))), "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a Sell Short", s, map[string]string{
		"2026-05-01..2026-05-19": "rebuilt back S1 one_sided", "2026-05-20": "exact at S1", "2026-05-21": "rebuilt forward S1 one_sided",
	})
	s = valued(t, cover(inputOf(nil, nil, shortAt("S1", at("2026-05-20", 16, 5), -10_000_000))), "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a short before the history", s, map[string]string{
		"2026-05-01..2026-05-19": "rebuilt back S1 one_sided", "2026-05-20": "exact at S1", "2026-05-21": "rebuilt forward S1 one_sided",
	})
	s = valued(t, cover(inputOf(nil, nil, shortAt("S0", at("2026-05-01", 16, 5), -10_000_000))), "2026-05-01", "2026-05-21", now, pr())
	sameDays(t, "a short, forward", s, map[string]string{"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-21": "rebuilt forward S0 one_sided"})

	// A sale on Tuesday that opens nothing, and Friday's anchor holding the
	// short that it leaves.
	sale := apiRow("T1", "2026-05-05", at("2026-05-05", 10, 0), 50000, xyz(-10_000_000))
	s = valued(t, cover(inputOf([]history.ValRow{sale}, nil, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000),
		shortAt("S2", at("2026-05-08", 16, 5), -10_000_000))), "2026-05-04", "2026-05-08", now, pr())
	sameDays(t, "a short that a later anchor holds", s, map[string]string{
		"2026-05-04": "exact at S1", "2026-05-05..2026-05-07": "rebuilt forward S1", "2026-05-08": "exact at S2",
	})

	// A short from before the history, Wednesday not covered, and a cover on
	// Thursday.
	coverRow := apiRow("T1", "2026-05-07", at("2026-05-07", 10, 0), -50000, xyz(10_000_000))
	for _, c := range []struct {
		micros int64
		want   string
	}{{-10_000_000, "rebuilt back S2 one_sided"}, {-5_000_000, "missing negative_holding"}} {
		in := covering(inputOf([]history.ValRow{coverRow}, nil, shortAt("S1", at("2026-05-04", 16, 5), c.micros),
			snapshotOf(t, "S2", 1, at("2026-05-08", 16, 5), 100000)), "api", dayRun{"2026-04-20", "2026-05-05"}, dayRun{"2026-05-07", "2026-05-31"})
		what := fmt.Sprintf("a short of %s before the history, covered after a day that no carrier covers", formatMicros(c.micros))
		s = valued(t, in, "2026-05-04", "2026-05-08", now, pr())
		sameDays(t, what, s, map[string]string{
			"2026-05-04": "exact at S1", "2026-05-05": "rebuilt forward S1 one_sided", "2026-05-06..2026-05-07": c.want, "2026-05-08": "exact at S2",
		})
	}

	// A short covered on Monday and sold again on Wednesday by a sale that
	// opens nothing.
	s = valued(t, cover(inputOf([]history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -50000, xyz(10_000_000)),
		apiRow("T2", "2026-05-06", at("2026-05-06", 10, 0), 50000, xyz(-10_000_000)),
	}, nil, shortAt("S0", at("2026-05-01", 16, 5), -10_000_000))), "2026-05-01", "2026-05-08", now, pr())
	sameDays(t, "a short covered and sold again", s, map[string]string{"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-08": "missing negative_holding"})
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
	t.Parallel()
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
		Text: "a path holds 123456789 below 0, by more than History's places allow, from a day on which no row opens a short of it, and on the " +
			"market date of no anchor that holds it short as much as the path does: likely a change of its identity, which History writes as two rows " +
			"of two securities, the new one's shares in and the old CUSIP's out; the row at fault may be on any day between there and the " +
			"path's anchor, so that none of the path's days is known",
	}
	if r := reasonOf(t, s, "2026-06-04", "negative_holding"); !sameReason(r, want) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, want)
	}
	if s.Accounts[0].Splits != nil {
		t.Errorf("the splits are %+v, want none", s.Accounts[0].Splits)
	}
}

// An option held on a rebuilt day after its expiration lacks the row of its
// end (D28): a call bought before the history, which an anchor holds on
// Friday 2026-05-01, expiring the Friday after, is held on the path forward
// to 2026-05-09 on, which are missing option_without_end, and unpriced
// before, where no mark prices it. An anchor's own day is not checked: an
// anchor of 2026-05-12 that holds a put expired on 2026-05-08, as Schwab's
// snapshots may, stands for its day, priced by its mark, and the path back
// from it holds the put after its expiration. An opening sale while the
// path holds the option long, of a covered call written on Monday and
// expired without a row by Friday, which the path back from an anchor after
// it holds long before Monday, means that a row of its end is missing (R2):
// every day of the path to its expiration is missing option_without_end,
// and the days after it, which hold none, are not; however few of them the
// series asks for, and though a day that no carrier covers, Tuesday, keeps
// the path from the day before the opening sale. When its Expired row is
// held out, which may count, or counted with a quantity that is not known,
// the days that the row would enter are missing for it, and Friday, which
// it does not enter, is missing option_without_end and names it too: what
// the path holds before Monday rests on it, and it may be the row of the
// call's end. So too forward, of an anchor before Monday that holds the
// call long, and of an opening buy of a put on Wednesday while the path
// forward from an anchor holds the put short, written on Monday and its buy
// to close missing, whether History's Buy to Open, which no flag marks, or
// the API's OPENING says that it opens.
func TestOptionWithoutEnd(t *testing.T) {
	t.Parallel()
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
	expired := fileRow("C1.2", "2026-05-08", "2026-05-08", 0, history.ValMove{Instrument: call, Micros: new(int64(1_000_000))})
	expired.Kind, expired.Category, expired.CountedWhy, expired.Flags = "Expired", "other", "held_out", []string{"held_out"}
	s = valued(t, cover(inputOf([]history.ValRow{written}, []history.ValRow{expired}, snapshotOf(t, "S1", 1, at("2026-05-12", 16, 5), 130000))),
		"2026-05-01", "2026-05-12", now, nil)
	sameDays(t, "a covered call whose Expired row is held out", s, map[string]string{
		"2026-05-01..2026-05-07": "missing waiting_row", "2026-05-08": "missing option_without_end waiting_row",
		"2026-05-09..2026-05-11": "rebuilt back S1 one_sided", "2026-05-12": "exact at S1",
	})
	unknown := expired
	unknown.CountedWhy, unknown.Flags, unknown.Moves = "file", nil, []history.ValMove{{Instrument: call}}
	s = valued(t, cover(inputOf([]history.ValRow{written, unknown}, nil, snapshotOf(t, "S1", 1, at("2026-05-12", 16, 5), 130000))),
		"2026-05-01", "2026-05-12", now, nil)
	sameDays(t, "a covered call whose Expired row's quantity is not known", s, map[string]string{
		"2026-05-01..2026-05-07": "missing unknown_row", "2026-05-08": "missing option_without_end unknown_row",
		"2026-05-09..2026-05-11": "rebuilt back S1 one_sided", "2026-05-12": "exact at S1",
	})
	in := cover(inputOf([]history.ValRow{written}, nil, snapshotOf(t, "S1", 1, at("2026-05-12", 16, 5), 130000)))
	sameMarks(t, "a covered call", in, now, func() *prices { return nil },
		[2]nytime.Date{"2026-05-01", "2026-05-12"}, [2]nytime.Date{"2026-05-05", "2026-05-12"}, [2]nytime.Date{"2026-05-06", "2026-05-06"})
	in = covering(inputOf([]history.ValRow{written}, nil, snapshotOf(t, "S1", 1, at("2026-05-12", 16, 5), 130000)), "api",
		dayRun{"2026-04-20", "2026-05-04"}, dayRun{"2026-05-06", "2026-05-31"})
	in.Instruments = instruments
	s = valued(t, in, "2026-05-05", "2026-05-12", now, nil)
	sameDays(t, "a covered call written before a day that no carrier covers", s, map[string]string{
		"2026-05-05..2026-05-08": "missing option_without_end", "2026-05-09..2026-05-11": "rebuilt back S1 one_sided", "2026-05-12": "exact at S1",
	})
	in = cover(inputOf([]history.ValRow{written}, nil, option("S0", at("2026-05-01", 16, 5), call, 1_000_000, 300)))
	s = valued(t, in, "2026-05-01", "2026-05-12", now, nil)
	sameDays(t, "a covered call written while an anchor before it holds it long", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-08": "missing option_without_end", "2026-05-09..2026-05-12": "rebuilt forward S0 one_sided",
	})
	sameMarks(t, "a covered call written while an anchor before it holds it long", in, now, func() *prices { return nil },
		[2]nytime.Date{"2026-05-01", "2026-05-12"}, [2]nytime.Date{"2026-05-05", "2026-05-12"})

	// A put written on Monday, whose buy to close is missing, which an anchor
	// at 00:05 on Tuesday holds short, and a put bought to open on Wednesday:
	// by History's Buy to Open, which no flag marks, or by the API's OPENING.
	sold := fileRow("C1.1", "2026-05-04", "2026-05-04", 50000, history.ValMove{Instrument: put, Micros: new(int64(-1_000_000)), Price: new(5.0), OpensShort: true})
	sold.Kind = "Sell to Open"
	bought := fileRow("C1.2", "2026-05-06", "2026-05-06", -50000, history.ValMove{Instrument: put, Micros: new(int64(1_000_000)), Price: new(5.0)})
	bought.Kind = "Buy to Open"
	opening := apiRow("T1", "2026-05-06", at("2026-05-06", 10, 0), -50000, history.ValMove{Instrument: put, Micros: new(int64(1_000_000)), Price: new(5.0), PositionEffect: "OPENING"})
	for _, x := range []history.ValRow{bought, opening} {
		s = valued(t, cover(inputOf([]history.ValRow{sold, x}, nil, option("S0", at("2026-05-05", 0, 5), put, -1_000_000, 5))), "2026-05-04", "2026-05-12", now, nil)
		sameDays(t, "a put bought to open while the path holds it short, by "+x.Ref, s, map[string]string{
			"2026-05-04": "exact at S0", "2026-05-05..2026-05-08": "missing option_without_end", "2026-05-09..2026-05-12": "rebuilt forward S0 one_sided",
		})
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
// days from the buy on are rebuilt. A buy of another quantity at the
// strike, 7, or of 100 at another price, 41.00, is no assignment's trade,
// nor does a buy of 100 at the strike follow an Expired row, which ends the
// put with no trade: the days between are rebuilt.
func TestAssignmentWindow(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	const put = "XYZ220218P00045000"
	// input returns the put, its end of the kind, and the buy of micros of
	// XYZ at price, which the anchor holds.
	input := func(kind string, micros int64, price float64) *history.ValuationInput {
		in := covering(inputOf([]history.ValRow{
			func() history.ValRow {
				x := fileRow("C2.9", "2022-01-12", "2022-01-12", 31000, history.ValMove{Instrument: put, Micros: new(int64(-1_000_000)), Price: new(3.1), OpensShort: true})
				x.Kind = "Sell to Open"
				return x
			}(),
			func() history.ValRow {
				x := fileRow("C2.10", "2022-02-18", "2022-02-18", 0, history.ValMove{Instrument: put, Micros: new(int64(1_000_000))})
				x.Kind, x.Category = kind, "other"
				return x
			}(),
			fileRow("C2.11", "2022-02-23", "2022-02-23", -int64(float64(micros)/1e4*price), history.ValMove{Instrument: "XYZ", Micros: new(micros), Price: new(price)}),
		}, nil, snapshotOf(t, "S1", 1, at("2022-02-25", 16, 5), 31000, held{"XYZ", micros, 40})), "api", dayRun{"2022-01-01", "2022-03-31"})
		in.Instruments = map[string]history.ValInstrument{
			put:   {ID: put, Kind: "option", Symbol: "XYZ   220218P00045000", Multiplier: 100, Expiration: "2022-02-18", PutCall: "PUT", Underlying: "XYZ", Strike: 45},
			"XYZ": {ID: "XYZ", Kind: "stock", Symbol: "XYZ"},
		}
		return in
	}
	for _, c := range []struct {
		what string
		in   *history.ValuationInput
	}{
		{"a buy of another quantity at the strike", input("Assigned", 7_000_000, 45)},
		{"a buy of the contracts' shares at another price", input("Assigned", 100_000_000, 41)},
		{"an Expired row, and a buy at the strike", input("Expired", 100_000_000, 45)},
	} {
		s := valued(t, c.in, "2022-02-15", "2022-02-25", at("2022-02-26", 12, 0), flat(map[string]float64{"XYZ": 40}))
		sameDays(t, c.what, s, map[string]string{
			"2022-02-15..2022-02-17": "missing back S1 unpriced", "2022-02-18..2022-02-24": "rebuilt back S1 one_sided", "2022-02-25": "exact at S1",
		})
	}
	in := input("Assigned", 100_000_000, 45)
	s := valued(t, in, "2022-02-15", "2022-02-25", at("2022-02-26", 12, 0), flat(map[string]float64{"XYZ": 40}))
	sameDays(t, "RM example 4", s, map[string]string{
		"2022-02-15..2022-02-17": "missing back S1 unpriced", "2022-02-18..2022-02-22": "missing assignment_unaligned",
		"2022-02-23..2022-02-24": "rebuilt back S1 one_sided", "2022-02-25": "exact at S1",
	})
	want := Reason{
		Code: "assignment_unaligned", IDs: []string{put, "XYZ"}, Refs: []string{"C2.10", "C2.11"},
		Text: "C2.10 ends " + put + " on 2022-02-18, and C2.11 trades 100 of XYZ at its strike on 2022-02-23, as an assignment or an exercise brings, " +
			"so that on the days between, the account holds neither (open question S4)",
	}
	if r := reasonOf(t, s, "2022-02-18", "assignment_unaligned"); !sameReason(r, want) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, want)
	}
}

// A sweep and its opposite booked a day apart leave the day between to
// neither path that has one side and not the other (D28, sweep_split): a
// sweep of 500.00 out on Monday and back on Tuesday, between anchors of
// Friday and Wednesday that agree, leaves Monday missing, and the other
// days rebuilt. A sweep whose opposite the store lacks is no pair, but a
// sweep that the store flags unpaired_sweep (D27): Tuesday's sweep back,
// alone between an anchor of Monday evening, after the sweep out, and
// Wednesday's, which agree with it and not without it, is settled, and
// Tuesday is rebuilt forward from Monday's anchor at 1,000.00.
func TestSweepSplit(t *testing.T) {
	t.Parallel()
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
			"the account's cash and the other does not, though where a swept balance sits is not known (open question S7)",
	}
	if r := reasonOf(t, s, "2026-05-04", "sweep_split"); !sameReason(r, want) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, want)
	}

	alone := back
	alone.PairKind, alone.PairRef, alone.PairAccountID, alone.Flags = "", "", 0, []string{"unpaired_sweep"}
	in = covering(inputOf([]history.ValRow{alone}, nil, snapshotOf(t, "S0", 1, at("2026-05-04", 16, 5), 50000),
		snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000)), "api", dayRun{"2026-04-20", "2026-05-31"})
	s = valued(t, in, "2026-05-04", "2026-05-06", at("2026-05-07", 12, 0), flat(nil))
	sameDays(t, "the opposite of a sweep that the store lacks", s, map[string]string{
		"2026-05-04": "exact at S0", "2026-05-05": "rebuilt forward S0", "2026-05-06": "exact at S1",
	})
	sameValues(t, "the opposite of a sweep that the store lacks", s, map[string]string{"2026-05-04": "500.00", "2026-05-05..2026-05-06": "1000.00"})
}

// Cash below 0 at the end of a day of a CASH account is noted, never a
// reason (D28, negative_cash): a buy on Monday before a deposit on Tuesday
// leaves Monday's cash at -100.00, noted, and a MARGIN account's at the same
// is not.
func TestNegativeCash(t *testing.T) {
	t.Parallel()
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
