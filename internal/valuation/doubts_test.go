package valuation

import (
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A row held out, which the store does not count, may count (D27): the
// days that it would enter, were it counted, by the path that gives them
// are missing, waiting_row, naming it. A History deposit of 500.00 on
// Monday, held out, before the first anchor, on Wednesday evening, breaks
// the path back to the days before Monday, and Monday and Tuesday, which it
// would not enter, are rebuilt; posted on Monday, the day of an anchor
// fetched at 16:05, inside its posting window, it may have been posted
// after the fetch, and so may enter every day of the anchor's paths, its
// own days among them. Inside a stretch whose snapshots agree,
// which counting it would leave 500.00 apart, it is settled as the store
// counts it, and no day is missing. Inside one that would agree either way,
// as of a deposit of a cent between anchors whose cash is their liquidation
// value less their positions' market values, a cent a position apart, it is
// not settled; but each day between the anchors has a path that it does not
// enter, the path forward from the first before its day and the path back
// from the second from its day on, which gives the day, one_sided.
func TestHeldOutDeposit(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-21", 12, 0)
	deposit := func(cents int64) history.ValRow {
		x := fileRow("C1.1", "2026-05-04", "2026-05-04", cents)
		x.Kind, x.Category, x.CountedWhy, x.Flags = "MoneyLink Deposit", "deposit", "held_out", []string{"held_out"}
		return x
	}
	s0 := snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000)
	s1 := snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000)
	want := Reason{
		Code: "waiting_row", Refs: []string{"C1.1"},
		Text: "C1.1, a row that does not count, is held out, since the API covers its days and no API row is it; it may count, " +
			"and no stretch whose snapshots agree shows whether it does",
	}
	in := covering(inputOf(nil, []history.ValRow{deposit(50000)}, s1), "api", dayRun{"2026-04-20", "2026-05-20"})
	s := valued(t, in, "2026-04-28", "2026-05-06", now, flat(nil))
	sameDays(t, "before the first anchor", s, map[string]string{
		"2026-04-28..2026-05-03": "missing waiting_row", "2026-05-04..2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
	})
	if r := reasonOf(t, s, "2026-05-03", "waiting_row"); !sameReason(r, want) {
		t.Errorf("before the first anchor: the reason is\n%+v, want\n%+v", r, want)
	}
	if is := s.Issues; len(is) != 1 || is[0].Code != "waiting_row" || is[0].Days != 6 ||
		is[0].Fix != "schwabtx edit C1.1 -link T… with the API row that is it, or -link none to count it from the file; schwabtx status -review lists it" {
		t.Errorf("before the first anchor: the issues are %+v", is)
	}

	// Posted on the day of an anchor fetched at 16:05, inside its posting
	// window, it may have been posted after the fetch, and so enter the
	// anchor's own days and those after them as well.
	in = covering(inputOf(nil, []history.ValRow{deposit(50000)}, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000)), "api",
		dayRun{"2026-04-20", "2026-05-20"})
	s = valued(t, in, "2026-05-01", "2026-05-06", now, flat(nil))
	sameDays(t, "on the day of an anchor fetched inside its posting window", s, map[string]string{"2026-05-01..2026-05-06": "missing waiting_row"})

	in = covering(inputOf(nil, []history.ValRow{deposit(50000)}, s0, s1), "api", dayRun{"2026-04-20", "2026-05-20"})
	s = valued(t, in, "2026-04-28", "2026-05-06", now, flat(nil))
	sameDays(t, "inside a stretch that agrees", s, map[string]string{
		"2026-04-28..2026-04-29": "rebuilt back S0 one_sided", "2026-04-30": "exact at S0", "2026-05-01..2026-05-05": "rebuilt forward S0",
		"2026-05-06": "exact at S1",
	})

	// A cent, between anchors whose cash is a cent a position off, which hold
	// a position each.
	liquid := func(v history.ValSnapshot) history.ValSnapshot {
		v.CashBalanceCents = nil
		delete(v.Figures, "cashBalance")
		return v
	}
	in = covering(inputOf(nil, []history.ValRow{deposit(1)},
		liquid(snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000, held{"AAA", 1_000_000, 10})),
		liquid(snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000, held{"AAA", 1_000_000, 10}))), "api", dayRun{"2026-04-20", "2026-05-20"})
	s = valued(t, in, "2026-04-28", "2026-05-06", now, flat(map[string]float64{"AAA": 10}))
	sameDays(t, "a cent inside a stretch that agrees either way", s, map[string]string{
		"2026-04-28..2026-04-29": "rebuilt back S0 one_sided", "2026-04-30": "exact at S0", "2026-05-01..2026-05-03": "rebuilt forward S0 one_sided",
		"2026-05-04..2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
	})
}

// A counted row that a flag or PENDING questions, and an uncounted row
// linked to an API row that does not count, is a doubt (D27, R3, R7): on
// the path back from an anchor after it, the days before it, which it
// enters, are missing for it, with the reason that names it and says what
// settles it; and inside a stretch whose snapshots agree, which would not
// were it taken otherwise, it is settled as the store counts it. Of each:
// a deposit flagged near_duplicate (doubtful_row), one that is PENDING
// (pending_row), a sweep without its opposite (sweep_unpaired), a
// MONEY_MARKET row of cash and no fund's shares (money_market_cash), a TD
// Ameritrade row whose description is a trade and that moved no shares
// (tda_trade), a History row linked to an API row that does not count
// (linked_api_uncounted), and a row of shares whose exports name two
// symbols (symbol_unsure). A doubt in an exact day's window, as a PENDING
// deposit posted after the anchor's fetch and booked that day, keeps the
// anchor from standing for it.
func TestDoubtfulRows(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-21", 12, 0)
	file := func(ref string, cents int64, moves ...history.ValMove) history.ValRow {
		return fileRow(ref, "2026-05-04", "2026-05-04", cents, moves...)
	}
	api := func(ref string, cents int64) history.ValRow {
		return apiRow(ref, "2026-05-04", at("2026-05-04", 10, 0), cents)
	}
	nearDuplicate := file("C1.1", 50000)
	nearDuplicate.Flags = []string{"near_duplicate"}
	pending := api("T1", 50000)
	pending.Status = "PENDING"
	sweep := api("T2", -50000)
	sweep.Kind, sweep.Flags = "JOURNAL", []string{"unpaired_sweep"}
	moneyMarket := api("T3", -50000)
	moneyMarket.Kind, moneyMarket.Flags = "MONEY_MARKET", []string{"awaits_probe"}
	tda := file("C1.2", -123400)
	tda.Description, tda.Flags = "TDA TRAN - Bought 100 (XYZ) @12.3400", []string{"tda_history"}
	linked := file("C1.3", 50000)
	linked.CountedWhy, linked.Flags = "linked", []string{"linked_api_uncounted"}
	unsure := file("C1.4", -10000, history.ValMove{Instrument: "AAA", Micros: new(int64(1_000_000)), Price: new(100.0)})
	unsure.Flags = []string{"symbol_unsure"}
	for _, c := range []struct {
		row     history.ValRow
		counted bool
		// moved is what the row moved, which the anchors after it hold.
		moved  holdings
		reason Reason
	}{
		{nearDuplicate, true, holdingsOf(50000), Reason{
			Code: "doubtful_row", Refs: []string{"C1.1"},
			Text: "C1.1 is flagged near_duplicate, so that whether it counts as it does is in doubt, and no stretch whose snapshots agree shows that it does: " +
				"schwabtx edit C1.1 -count no, if Schwab corrected it",
		}},
		{pending, true, holdingsOf(50000), Reason{
			Code: "pending_row", Refs: []string{"T1"},
			Text: "T1 is PENDING, so that Schwab may not have booked it, and no stretch whose snapshots agree shows that it did",
		}},
		{sweep, true, holdingsOf(-50000), Reason{
			Code: "sweep_unpaired", Refs: []string{"T2"},
			Text: "T2 is a sweep without its opposite, so that whether the cash it moved left the account's value is in doubt (S7), " +
				"and no stretch whose snapshots agree shows that it did",
		}},
		{moneyMarket, true, holdingsOf(-50000), Reason{
			Code: "money_market_cash", Refs: []string{"T3"},
			Text: "T3, a MONEY_MARKET row of cash and no fund's shares, may have moved as many shares of a money market fund (S8), " +
				"and no stretch whose snapshots agree shows that it did not",
		}},
		{tda, true, holdingsOf(-123400), Reason{
			Code: "tda_trade", Refs: []string{"C1.2"},
			Text: "C1.2, a row of TD Ameritrade's history whose description is a trade, moved no shares, so that the shares it traded " +
				"may be in no row of the store (S12), and no stretch whose snapshots agree shows that they are",
		}},
		{linked, false, holdings{}, Reason{
			Code: "linked_api_uncounted", Refs: []string{"C1.3"},
			Text: "C1.3, a row that does not count, is linked to an API row that does not count, so that neither counts; it may count, " +
				"and no stretch whose snapshots agree shows whether it does",
		}},
		{unsure, true, holdingsOf(-10000, "AAA", int64(1_000_000)), Reason{
			Code: "symbol_unsure", IDs: []string{"AAA"}, Refs: []string{"C1.4"},
			Text: "C1.4 is flagged symbol_unsure: History's exports name two symbols for it, so that which security it moved is in doubt, " +
				"and no stretch whose snapshots agree shows that it moved AAA",
		}},
	} {
		var rows, uncounted []history.ValRow
		if c.counted {
			rows = []history.ValRow{c.row}
		} else {
			uncounted = []history.ValRow{c.row}
		}
		// after is a snapshot fetched at at, after the row, which holds what
		// it moved.
		after := func(ref string, when time.Time) history.ValSnapshot {
			var positions []held
			if m := c.moved.micros["AAA"]; m != 0 {
				positions = append(positions, held{"AAA", m, 100})
			}
			return snapshotOf(t, ref, 1, when, 100000+c.moved.cash, positions...)
		}
		what := c.reason.Code + " on a path back"
		in := covering(inputOf(rows, uncounted, after("S1", at("2026-05-06", 16, 5))), "api", dayRun{"2026-04-20", "2026-05-20"})
		s := valued(t, in, "2026-04-28", "2026-05-06", now, flat(map[string]float64{"AAA": 100}))
		sameDays(t, what, s, map[string]string{
			"2026-04-28..2026-05-03": "missing " + c.reason.Code, "2026-05-04..2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
		})
		if r := reasonOf(t, s, "2026-05-03", c.reason.Code); !sameReason(r, c.reason) {
			t.Errorf("%s: the reason is\n%+v, want\n%+v", what, r, c.reason)
		}
		if len(s.Issues) != 1 || s.Issues[0].Fix == "none yet" {
			t.Errorf("%s: the issues are %+v, want one, with its fix", what, s.Issues)
		}

		what = c.reason.Code + " inside a stretch that agrees"
		in = covering(inputOf(rows, uncounted, snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000), after("S1", at("2026-05-06", 16, 5))),
			"api", dayRun{"2026-04-20", "2026-05-20"})
		s = valued(t, in, "2026-04-28", "2026-05-06", now, flat(map[string]float64{"AAA": 100}))
		sameDays(t, what, s, map[string]string{
			"2026-04-28..2026-04-29": "rebuilt back S0 one_sided", "2026-04-30": "exact at S0", "2026-05-01..2026-05-05": "rebuilt forward S0",
			"2026-05-06": "exact at S1",
		})
	}

	// A PENDING deposit posted at 18:00 on Monday, after Monday's anchor's
	// fetch, which an anchor at 00:05 on Tuesday holds.
	late := apiRow("T1", "2026-05-04", at("2026-05-04", 18, 0), 50000)
	late.Status = "PENDING"
	in := covering(inputOf([]history.ValRow{late}, nil, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000)), "api", dayRun{"2026-04-20", "2026-05-20"})
	s := valued(t, in, "2026-05-04", "2026-05-05", now, flat(nil))
	sameDays(t, "a doubt in an exact day's window", s, map[string]string{"2026-05-04..2026-05-05": "missing pending_row"})
	if d := dayOf(t, s, "2026-05-04"); d.Schwab == nil || d.Schwab.Snapshot != "S1" || d.Schwab.DiffCents != nil {
		t.Errorf("a doubt in an exact day's window: Schwab's figure is %+v, want S1's without a difference", d.Schwab)
	}
}

// A row that an anchor fetched inside its posting window places by
// assumption is a doubt (R4, posting_assumed), of the anchor: every path
// from it rests on it, its own days among them, and (a) of D19 does not
// confirm its window. A stretch from it whose snapshots agree settles it
// when its other anchor places every row with certainty, or the two
// anchors' rows are such that no other placement of them agrees. Interest
// "as of" Monday, posted at 08:00 on Tuesday, which History dates Tuesday,
// is assumed by an anchor at 00:05 on Tuesday, which takes it as posted
// after it, rightly, and so it is settled by a stretch to an anchor on
// Wednesday evening; alone, the anchor's days, Monday's, and the days of the
// paths from it are missing. A deposit on Monday, posted that day, is
// assumed by an anchor at 16:05 on Monday, which takes it as posted
// before it, rightly, settled by a stretch from Friday's anchor; were its
// amount not known, it might have been posted on either side of the fetch,
// and so it breaks every path from the anchor (unknown_row). Interest
// "as of" Monday, posted at 21:00 on Monday, which History dates Tuesday,
// is assumed alike by anchors at 00:05 and at 09:00 on Tuesday, which both
// take it as posted after them, wrongly: their stretch agrees, and settles
// nothing. An anchor at 00:05 on Monday, which stands for Friday to Sunday,
// assumes Monday's deposit; settled by a stretch from Thursday's anchor,
// with the weekend not covered, its weekend's window is unconfirmed: (a),
// which its fetch after the weekend's end would meet, does not confirm it.
func TestPostingAssumed(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-21", 12, 0)
	interest := fileRow("C1.1", "2026-05-04", "2026-05-05", 1234)
	interest.Kind, interest.Category = "Credit Interest", "interest"
	deposit := fileRow("C1.2", "2026-05-04", "2026-05-04", 50000)
	deposit.Kind, deposit.Category = "MoneyLink Deposit", "deposit"
	cover := func(in *history.ValuationInput) *history.ValuationInput {
		return covering(in, "api", dayRun{"2026-04-20", "2026-05-20"})
	}
	midnight := snapshotOf(t, "S1", 1, at("2026-05-05", 0, 5), 100000)
	s := valued(t, cover(inputOf([]history.ValRow{interest}, nil, midnight)), "2026-05-01", "2026-05-06", now, flat(nil))
	sameDays(t, "a 00:05 snapshot alone", s, map[string]string{"2026-05-01..2026-05-06": "missing posting_assumed"})
	want := Reason{
		Code: "posting_assumed", Refs: []string{"S1", "C1.1"},
		Text: "S1 was fetched inside the posting window of C1.1, which it takes as posted after its fetch by its posted date, " +
			"and no stretch whose snapshots agree shows that it was",
	}
	if r := reasonOf(t, s, "2026-05-04", "posting_assumed"); !sameReason(r, want) {
		t.Errorf("a 00:05 snapshot alone: the reason is\n%+v, want\n%+v", r, want)
	}
	s = valued(t, cover(inputOf([]history.ValRow{interest}, nil, midnight, snapshotOf(t, "S2", 1, at("2026-05-06", 16, 5), 101234))),
		"2026-05-01", "2026-05-06", now, flat(nil))
	sameDays(t, "a 00:05 snapshot and Wednesday's", s, map[string]string{
		"2026-05-01..2026-05-03": "rebuilt back S1 one_sided", "2026-05-04": "exact at S1", "2026-05-05": "rebuilt forward S1",
		"2026-05-06": "exact at S2",
	})

	evening := snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 150000)
	s = valued(t, cover(inputOf([]history.ValRow{deposit}, nil, evening)), "2026-05-01", "2026-05-06", now, flat(nil))
	sameDays(t, "a 16:05 snapshot alone", s, map[string]string{"2026-05-01..2026-05-06": "missing posting_assumed"})
	unknown := deposit
	unknown.AmountCents = nil
	s = valued(t, cover(inputOf([]history.ValRow{unknown}, nil, evening)), "2026-05-01", "2026-05-06", now, flat(nil))
	sameDays(t, "a row of unknown amount that a 16:05 snapshot places by assumption", s, map[string]string{"2026-05-01..2026-05-06": "missing unknown_row"})
	s = valued(t, cover(inputOf([]history.ValRow{deposit}, nil, snapshotOf(t, "S0", 1, at("2026-05-01", 16, 5), 100000), evening)),
		"2026-05-01", "2026-05-06", now, flat(nil))
	sameDays(t, "a 16:05 snapshot and Friday's", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S0", "2026-05-04": "exact at S1", "2026-05-05..2026-05-06": "rebuilt forward S1 one_sided",
	})

	// An anchor at 00:05 on Monday, which stands for Friday to Sunday and
	// assumes Monday's deposit, settled by a stretch from Thursday's anchor,
	// with Saturday and Sunday not covered: (a) would confirm its weekend's
	// window, and does not.
	monday := snapshotOf(t, "S1", 1, at("2026-05-04", 0, 5), 100000)
	in := covering(inputOf([]history.ValRow{deposit}, nil, snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000), monday), "api",
		dayRun{"2026-04-20", "2026-05-01"}, dayRun{"2026-05-04", "2026-05-20"})
	s = valued(t, in, "2026-04-30", "2026-05-03", now, flat(nil))
	sameDays(t, "a 00:05 snapshot on Monday", s, map[string]string{
		"2026-04-30": "exact at S0", "2026-05-01": "exact at S1", "2026-05-02..2026-05-03": "exact at S1 unconfirmed",
	})

	// The interest, posted at 21:00 on Monday, which both anchors hold.
	alike := []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-05-05", 0, 5), 101234), snapshotOf(t, "S2", 1, at("2026-05-05", 9, 0), 101234)}
	s = valued(t, cover(inputOf([]history.ValRow{interest}, nil, alike...)), "2026-05-01", "2026-05-06", now, flat(nil))
	sameDays(t, "two anchors that misplace one row alike", s, map[string]string{
		"2026-05-01..2026-05-03": "missing posting_assumed", "2026-05-04": "missing posting_assumed posting_assumed",
		"2026-05-05..2026-05-06": "missing posting_assumed",
	})
}

// A History row that ends an option, Expired, Assigned or Exercised, takes
// the sign that brings the contract's holding to 0 from its first opening
// row (D29): a call bought to open on Monday and written Expired +1 on its
// expiration, the Friday after, as History may write a long's, is taken
// as -1, so that the path back from an anchor after it holds the call from
// Monday to Thursday and none before. With no opening row, it takes the
// sign against what an anchor before its expiration holds of it: +1 held,
// -1. With neither, it keeps the sign written, and the days that it
// enters by their path are missing (option_end_sign, a doubt).
func TestOptionEndSign(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-21", 12, 0)
	const call = "XYZ260508C00050000"
	instruments := map[string]history.ValInstrument{
		call: {ID: call, Kind: "option", Symbol: "XYZ   260508C00050000", Multiplier: 100, Expiration: "2026-05-08", PutCall: "CALL", Underlying: "XYZ", Strike: 50},
	}
	open := apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -30000, history.ValMove{Instrument: call, Micros: new(int64(1_000_000)), Price: new(3.0), PositionEffect: "OPENING"})
	expired := fileRow("C1.1", "2026-05-08", "2026-05-08", 0, history.ValMove{Instrument: call, Micros: new(int64(1_000_000))})
	expired.Kind, expired.Category = "Expired", "other"
	option := func(v history.ValSnapshot, micros int64, price float64) history.ValSnapshot {
		v = snapshotOf(t, v.Ref, 1, v.FetchedAt, *v.CashBalanceCents, held{call, micros, price})
		return typed(v, call, "OPTION")
	}
	cover := func(in *history.ValuationInput) *history.ValuationInput {
		in = covering(in, "api", dayRun{"2026-04-20", "2026-05-20"})
		in.Instruments = instruments
		return in
	}
	after := snapshotOf(t, "S1", 1, at("2026-05-11", 16, 5), 70000)
	s := valued(t, cover(inputOf([]history.ValRow{open, expired}, nil, after)), "2026-05-01", "2026-05-11", now, nil)
	sameDays(t, "an Expired row of a long written +1", s, map[string]string{
		"2026-05-01..2026-05-03": "rebuilt back S1 one_sided", "2026-05-04..2026-05-07": "missing back S1 unpriced",
		"2026-05-08..2026-05-10": "rebuilt back S1 one_sided", "2026-05-11": "exact at S1",
	})
	if h := heldOn(dayOf(t, s, "2026-05-05"), call); h == nil || h.Micros != 1_000_000 {
		t.Errorf("an Expired row of a long written +1: 2026-05-05 holds %+v of the call, want 1", h)
	}

	before := option(snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000), 1_000_000, 300)
	s = valued(t, cover(inputOf([]history.ValRow{expired}, nil, before, snapshotOf(t, "S1", 1, at("2026-05-11", 16, 5), 100000))),
		"2026-04-30", "2026-05-11", now, nil)
	sameDays(t, "an Expired row written +1, of a call that an anchor holds", s, map[string]string{
		"2026-04-30": "exact at S0", "2026-05-01..2026-05-07": "missing forward S0 unpriced", "2026-05-08..2026-05-10": "rebuilt forward S0",
		"2026-05-11": "exact at S1",
	})

	s = valued(t, cover(inputOf([]history.ValRow{expired}, nil, snapshotOf(t, "S1", 1, at("2026-05-11", 16, 5), 100000))), "2026-05-01", "2026-05-11", now, nil)
	sameDays(t, "an Expired row that nothing settles", s, map[string]string{
		"2026-05-01..2026-05-07": "missing option_end_sign", "2026-05-08..2026-05-10": "rebuilt back S1 one_sided", "2026-05-11": "exact at S1",
	})
	want := Reason{
		Code: "option_end_sign", IDs: []string{call}, Refs: []string{"C1.1"},
		Text: "C1.1, a History Expired row, takes the sign that History wrote, which neither an opening row of the contract nor an anchor holding it " +
			"before its expiration settles (S3), and no stretch whose snapshots agree shows that it is right",
	}
	if r := reasonOf(t, s, "2026-05-07", "option_end_sign"); !sameReason(r, want) {
		t.Errorf("an Expired row that nothing settles: the reason is\n%+v, want\n%+v", r, want)
	}
}
