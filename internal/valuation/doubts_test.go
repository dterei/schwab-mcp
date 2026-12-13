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
// from the second from its day on, which gives the day, one_sided. So too of
// a History row held out of -0.0001 shares, which counted would leave the
// stretch 100 millionths apart, within the 50 of a counted History row of
// them and its own 50; and of a row held out of a share and an amount not
// known, which nothing settles. A row waiting for you, which more than one
// API row may be, is in doubt as one held out is.
func TestHeldOutDeposit(t *testing.T) {
	t.Parallel()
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
	in = covering(inputOf(nil, []history.ValRow{deposit(1)},
		liquid(snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000, held{"AAA", 1_000_000, 10})),
		liquid(snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000, held{"AAA", 1_000_000, 10}))), "api", dayRun{"2026-04-20", "2026-05-20"})
	s = valued(t, in, "2026-04-28", "2026-05-06", now, flat(map[string]float64{"AAA": 10}))
	sameDays(t, "a cent inside a stretch that agrees either way", s, map[string]string{
		"2026-04-28..2026-04-29": "rebuilt back S0 one_sided", "2026-04-30": "exact at S0", "2026-05-01..2026-05-03": "rebuilt forward S0 one_sided",
		"2026-05-04..2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
	})

	// A counted History buy of a share on Friday, and a History row held out
	// on Monday of -0.0001 of it; and a row held out of a share whose amount
	// is not known.
	bought := fileRow("C1.2", "2026-05-01", "2026-05-01", -1000, history.ValMove{Instrument: "AAA", Micros: new(int64(1_000_000)), Price: new(10.0)})
	dust := deposit(0)
	dust.Moves = []history.ValMove{{Instrument: "AAA", Micros: new(int64(-100))}}
	unknown := deposit(0)
	unknown.AmountCents, unknown.Moves = nil, []history.ValMove{{Instrument: "AAA", Micros: new(int64(1_000_000))}}
	for _, c := range []struct {
		what       string
		row        history.ValRow
		rows       []history.ValRow
		held, cash int64
	}{
		{"a History row of -0.0001 shares inside a stretch that agrees either way", dust, []history.ValRow{bought}, 1_000_000, 99000},
		{"a row of a share and an amount not known inside a stretch that agrees", unknown, nil, 0, 100000},
	} {
		var positions []held
		if c.held != 0 {
			positions = append(positions, held{"AAA", c.held, 10})
		}
		in = covering(inputOf(c.rows, []history.ValRow{c.row}, s0, snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), c.cash, positions...)),
			"api", dayRun{"2026-04-20", "2026-05-20"})
		s = valued(t, in, "2026-04-30", "2026-05-06", now, flat(map[string]float64{"AAA": 10}))
		sameDays(t, c.what, s, map[string]string{
			"2026-04-30": "exact at S0", "2026-05-01..2026-05-03": "rebuilt forward S0 one_sided", "2026-05-04..2026-05-05": "rebuilt back S1 one_sided",
			"2026-05-06": "exact at S1",
		})
	}

	uncertain := deposit(50000)
	uncertain.CountedWhy, uncertain.Flags = "uncertain", []string{"uncertain"}
	s = valued(t, covering(inputOf(nil, []history.ValRow{uncertain}, s1), "api", dayRun{"2026-04-20", "2026-05-20"}), "2026-04-28", "2026-05-06", now, flat(nil))
	sameDays(t, "a row waiting for you", s, map[string]string{
		"2026-04-28..2026-05-03": "missing waiting_row", "2026-05-04..2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
	})
	want.Text = "C1.1, a row that does not count, waits for you, since more than one API row may be it; it may count, " +
		"and no stretch whose snapshots agree shows whether it does"
	if r := reasonOf(t, s, "2026-05-03", "waiting_row"); !sameReason(r, want) {
		t.Errorf("a row waiting for you: the reason is\n%+v, want\n%+v", r, want)
	}
}

// liquid returns v without Schwab's cashBalance, so that its anchor's cash
// is its liquidation value less its positions' market values, a cent a
// position off.
func liquid(v history.ValSnapshot) history.ValSnapshot {
	v.CashBalanceCents = nil
	delete(v.Figures, "cashBalance")
	return v
}

// A counted row that a flag or PENDING questions, and an uncounted row
// linked to an API row that does not count, is a doubt (D27, R3, R7): on
// the path back from an anchor after it, the days before it, which it
// enters, are missing for it, with the reason that names it and says what
// settles it; and inside a stretch whose snapshots agree, which would not
// were it taken otherwise, it is settled as the store counts it. Of each:
// a deposit flagged near_duplicate (doubtful_row), one that is PENDING
// (pending_row), a sweep without its opposite (sweep_unpaired), a
// MONEY_MARKET row of cash and no fund's shares, whatever category you set
// (money_market_cash), a TD Ameritrade row whose description is a trade and
// that moved no shares (tda_trade), a History row linked to an API row
// that does not count (linked_api_uncounted), and a row of shares whose
// exports name two symbols (symbol_unsure). A doubt in an exact day's
// window, as a PENDING deposit posted after the anchor's fetch and booked
// that day, keeps the anchor from standing for it. A doubt that moves what
// no tolerance holds, a TD Ameritrade trade, posted after the last anchor
// of a stretch that agrees, is in no stretch, and leaves the days that the
// path forward from that anchor gives missing; and a History row of 0.0000
// shares and no cash, flagged near_duplicate, moved nothing and is no
// doubt.
func TestDoubtfulRows(t *testing.T) {
	t.Parallel()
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
	// As the store gives it once you set its category, which answers
	// nothing that S8 asks.
	moneyMarket.Kind, moneyMarket.Category, moneyMarket.Rule = "MONEY_MARKET", "withdrawal", "user"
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
			Text: "T2 is a sweep without its opposite, so that whether the cash it moved left the account's value is in doubt (open question S7), " +
				"and no stretch whose snapshots agree shows that it did",
		}},
		{moneyMarket, true, holdingsOf(-50000), Reason{
			Code: "money_market_cash", Refs: []string{"T3"},
			Text: "T3, a MONEY_MARKET row of cash and no fund's shares, may have moved as many shares of a money market fund (open question S8), " +
				"and no stretch whose snapshots agree shows that it did not",
		}},
		{tda, true, holdingsOf(-123400), Reason{
			Code: "tda_trade", Refs: []string{"C1.2"},
			Text: "C1.2, a row of TD Ameritrade's history whose description is a trade, moved no shares, so that the shares it traded " +
				"may be in no row of the store (open question S12), and no stretch whose snapshots agree shows that they are",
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

	// A doubt that moves what no tolerance holds, posted after the last
	// anchor of a stretch that agrees, which no stretch holds; and a History
	// row of 0.0000 shares and no cash flagged near_duplicate, which moved
	// nothing.
	tdaLate := fileRow("C1.2", "2026-05-07", "2026-05-07", -123400)
	tdaLate.Description, tdaLate.Flags = "TDA TRAN - Bought 100 (XYZ) @12.3400", []string{"tda_history"}
	in = covering(inputOf([]history.ValRow{tdaLate}, nil, snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000),
		snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000)), "api", dayRun{"2026-04-20", "2026-05-20"})
	s = valued(t, in, "2026-04-30", "2026-05-08", now, flat(nil))
	sameDays(t, "a TD Ameritrade trade after the last anchor", s, map[string]string{
		"2026-04-30": "exact at S0", "2026-05-01..2026-05-05": "rebuilt forward S0", "2026-05-06": "exact at S1", "2026-05-07..2026-05-08": "missing tda_trade",
	})
	nothing := file("C1.5", 0, history.ValMove{Instrument: "AAA", Micros: new(int64(0))})
	nothing.Flags = []string{"near_duplicate"}
	in = covering(inputOf([]history.ValRow{nothing}, nil, snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000)), "api", dayRun{"2026-04-20", "2026-05-20"})
	s = valued(t, in, "2026-04-28", "2026-05-06", now, flat(nil))
	sameDays(t, "a near duplicate of 0.0000 shares and no cash", s, map[string]string{
		"2026-04-28..2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
	})
}

// Doubts of one stretch are settled together (D27): a stretch whose
// snapshots agree with the rows as the store counts them settles a doubt
// only when they agree with no other counting of it, alone or with the
// stretch's other doubts. Each pair here, between anchors of Thursday
// 2026-04-30 and of the Wednesday or Thursday after that agree, would leave
// the stretch agreeing taken the other way too, and so settles nothing:
// the days that each enters by one path take the other, and those that
// both paths cross are missing. A sweep of 500.00 out on Friday and back on
// Monday, which the store does not pair, as it pairs sweeps a day apart; a
// MONEY_MARKET row of 500.00 out on Monday and one in on Wednesday, the
// purchase of a money market fund and its sale (S8); and a counted deposit
// of 500.00 on Monday flagged near_duplicate and one held out on Tuesday.
func TestOffsettingDoubts(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-21", 12, 0)
	api := func(ref string, day nytime.Date, cents int64, kind string, flags ...string) history.ValRow {
		x := apiRow(ref, day, at(day, 10, 0), cents)
		x.Kind, x.Flags = kind, flags
		return x
	}
	duplicate := fileRow("C1.1", "2026-05-04", "2026-05-04", 50000)
	duplicate.Kind, duplicate.Category, duplicate.Flags = "MoneyLink Deposit", "deposit", []string{"near_duplicate"}
	heldOut := fileRow("C1.2", "2026-05-05", "2026-05-05", 50000)
	heldOut.Kind, heldOut.Category, heldOut.CountedWhy, heldOut.Flags = "MoneyLink Deposit", "deposit", "held_out", []string{"held_out"}
	for _, c := range []struct {
		what            string
		rows, uncounted []history.ValRow
		last            history.ValSnapshot
		want            map[string]string
	}{
		{
			what: "a sweep out on Friday and back on Monday",
			rows: []history.ValRow{api("T1", "2026-05-01", -50000, "JOURNAL", "unpaired_sweep"), api("T2", "2026-05-04", 50000, "JOURNAL", "unpaired_sweep")},
			last: snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 100000),
			want: map[string]string{
				"2026-04-30": "exact at S0", "2026-05-01..2026-05-03": "missing sweep_unpaired sweep_unpaired",
				"2026-05-04..2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
			},
		},
		{
			what: "a money market fund bought on Monday and sold on Wednesday",
			rows: []history.ValRow{api("T1", "2026-05-04", -50000, "MONEY_MARKET"), api("T2", "2026-05-06", 50000, "MONEY_MARKET")},
			last: snapshotOf(t, "S1", 1, at("2026-05-07", 16, 5), 100000),
			want: map[string]string{
				"2026-04-30": "exact at S0", "2026-05-01..2026-05-03": "rebuilt forward S0 one_sided",
				"2026-05-04..2026-05-05": "missing money_market_cash money_market_cash", "2026-05-06": "rebuilt back S1 one_sided", "2026-05-07": "exact at S1",
			},
		},
		{
			what: "a deposit flagged near_duplicate and one held out", rows: []history.ValRow{duplicate}, uncounted: []history.ValRow{heldOut},
			last: snapshotOf(t, "S1", 1, at("2026-05-06", 16, 5), 150000),
			want: map[string]string{
				"2026-04-30": "exact at S0", "2026-05-01..2026-05-03": "rebuilt forward S0 one_sided", "2026-05-04": "missing doubtful_row waiting_row",
				"2026-05-05": "rebuilt back S1 one_sided", "2026-05-06": "exact at S1",
			},
		},
	} {
		in := covering(inputOf(c.rows, c.uncounted, snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000), c.last), "api", dayRun{"2026-04-20", "2026-05-20"})
		s := valued(t, in, "2026-04-30", c.last.MarketDate, now, flat(nil))
		sameDays(t, c.what, s, c.want)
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
// Of anchors of Friday and Monday at 16:05 whose cash is their liquidation
// value less their positions' market values, a stretch within 2 cents, a
// deposit of 2 cents on Monday that Monday's anchor takes as posted before
// it, though its cash lacks it, would agree posted after, and is not
// settled; one of an anchor that holds 2 cents more than it explains is.
// Nor is a History row of 0.0001 shares that Monday's anchor holds, which
// posted after it would leave the stretch 100 millionths apart, within the
// 50 of the row and 50 more of it taken otherwise. A dividend "as of"
// Monday, posted on Tuesday, is assumed alike, and rightly, by anchors at
// 16:05 on Monday and at 00:05 on Tuesday: a stretch to an anchor outside
// its window settles the doubt of the nearer one, and then their own
// stretch the other's, whether that anchor is Friday's, before them, or
// Wednesday's, after them, so that every day has a path.
func TestPostingAssumed(t *testing.T) {
	t.Parallel()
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

	// A deposit of 2 cents on Monday, between anchors whose cash is a cent a
	// position off, which hold a position each.
	cents := fileRow("C1.3", "2026-05-04", "2026-05-04", 2)
	cents.Kind, cents.Category = "MoneyLink Deposit", "deposit"
	friday := liquid(snapshotOf(t, "S0", 1, at("2026-05-01", 16, 5), 100000, held{"AAA", 1_000_000, 10}))
	for _, c := range []struct {
		what string
		cash int64
		want map[string]string
	}{
		{"an anchor that lacks a deposit of 2 cents that it takes as posted before it", 100000, map[string]string{
			"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-06": "missing posting_assumed",
		}},
		{"an anchor that holds 2 cents more than a deposit that it takes as posted before it explains", 100004, map[string]string{
			"2026-05-01..2026-05-03": "exact at S0", "2026-05-04": "exact at S1", "2026-05-05..2026-05-06": "rebuilt forward S1 one_sided",
		}},
	} {
		in := cover(inputOf([]history.ValRow{cents}, nil, friday, liquid(snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), c.cash, held{"AAA", 1_000_000, 10}))))
		s = valued(t, in, "2026-05-01", "2026-05-06", now, flat(map[string]float64{"AAA": 10}))
		sameDays(t, c.what, s, c.want)
	}
	share := fileRow("C1.4", "2026-05-04", "2026-05-04", 0, history.ValMove{Instrument: "AAA", Micros: new(int64(100))})
	share.Kind, share.Category = "Journal", "journal"
	in = cover(inputOf([]history.ValRow{share}, nil, snapshotOf(t, "S0", 1, at("2026-05-01", 16, 5), 100000, held{"AAA", 1_000_000, 10}),
		snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000, held{"AAA", 1_000_100, 10})))
	s = valued(t, in, "2026-05-01", "2026-05-06", now, flat(map[string]float64{"AAA": 10}))
	sameDays(t, "a History row of 0.0001 shares that an anchor takes as posted before it", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-06": "missing posting_assumed",
	})

	// A dividend "as of" Monday, posted on Tuesday, which anchors at 16:05
	// on Monday and at 00:05 on Tuesday both take, rightly, as posted after
	// them: an anchor outside its window, Friday's before them or
	// Wednesday's after them, settles one, and then their own stretch the
	// other, whichever side of them it is on.
	dividend := fileRow("C1.5", "2026-05-04", "2026-05-05", 1234)
	dividend.Kind, dividend.Category = "Qualified Dividend", "dividend"
	monday, tuesday := snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000), snapshotOf(t, "S2", 1, at("2026-05-05", 0, 5), 100000)
	for _, c := range []struct {
		what string
		snap []history.ValSnapshot
		want map[string]string
	}{
		{"two anchors inside a row's window, and Friday's before them", []history.ValSnapshot{
			snapshotOf(t, "S0", 1, at("2026-05-01", 16, 5), 100000), monday, tuesday,
		}, map[string]string{
			"2026-04-30": "rebuilt back S0 one_sided", "2026-05-01..2026-05-03": "exact at S0", "2026-05-04": "exact at S1",
			"2026-05-05..2026-05-07": "rebuilt forward S2 one_sided",
		}},
		{"two anchors inside a row's window, and Wednesday's after them", []history.ValSnapshot{
			monday, tuesday, snapshotOf(t, "S3", 1, at("2026-05-06", 16, 5), 101234),
		}, map[string]string{
			"2026-04-30..2026-05-03": "rebuilt back S1 one_sided", "2026-05-04": "exact at S1", "2026-05-05": "rebuilt forward S2",
			"2026-05-06": "exact at S3", "2026-05-07": "rebuilt forward S3 one_sided",
		}},
	} {
		s = valued(t, cover(inputOf([]history.ValRow{dividend}, nil, c.snap...)), "2026-04-30", "2026-05-07", now, flat(nil))
		sameDays(t, c.what, s, c.want)
	}
}

// A History row that ends an option, Expired, Assigned or Exercised, takes
// the sign that brings the contract's holding to 0 from its first opening
// row (D29): a call bought to open on Monday and written Expired +1 on its
// expiration, the Friday after, as History may write a long's, is taken as
// -1, so that the path back from an anchor after it holds the call from
// Monday to Thursday and none before; so too when History's Buy to Open,
// which no flag marks, opens it; and so too when its amount is not known:
// it breaks the paths that it enters, and the path back from the anchor
// after it gives the days from Friday on, where taken as written it would
// hold the call short before Monday's buy to open, as a row of its end
// missing would leave it (option_without_end, R2). With no opening row, it
// takes the sign against what an anchor before its expiration holds of it:
// +1 held, -1. With neither, it keeps the sign written, and the days that
// it enters by their path are missing (option_end_sign, a doubt): an anchor
// before the expiration that holds none of it, or one after the expiration
// that holds it, settles nothing.
func TestOptionEndSign(t *testing.T) {
	t.Parallel()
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
	unknown := expired
	unknown.AmountCents = nil
	s = valued(t, cover(inputOf([]history.ValRow{open, unknown}, nil, snapshotOf(t, "S0", 1, at("2026-05-01", 16, 5), 100000), after)),
		"2026-05-01", "2026-05-11", now, nil)
	sameDays(t, "an Expired row of a long written +1, of an amount not known", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S0", "2026-05-04..2026-05-07": "missing forward S0 unpriced",
		"2026-05-08..2026-05-10": "rebuilt back S1 one_sided", "2026-05-11": "exact at S1",
	})
	buyToOpen := fileRow("C1.2", "2026-05-04", "2026-05-04", -30000, history.ValMove{Instrument: call, Micros: new(int64(1_000_000)), Price: new(3.0)})
	buyToOpen.Kind = "Buy to Open"
	s = valued(t, cover(inputOf([]history.ValRow{buyToOpen, expired}, nil, after)), "2026-05-01", "2026-05-11", now, nil)
	sameDays(t, "an Expired row of a long written +1, opened by History's Buy to Open", s, map[string]string{
		"2026-05-01..2026-05-03": "rebuilt back S1 one_sided", "2026-05-04..2026-05-07": "missing back S1 unpriced",
		"2026-05-08..2026-05-10": "rebuilt back S1 one_sided", "2026-05-11": "exact at S1",
	})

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
			"before its expiration settles (open question S3), and no stretch whose snapshots agree shows that it is right",
	}
	if r := reasonOf(t, s, "2026-05-07", "option_end_sign"); !sameReason(r, want) {
		t.Errorf("an Expired row that nothing settles: the reason is\n%+v, want\n%+v", r, want)
	}

	// An anchor that holds none of the call before its expiration, and one
	// that holds it after its expiration, before an Expired row of the day
	// after it, settle nothing.
	s = valued(t, cover(inputOf([]history.ValRow{expired}, nil, snapshotOf(t, "S0", 1, at("2026-04-30", 16, 5), 100000))), "2026-04-30", "2026-05-11", now, nil)
	sameDays(t, "an Expired row after an anchor that holds none of it", s, map[string]string{
		"2026-04-30": "exact at S0", "2026-05-01..2026-05-07": "rebuilt forward S0 one_sided", "2026-05-08..2026-05-11": "missing option_end_sign",
	})
	late := expired
	late.Day, late.PostedDay = "2026-05-12", "2026-05-12"
	s = valued(t, cover(inputOf([]history.ValRow{late}, nil, option(snapshotOf(t, "S1", 1, at("2026-05-11", 16, 5), 100000), 1_000_000, 1))),
		"2026-05-11", "2026-05-13", now, nil)
	sameDays(t, "an Expired row after an anchor after the expiration", s, map[string]string{
		"2026-05-11": "exact at S1", "2026-05-12..2026-05-13": "missing option_end_sign",
	})
}
