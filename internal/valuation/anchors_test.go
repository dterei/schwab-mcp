package valuation

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// demoSnapshots returns the demo store's first snapshot of each account as
// its ValuationInput reads them (internal/history's portableDemo records
// the fixtures' accounts, internal/schwab/schwabtest/testdata/accounts.json,
// as fetched at 2026-11-06 21:05 UTC, 16:05 New York; these figures were
// read from a copy of it with Store.ValuationInput):
//
//   - S1, of ...135 (account 2, accounts.json:3-157): VTI 12 at 3,748.92,
//     AAPL 2.1788 at 495.70, 00507V109 10 at 0.00 and SWVXX 1,220.89 at
//     1,220.89; current liquidationValue 6,997.68, cashBalance 1,532.17,
//     longMarketValue 4,244.62 and mutualFundValue 1,220.89;
//   - S2, of ...398 (account 1, :160-302): the put XYZ 260619P00045000
//     short 2 at -310.00 and META 1 at 603.40; liquidationValue 5,503.84,
//     cashBalance 5,210.44, longMarketValue 603.40 and
//     shortOptionMarketValue -310.00;
//   - S3, of ...783 (account 3, :305-374): no position, and of its current
//     balances no liquidationValue, cashBalance or holding figure.
func demoSnapshots() []history.ValSnapshot {
	at := time.Date(2026, time.November, 6, 21, 5, 0, 0, time.UTC)
	quantity := func(long, short int64) (*int64, *int64) { return new(long), new(short) }
	position := func(id, symbol, asset string, long, short int64, value float64) history.ValPosition {
		p := history.ValPosition{Instrument: id, Symbol: symbol, AssetType: asset, MarketValue: new(value)}
		p.LongMicros, p.ShortMicros = quantity(long, short)
		p.PrevLongMicros, p.PrevShortMicros = quantity(long, short)
		return p
	}
	figures := func(pairs ...any) map[string]*int64 {
		m := map[string]*int64{}
		for i := 0; i < len(pairs); i += 2 {
			m[pairs[i].(string)] = new(int64(pairs[i+1].(int)))
		}
		return m
	}
	return []history.ValSnapshot{
		{
			Ref: "S1", AccountID: 2, FetchedAt: at, MarketDate: "2026-11-06",
			LiquidationCents: new(int64(699768)), InitialCents: new(int64(697501)), CashBalanceCents: new(int64(153217)),
			Figures: figures("accruedInterest", 0, "bondValue", 0, "cashBalance", 153217, "liquidationValue", 699768,
				"longMarketValue", 424462, "longOptionMarketValue", 0, "moneyMarketFund", 0, "mutualFundValue", 122089,
				"savings", 0, "shortMarketValue", 0, "shortOptionMarketValue", 0),
			Positions: []history.ValPosition{
				position("VTI", "VTI", "COLLECTIVE_INVESTMENT", 12_000_000, 0, 3748.92),
				position("AAPL", "AAPL", "EQUITY", 2_178_800, 0, 495.7),
				position("00507V109", "00507V109", "EQUITY", 10_000_000, 0, 0),
				position("SWVXX", "SWVXX", "MUTUAL_FUND", 1_220_890_000, 0, 1220.89),
			},
		},
		{
			Ref: "S2", AccountID: 1, FetchedAt: at, MarketDate: "2026-11-06",
			LiquidationCents: new(int64(550384)), InitialCents: new(int64(550063)), CashBalanceCents: new(int64(521044)),
			Figures: figures("accruedInterest", 0, "bondValue", 0, "cashBalance", 521044, "liquidationValue", 550384,
				"longMarketValue", 60340, "longOptionMarketValue", 0, "marginBalance", 0, "moneyMarketFund", 0,
				"mutualFundValue", 0, "savings", 0, "shortBalance", 0, "shortMarketValue", 0, "shortOptionMarketValue", -31000),
			Positions: []history.ValPosition{
				position("XYZ260619P00045000", "XYZ   260619P00045000", "OPTION", 0, 2_000_000, -310),
				position("META", "META", "EQUITY", 1_000_000, 0, 603.4),
			},
		},
		{
			Ref: "S3", AccountID: 3, FetchedAt: at, MarketDate: "2026-11-06", InitialCents: new(int64(485550)),
			Figures: figures("availableFunds", 435500, "buyingPower", 871000, "equity", 486812, "longMarginValue", 99787,
				"maintenanceRequirement", 29936, "marginBalance", 0, "shortBalance", 0, "sma", 435500),
		},
	}
}

// A snapshot anchors its account when it proves itself (A1-A6). The demo
// store's S1 and S2 are admitted, their positions confirmed by Schwab's
// holding figures (5,465.51 = 4,244.62 + 1,220.89; 293.40 = 603.40 -
// 310.00), with the cash of their cashBalance, 1,532.17 and 5,210.44,
// which is their liquidation values less their positions' market values,
// and their holdings by id, the put short at -2; S3, which
// has no current liquidation value and nothing to check positions against,
// is refused. S1 without its AAPL is refused, naming both sums. A
// cashBalance within a cent a position of the liquidation value less the
// market values is the cash, and one further off is not: the cash is then
// the liquidation value less the market values, noted with both. So is a
// margin account's whose cashBalance reads 0 while marginBalance and
// shortBalance hold the cash. Positions that share an id sum, long less
// short. One taken in session is admitted for the session under way; one
// with a position unread, or with none of Schwab's holding figures sent
// and its liquidation value less cashBalance, savings and moneyMarketFund
// short of its positions, or taken before the calendar, is refused. Two
// snapshots of one instant that agree are both admitted, and two that do
// not are both refused.
//
// Each rule holds in each of its parts: a snapshot flagged
// no_account_number is refused (A1); so is one with a position of no short
// quantity, of no market value, of no instrument, or with what the store
// could not read (A3). Of two positions, market values 2 cents from
// longMarketValue are admitted and 3 are refused (A4), as are a
// liquidation value 2 and 3 cents from the fallback's sum; a money market
// fund's position is admitted whether longMarketValue counts it or
// moneyMarketFund holds it, and moneyMarketFund enters the fallback, whose
// cash is then the liquidation value less the market values; a holding
// figure of no number leaves the positions unchecked. Two snapshots of one
// instant that hold the same, of which one is refused, are both refused
// (A5).
func TestAnchorAdmission(t *testing.T) {
	t.Parallel()
	demo := demoSnapshots()
	as := accounts(t, inputOf(nil, nil, demo...))
	s1, s2, s3 := anchorOf(t, as[2], "S1"), anchorOf(t, as[1], "S2"), anchorOf(t, as[3], "S3")
	for _, c := range []struct {
		a    *anchor
		cash int64
		held holdings
	}{
		{s1, 153217, holdingsOf(153217, "VTI", int64(12_000_000), "AAPL", int64(2_178_800), "00507V109", int64(10_000_000),
			"SWVXX", int64(1_220_890_000))},
		{s2, 521044, holdingsOf(521044, "XYZ260619P00045000", int64(-2_000_000), "META", int64(1_000_000))},
	} {
		if !c.a.Admitted || c.a.CashCents != c.cash || c.a.CashFrom != cashFromBalance || !c.a.held.equal(c.held) ||
			c.a.MarketDate != "2026-11-06" || c.a.InSession || len(c.a.Notes) > 0 {
			t.Errorf("%s: %+v, holding %+v; want admitted with cash %d from its cashBalance, holding %+v", c.a.Snapshot, c.a.Anchor, c.a.held, c.cash, c.held)
		}
	}
	if s3.Admitted || !slices.Equal(codes(s3.Refused), []string{"no_liquidation_value", "positions_unchecked"}) {
		t.Errorf("S3: %+v, want refused: no_liquidation_value, positions_unchecked", s3.Anchor)
	}

	// admitted returns the anchor of v alone.
	admitted := func(v history.ValSnapshot) *anchor {
		t.Helper()
		return anchorOf(t, accounts(t, inputOf(nil, nil, v))[v.AccountID], v.Ref)
	}
	noAAPL := demo[0]
	noAAPL.Positions = slices.Delete(slices.Clone(noAAPL.Positions), 1, 2)
	if a := admitted(noAAPL); a.Admitted || !slices.Equal(codes(a.Refused), []string{"positions_incomplete"}) ||
		!strings.Contains(a.Refused[0].Text, "4969.81") || !strings.Contains(a.Refused[0].Text, "5465.51") {
		t.Errorf("S1 without AAPL: %+v, want refused positions_incomplete, with 4969.81 and 5465.51", a.Anchor)
	}
	for _, c := range []struct {
		balance, cash int64
		from          string
	}{
		{153217 + 4, 153217 + 4, cashFromBalance},
		{153217 - 4, 153217 - 4, cashFromBalance},
		{153217 + 5, 153217, cashFromLiquidation},
	} {
		v := demo[0]
		v.CashBalanceCents = new(c.balance)
		a := admitted(v)
		noted := slices.Equal(codes(a.Notes), []string{"cash_from_liquidation"})
		if !a.Admitted || a.CashCents != c.cash || a.held.cash != c.cash || a.CashFrom != c.from || noted != (c.from == cashFromLiquidation) ||
			noted && (!strings.Contains(a.Notes[0].Text, "1532.17") || !strings.Contains(a.Notes[0].Text, formatCents(c.balance))) {
			t.Errorf("S1 with a cashBalance of %d: %+v, want cash %d from %s", c.balance, a.Anchor, c.cash, c.from)
		}
	}

	at := nyAt(t, "2026-11-06", 16, 5)
	margin := snapshotOf(t, "S4", 4, at, 0, held{"META", 1_000_000, 603.40}, held{"XYZ", -10_000_000, 50})
	margin.LiquidationCents = new(int64(700000))
	margin.Figures["liquidationValue"] = margin.LiquidationCents
	margin.Figures["marginBalance"], margin.Figures["shortBalance"] = new(int64(189660)), new(int64(500000))
	if a := admitted(margin); !a.Admitted || a.CashCents != 689660 || a.CashFrom != cashFromLiquidation ||
		!slices.Equal(codes(a.Notes), []string{"cash_from_liquidation"}) || !strings.Contains(a.Notes[0].Text, "6896.60") ||
		!a.held.equal(holdingsOf(689660, "META", int64(1_000_000), "XYZ", int64(-10_000_000))) {
		t.Errorf("a margin account's answer: %+v, holding %+v; want cash 6896.60 from its liquidation value, noted", a.Anchor, a.held)
	}

	shared := snapshotOf(t, "S5", 5, at, 100000, held{"AAPL", 2_178_800, 227.51}, held{"AAPL", -1_000_000, 227.51})
	shared.Positions[1].Symbol = "037833100"
	if a := admitted(shared); !a.Admitted || !a.held.equal(holdingsOf(100000, "AAPL", int64(1_178_800))) {
		t.Errorf("two positions of AAPL: %+v, holding %+v; want AAPL 1.1788", a.Anchor, a.held)
	}

	during := snapshotOf(t, "S6", 6, nyAt(t, "2026-11-09", 11, 0), 100000, held{"META", 1_000_000, 600})
	if a := admitted(during); !a.Admitted || !a.InSession || a.MarketDate != "2026-11-09" || during.MarketDate != "2026-11-06" {
		t.Errorf("in session: %+v, want admitted in the session of 2026-11-09", a.Anchor)
	}

	unread := snapshotOf(t, "S7", 7, at, 100000, held{"META", 1_000_000, 603.40})
	unread.Positions[0].LongMicros = nil
	if a := admitted(unread); a.Admitted || !slices.Equal(codes(a.Refused), []string{"position_unread"}) ||
		!slices.Equal(a.Refused[0].IDs, []string{"META"}) {
		t.Errorf("a position of no quantity: %+v, want refused position_unread", a.Anchor)
	}

	figureless := snapshotOf(t, "S8", 8, at, 100000, held{"META", 1_000_000, 603.40})
	for _, name := range holdingFigures {
		delete(figureless.Figures, name)
	}
	if a := admitted(figureless); !a.Admitted {
		t.Errorf("no holding figures, and liquidationValue less cashBalance the positions': %+v, want admitted", a.Anchor)
	}
	figureless.Figures["savings"] = new(int64(5000))
	if a := admitted(figureless); a.Admitted || !slices.Equal(codes(a.Refused), []string{"positions_incomplete"}) {
		t.Errorf("no holding figures, and savings of 50.00 besides: %+v, want refused positions_incomplete", a.Anchor)
	}

	old := snapshotOf(t, "S9", 9, at, 100000)
	old.MarketDate, old.InSessionDate = "", ""
	if a := admitted(old); a.Admitted || !slices.Equal(codes(a.Refused), []string{"before_calendar"}) {
		t.Errorf("before the calendar: %+v, want refused before_calendar", a.Anchor)
	}

	twin := func(ref string, cash int64) history.ValSnapshot {
		v := snapshotOf(t, ref, 10, at, cash, held{"META", 1_000_000, 603.40})
		v.Flags = []string{"snapshot_conflict"}
		return v
	}
	same := accounts(t, inputOf(nil, nil, twin("S10", 100000), twin("S11", 100000)))[10]
	differ := accounts(t, inputOf(nil, nil, twin("S10", 100000), twin("S11", 100001)))[10]
	for _, ref := range []string{"S10", "S11"} {
		if a := anchorOf(t, same, ref); !a.Admitted {
			t.Errorf("%s, of an instant whose snapshots agree: %+v, want admitted", ref, a.Anchor)
		}
		if a := anchorOf(t, differ, ref); a.Admitted || !slices.Equal(codes(a.Refused), []string{"conflict"}) ||
			!slices.Equal(a.Refused[0].Refs, []string{"S10", "S11"}) {
			t.Errorf("%s, of an instant whose snapshots differ: %+v, want refused conflict", ref, a.Anchor)
		}
	}
	empty := twin("S10", 0)
	empty.Positions, empty.Figures["longMarketValue"], empty.LiquidationCents = nil, new(int64(0)), new(int64(0))
	empty.Figures["liquidationValue"] = empty.LiquidationCents
	flagged := empty
	flagged.Ref, flagged.Flags = "S11", []string{"snapshot_conflict", "no_account_number"}
	oneRefused := accounts(t, inputOf(nil, nil, empty, flagged))[10]
	for ref, want := range map[string][]string{"S10": {"conflict"}, "S11": {"no_account_number", "conflict"}} {
		if a := anchorOf(t, oneRefused, ref); a.Admitted || !slices.Equal(codes(a.Refused), want) {
			t.Errorf("%s, of an instant whose snapshots hold nothing, S11 refused: %+v, want refused %v", ref, a.Anchor, want)
		}
	}

	// base returns a snapshot of 1,000.00 and two positions, 603.40 of META
	// and 500.00 of VTI, and extra.
	base := func(extra ...held) history.ValSnapshot {
		return snapshotOf(t, "S12", 12, at, 100000, append([]held{{"META", 1_000_000, 603.40}, {"VTI", 2_000_000, 250}}, extra...)...)
	}
	fund := held{"SWVXX", 500_000_000, 1}
	// fallback leaves out Schwab's holding figures, and adds cents to the
	// liquidation value; first returns a change of a snapshot's first
	// position, and figure one that sets Schwab's figure name to cents.
	fallback := func(v *history.ValSnapshot, cents int64) {
		for _, name := range holdingFigures {
			delete(v.Figures, name)
		}
		v.LiquidationCents = new(*v.LiquidationCents + cents)
		v.Figures["liquidationValue"] = v.LiquidationCents
	}
	first := func(change func(p *history.ValPosition)) func(v *history.ValSnapshot) {
		return func(v *history.ValSnapshot) { change(&v.Positions[0]) }
	}
	figure := func(name string, cents *int64) func(v *history.ValSnapshot) {
		return func(v *history.ValSnapshot) { v.Figures[name] = cents }
	}
	positionUnread, positionsIncomplete := []string{"position_unread"}, []string{"positions_incomplete"}
	for _, c := range []struct {
		what  string
		v     history.ValSnapshot
		edit  func(v *history.ValSnapshot)
		codes []string
	}{
		{"flagged no_account_number", base(), func(v *history.ValSnapshot) { v.Flags = []string{"no_account_number"} }, []string{"no_account_number"}},
		{"a position of no short quantity", base(), first(func(p *history.ValPosition) { p.ShortMicros = nil }), positionUnread},
		{"a position of no market value", base(), first(func(p *history.ValPosition) { p.MarketValue = nil }), positionUnread},
		{"a position of no instrument", base(), first(func(p *history.ValPosition) { p.Instrument = "" }), positionUnread},
		{"a position the store could not read all of", base(), first(func(p *history.ValPosition) { p.Problems = true }), positionUnread},
		{"longMarketValue 2 cents over", base(), figure("longMarketValue", new(int64(110342))), nil},
		{"longMarketValue 3 cents over", base(), figure("longMarketValue", new(int64(110343))), positionsIncomplete},
		{"a money market fund in longMarketValue", base(fund), figure("moneyMarketFund", new(int64(50000))), nil},
		{"a money market fund in moneyMarketFund", base(fund), func(v *history.ValSnapshot) {
			v.Figures["longMarketValue"], v.Figures["moneyMarketFund"] = new(int64(110340)), new(int64(50000))
		}, nil},
		{"the fallback, 2 cents over", base(), func(v *history.ValSnapshot) { fallback(v, 2) }, nil},
		{"the fallback, 3 cents over", base(), func(v *history.ValSnapshot) { fallback(v, 3) }, positionsIncomplete},
		{"bondValue of no number", base(), figure("bondValue", nil), []string{"positions_unchecked"}},
	} {
		c.edit(&c.v)
		if a := admitted(c.v); a.Admitted != (c.codes == nil) || !slices.Equal(codes(a.Refused), c.codes) {
			t.Errorf("%s: %+v, want refused %v", c.what, a.Anchor, c.codes)
		}
	}

	nameless := base()
	nameless.Positions[0].Instrument = ""
	if a := admitted(nameless); len(a.Refused) != 1 || a.Refused[0].IDs != nil {
		t.Errorf("a position of no instrument: %+v, want refused naming no instrument", a.Anchor)
	}
	withFund := base()
	fallback(&withFund, 50000)
	withFund.Figures["moneyMarketFund"] = new(int64(50000))
	if a := admitted(withFund); !a.Admitted || a.CashCents != 150000 || a.CashFrom != cashFromLiquidation {
		t.Errorf("the fallback, with a money market fund of 500.00 in the liquidation value: %+v, want admitted with cash 1500.00 from it", a.Anchor)
	}
}

// TestPrevSession holds the comparison of open question S13: of each
// admitted snapshot, the quantities of the session before its market date
// that Schwab sent agree with what the rows rebuild back from it at the end
// of that session's day, as of S1, with no trade between, and of S2, whose
// day's buy of 2 VTI the path undoes; they differ, noted
// prev_session_differs with both, as of S3, which says 10 VTI of the
// session of that buy; and a History row on the path allows 50 millionths,
// so that S5's 40 agree and S6's 60 do not.
//
// A snapshot is not compared when something breaks its path back to the
// session before. A day that no carrier covers does: S0, S8, S11, S14, S24
// and S26, each the first snapshot of its account, taken on Monday
// 2026-11-02, are not compared, since their paths back to the Friday before
// cross the weekend, which no carrier of their accounts covers. So does a
// row of unknown amount: S28, of account 11, whose path back crosses T3, is
// not compared, while S29, of account 12, which holds what S28 holds and no
// such row, is compared and agrees. S4, whose position carries neither
// quantity, and S7, which is refused, are not compared either.
//
// Nor is a snapshot compared whose path back crosses a crossable stretch
// that does not agree, or whose session before such a stretch holds in
// doubt: S9, of account 3, holds 2 VTI more than S8 did two days before,
// moved by no row of the store, so that the stretch from S8 does not agree
// and holds the session before in doubt, though Schwab's 10 is what the
// account held then. Such a stretch keeps a snapshot from the comparison
// even when it is from an earlier anchor of the snapshot's own market date,
// and so holds the session before in no doubt: S13, of account 5, holds 2
// VTI more than S12, taken in that day's session, though no row moved them,
// so that the stretch between them holds no day at all; S16, of account 6,
// taken at 00:05, holds 2 VTI more than S15, taken at 16:05 the day before,
// so that the stretch between them holds that day alone, missing,
// disagrees; S22, of account 8, taken at 00:05, holds 2 VTI more than S21,
// taken at 16:05 the day before, as S16 does of S15; and S17, of an account
// that started on a Sunday, taken at 09:00 on Monday, holds 10 VTI that no
// row moved, so that the stretch from its zero anchor, of the Friday
// before, holds Friday to Sunday in doubt but not Thursday, the session
// before, on which the account held nothing, as Schwab's 0 says. So does an
// earlier stretch that does not agree and holds the session before in
// doubt, though the snapshot's path back crosses only stretches that agree:
// S23, of account 8, taken at 16:05 on 2026-11-04, holds what S22, taken at
// 00:05 that day, holds, so that its path back crosses only the stretch
// from S22, which agrees; but the stretch from S21 to S22, which no row
// explains, holds 2026-11-03, the session before S23's market date, in
// doubt.
//
// S18, account 7's first snapshot, taken on 2026-11-03, whose path back
// crosses only covered days, is compared and agrees, as S1 does; and so do
// S12, S15 and S21, whose paths back cross no stretch that does not agree,
// though such a stretch lies after each. S10, account 4's only snapshot,
// which holds what S9 holds, is compared, since nothing shows the row that
// the store lacks, and differs as though Schwab's quantity were wrong. A
// note names only the instruments that differ: S19, of account 7, holding
// VTI and VXUS, whose 10 VTI of the session of a buy of 2 differ and whose
// 5 VXUS do not, notes VTI alone; and it is compared, though S20, a session
// later, holds 2 VTI more that no row moved, since that stretch lies after
// it, while S20, whose path back crosses it, is not.
//
// A stretch that does not agree but is not crossable keeps no snapshot from
// the comparison by itself: S25, of account 9, holds 2 VTI more than S24
// did two days before, as S9 does of S8, but no carrier covers S24's day,
// 2026-11-02, whose rows after S24's fetch may explain the stretch, which
// is then not crossable, so that S25, whose path back to 2026-11-03 crosses
// only covered days, is compared and differs. Such a day keeps a snapshot
// from it when it breaks the snapshot's own path back: S27, of account 10,
// holds 2 VTI more than S26 did two days before, and no carrier covers its
// own day, 2026-11-04, so that the stretch from S26 is not crossable, and
// S27, whose path back to 2026-11-03 crosses that day, is not compared.
//
// Nothing else changes: the days, the total and the issues are the same
// with no quantity of the session before.
func TestPrevSession(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	// prev returns v, whose first position gives micros as Schwab's
	// quantity of the session before, or neither quantity when micros is
	// nil.
	prev := func(v history.ValSnapshot, micros *int64) history.ValSnapshot {
		v.Positions = slices.Clone(v.Positions)
		v.Positions[0].PrevLongMicros = micros
		if micros == nil {
			v.Positions[0].PrevShortMicros = nil
		}
		return v
	}
	refused := snapshotOf(t, "S7", 1, at("2026-11-06", 17, 5), 38000, held{"VTI", 12_000_000, 310})
	refused.LiquidationCents = nil
	bought := apiRow("T2", "2026-11-04", at("2026-11-04", 10, 0), -62000,
		history.ValMove{Instrument: "VTI", Micros: new(int64(2_000_000)), Price: new(310.0)})
	bought.AccountID = 7
	unread := apiRow("T3", "2026-11-04", at("2026-11-04", 11, 0), 0)
	unread.AccountID, unread.AmountCents = 11, nil
	in := inputOf([]history.ValRow{
		apiRow("T1", "2026-11-04", at("2026-11-04", 10, 0), -62000, history.ValMove{Instrument: "VTI", Micros: new(int64(2_000_000)), Price: new(310.0)}),
		ofAccount2(fileRow("C1", "2026-11-05", "2026-11-05", -62000, vtiMove(2_000_000))),
		bought,
		unread,
	}, nil,
		snapshotOf(t, "S0", 1, at("2026-11-02", 16, 5), 100000, held{"VTI", 10_000_000, 300}),
		snapshotOf(t, "S1", 1, at("2026-11-03", 16, 5), 100000, held{"VTI", 10_000_000, 300}),
		prev(snapshotOf(t, "S2", 1, at("2026-11-04", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		prev(snapshotOf(t, "S3", 1, at("2026-11-05", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		prev(snapshotOf(t, "S4", 1, at("2026-11-06", 16, 5), 38000, held{"VTI", 12_000_000, 310}), nil),
		refused,
		prev(snapshotOf(t, "S5", 2, at("2026-11-06", 0, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_040))),
		prev(snapshotOf(t, "S6", 2, at("2026-11-06", 0, 10), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_060))),
		snapshotOf(t, "S8", 3, at("2026-11-02", 16, 5), 38000, held{"VTI", 10_000_000, 300}),
		prev(snapshotOf(t, "S9", 3, at("2026-11-04", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		prev(snapshotOf(t, "S10", 4, at("2026-11-04", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		snapshotOf(t, "S11", 5, at("2026-11-02", 16, 5), 38000, held{"VTI", 10_000_000, 300}),
		snapshotOf(t, "S12", 5, at("2026-11-04", 11, 0), 38000, held{"VTI", 10_000_000, 305}),
		prev(snapshotOf(t, "S13", 5, at("2026-11-04", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		snapshotOf(t, "S14", 6, at("2026-11-02", 16, 5), 38000, held{"VTI", 10_000_000, 300}),
		snapshotOf(t, "S15", 6, at("2026-11-04", 16, 5), 38000, held{"VTI", 10_000_000, 310}),
		prev(snapshotOf(t, "S16", 6, at("2026-11-05", 0, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		snapshotOf(t, "S18", 7, at("2026-11-03", 16, 5), 100000, held{"VTI", 10_000_000, 300}, held{"VXUS", 5_000_000, 60}),
		prev(snapshotOf(t, "S19", 7, at("2026-11-05", 16, 5), 38000, held{"VTI", 12_000_000, 310}, held{"VXUS", 5_000_000, 60}),
			new(int64(10_000_000))),
		prev(snapshotOf(t, "S20", 7, at("2026-11-06", 16, 5), 38000, held{"VTI", 14_000_000, 310}, held{"VXUS", 5_000_000, 60}),
			new(int64(12_000_000))),
		snapshotOf(t, "S21", 8, at("2026-11-03", 16, 5), 38000, held{"VTI", 10_000_000, 300}),
		prev(snapshotOf(t, "S22", 8, at("2026-11-04", 0, 5), 38000, held{"VTI", 12_000_000, 300}), new(int64(10_000_000))),
		prev(snapshotOf(t, "S23", 8, at("2026-11-04", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		snapshotOf(t, "S24", 9, at("2026-11-02", 16, 5), 38000, held{"VTI", 10_000_000, 300}),
		prev(snapshotOf(t, "S25", 9, at("2026-11-04", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		snapshotOf(t, "S26", 10, at("2026-11-02", 16, 5), 38000, held{"VTI", 10_000_000, 300}),
		prev(snapshotOf(t, "S27", 10, at("2026-11-04", 16, 5), 38000, held{"VTI", 12_000_000, 310}), new(int64(10_000_000))),
		prev(snapshotOf(t, "S28", 11, at("2026-11-04", 16, 5), 38000, held{"VTI", 10_000_000, 310}), new(int64(10_000_000))),
		prev(snapshotOf(t, "S29", 12, at("2026-11-04", 16, 5), 38000, held{"VTI", 10_000_000, 310}), new(int64(10_000_000))))
	covering(in, "api", dayRun{"2026-11-03", "2026-11-06"})
	coveringOf(in, 2, "file", dayRun{"2026-11-02", "2026-11-06"})
	for id := int64(3); id <= 8; id++ {
		coveringOf(in, id, "api", dayRun{"2026-11-02", "2026-11-06"})
	}
	coveringOf(in, 9, "api", dayRun{"2026-11-03", "2026-11-06"})
	coveringOf(in, 10, "api", dayRun{"2026-11-02", "2026-11-03"}, dayRun{"2026-11-05", "2026-11-06"})
	coveringOf(in, 11, "api", dayRun{"2026-11-02", "2026-11-06"})
	coveringOf(in, 12, "api", dayRun{"2026-11-02", "2026-11-06"})
	vti := map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "EQUITY", Multiplier: 1}}
	in.Instruments = map[string]history.ValInstrument{
		"VTI": vti["VTI"], "VXUS": {ID: "VXUS", Kind: "stock", Symbol: "VXUS", AssetType: "EQUITY", Multiplier: 1},
	}
	o := Options{From: "2026-11-02", To: "2026-11-06", Now: at("2026-11-07", 12, 0)}
	s, err := Compute(in, o)
	if err != nil {
		t.Fatal(err)
	}
	differs := func(ref string, d nytime.Date, what string) []Reason {
		return []Reason{{
			Code: "prev_session_differs", IDs: []string{"VTI"}, Refs: []string{ref},
			Text: ref + "'s quantities of " + string(d) + ", the session before its market date, as Schwab sent them, are not those that " +
				"the rows rebuild back from it at the end of that day: " + what + " (open question S13)",
		}}
	}
	want := map[string]struct {
		agrees *bool
		notes  []Reason
	}{
		"S0": {}, "S1": {agrees: new(true)}, "S2": {agrees: new(true)},
		"S3": {agrees: new(false), notes: differs("S3", "2026-11-04", "VTI 10, rebuilt 12")},
		"S4": {}, "S7": {}, "S5": {agrees: new(true)},
		"S6": {agrees: new(false), notes: differs("S6", "2026-11-04", "VTI 10.00006, rebuilt 10")},
		"S8": {}, "S9": {},
		"S10": {agrees: new(false), notes: differs("S10", "2026-11-03", "VTI 10, rebuilt 12")},
		"S11": {}, "S12": {agrees: new(true)}, "S13": {},
		"S14": {}, "S15": {agrees: new(true)}, "S16": {},
		"S18": {agrees: new(true)},
		"S19": {agrees: new(false), notes: differs("S19", "2026-11-04", "VTI 10, rebuilt 12")},
		"S20": {},
		"S21": {agrees: new(true)}, "S22": {}, "S23": {},
		"S24": {},
		"S25": {agrees: new(false), notes: differs("S25", "2026-11-03", "VTI 10, rebuilt 12")},
		"S26": {}, "S27": {}, "S28": {}, "S29": {agrees: new(true)},
	}
	seen := 0
	for _, as := range s.Accounts {
		for _, x := range as.Anchors {
			w := want[x.Snapshot]
			if !reflect.DeepEqual(x.PrevSessionAgrees, w.agrees) || !reflect.DeepEqual(x.Notes, w.notes) {
				t.Errorf("%s: agrees %s, notes %+v; want %s and %+v", x.Snapshot, show(x.PrevSessionAgrees), x.Notes, show(w.agrees), w.notes)
			}
			seen++
		}
	}
	if seen != len(want) {
		t.Errorf("the series lists %d snapshots, want %d", seen, len(want))
	}
	for from, to := range map[string]string{"S8": "S9", "S12": "S13", "S15": "S16", "S19": "S20", "S21": "S22"} {
		if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == from }); i < 0 || s.Stretches[i].To != to ||
			!s.Stretches[i].Crossable || s.Stretches[i].Agrees {
			t.Errorf("the stretch from %s, to a snapshot of 2 VTI more that no row moved: %+v", from, s.Stretches)
		}
	}
	for from, to := range map[string]string{"S24": "S25", "S26": "S27"} {
		if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == from }); i < 0 || s.Stretches[i].To != to ||
			s.Stretches[i].Crossable || s.Stretches[i].Agrees {
			t.Errorf("the stretch from %s, across a day that no carrier covers to a snapshot of 2 VTI more: %+v, want neither crossable nor agreeing",
				from, s.Stretches)
		}
	}
	if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == "S22" }); i < 0 || s.Stretches[i].To != "S23" ||
		!s.Stretches[i].Crossable || !s.Stretches[i].Agrees {
		t.Errorf("the stretch from S22 to S23, which holds what S22 holds: %+v, want crossable and agreeing", s.Stretches)
	}
	// inDoubt is, for accounts 6 and 8, the one day that the stretch from
	// S15 to S16 and the one from S21 to S22 hold in doubt, the market date
	// of S16 and of S22, with the anchors of that stretch; the series must
	// hold each such day.
	inDoubt := map[int64]struct {
		day  nytime.Date
		refs []string
	}{6: {"2026-11-04", []string{"S15", "S16"}}, 8: {"2026-11-03", []string{"S21", "S22"}}}
	for _, as := range s.Accounts {
		w, ok := inDoubt[as.AccountID]
		if !ok {
			continue
		}
		i := slices.IndexFunc(as.Days, func(d Day) bool { return d.Day == w.day })
		if i < 0 {
			t.Errorf("account %d has no day %s", as.AccountID, w.day)
			continue
		}
		if d := as.Days[i]; summary(d) != "missing disagrees" || !reflect.DeepEqual(d.Reasons[0].Refs, w.refs) {
			t.Errorf("account %d's %s is %+v, want missing, disagrees, naming %v", as.AccountID, w.day, d, w.refs)
		}
	}

	for i := range in.Snapshots {
		in.Snapshots[i] = prev(in.Snapshots[i], nil)
	}
	none, err := Compute(in, o)
	if err != nil {
		t.Fatal(err)
	}
	for i, as := range none.Accounts {
		if !reflect.DeepEqual(as.Days, s.Accounts[i].Days) {
			t.Errorf("account %d: the days change with the quantities of the session before", as.AccountID)
		}
		for _, x := range as.Anchors {
			if x.PrevSessionAgrees != nil || len(x.Notes) > 0 {
				t.Errorf("%s, of no quantity of the session before: agrees %s, notes %+v; want neither", x.Snapshot, show(x.PrevSessionAgrees), x.Notes)
			}
		}
	}
	if !reflect.DeepEqual(none.Total, s.Total) || !reflect.DeepEqual(none.Issues, s.Issues) {
		t.Error("the total or the issues change with the quantities of the session before")
	}

	started := covering(inputOf(nil, nil, prev(snapshotOf(t, "S17", 1, at("2026-11-02", 9, 0), 38000, held{"VTI", 10_000_000, 300}), new(int64(0)))),
		"api", dayRun{"2026-10-26", "2026-11-06"})
	started.Accounts[0].Start = "2026-11-01"
	started.Instruments = vti
	s = valued(t, started, "2026-10-29", "2026-11-01", at("2026-11-07", 12, 0), nil)
	sameDays(t, "an account started on Sunday, whose snapshot at 09:00 on Monday holds what no row moved", s, map[string]string{
		"2026-10-29":             "exact start A1:start account_start",
		"2026-10-30..2026-11-01": "missing disagrees",
	})
	if i := slices.IndexFunc(s.Accounts[0].Anchors, func(x Anchor) bool { return x.Snapshot == "S17" }); i < 0 {
		t.Errorf("the anchors are %+v, want S17 among them", s.Accounts[0].Anchors)
	} else if x := s.Accounts[0].Anchors[i]; !x.Admitted || x.PrevSessionAgrees != nil || len(x.Notes) > 0 {
		t.Errorf("S17, after a stretch from the zero anchor that does not agree: admitted %v, agrees %s, notes %+v; want admitted and neither",
			x.Admitted, show(x.PrevSessionAgrees), x.Notes)
	}
}

// show writes b, or nil when there is none.
func show(b *bool) string {
	if b == nil {
		return "nil"
	}
	return strconv.FormatBool(*b)
}
