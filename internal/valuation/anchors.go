package valuation

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// Where an anchor's cash comes from (Anchor.CashFrom).
const (
	cashFromBalance     = "cash_balance"
	cashFromLiquidation = "liquidation"
)

// holdingFigures are Schwab's figures of the market value of an account's
// positions, which with or without moneyMarketFund sum to the positions'
// market values (A4).
var holdingFigures = []string{
	"longMarketValue", "mutualFundValue", "longOptionMarketValue", "shortOptionMarketValue", "shortMarketValue", "bondValue",
}

// An anchor is a snapshot of an account, and what the engine works out of
// it.
type anchor struct {
	Anchor
	snap *history.ValSnapshot
	// held are its holdings, when admitted: its cash, and each
	// instrument's long less short quantity, summed over its positions of
	// that id.
	held holdings
	// positions counts its positions: its cash, from its liquidation
	// value, may be off by a cent for each.
	positions int
	// open are its opening holdings, O of D13: held, less what every
	// counted row posted at or before its fetch moved, of what the store
	// read exactly.
	open holdings
	// assumed are the counted rows whose posting window its fetch falls
	// inside, which it places by assumption, in order; and doubts, of an
	// anchor of its account's chain, the doubts of those that moved
	// something (posting_assumed, R4), which leave its opening holdings in
	// doubt until a stretch settles them (doubtsOf).
	assumed []*row
	doubts  []*doubt
	// through is the last day whose rows its holdings may hold: its market
	// date, or, when it was fetched on a later session's day from 04:00,
	// before that session opened, that day, whose rows posted before the
	// fetch it holds, such as a dividend posted that morning or a fill of
	// the pre-market session. Before 04:00, the end of the window that
	// probe Q2 asks about, the only rows of that day that may have posted
	// are fills of the overnight session, which are taken as the store
	// holds them, as an evening's are (Q2's default); so a fetch at 00:05,
	// as a schedule in Pacific time takes it, holds no row of the day it
	// was taken. A fetch on a day without a session, as at 00:05 on a
	// Saturday, is taken to hold no row booked on that day, and no fetch to
	// hold one booked on a later day.
	through nytime.Date
	// start is, of a zero anchor, the day that its account started, by
	// your decision: it holds every row booked before that day and none
	// booked from it, whenever they were posted (row.postedBefore).
	start nytime.Date
	// nextInitial is, of an admitted anchor, the initial liquidation value
	// of its account's next snapshot, when that was fetched before the
	// session after its market date opened; nil when there is none, or
	// Schwab sent none (Schwab.NextInitialCents).
	nextInitial *int64
}

// overnightEnds is the hour in New York at which the window of probe Q2,
// the fills from 18:00 to 04:00 that may be booked on the next session's
// day, ends: from it, an anchor fetched before a session opens may hold
// other rows of that session's day.
const overnightEnds = 4

// admit returns v as an anchor, admitted when it proves itself (A1-A4 and
// A6 of the design; A5, of the snapshots of one instant, is conflicts'):
//
//   - A1: it is attributed to an account by a readable number;
//   - A2: it has a current liquidation value;
//   - A3: every position has its quantities, its market value and an id,
//     and nothing in it that the store could not read;
//   - A4: Schwab's holding figures confirm the positions, to a cent a
//     position: the positions' market values, each rounded to the cent,
//     sum to longMarketValue, mutualFundValue, longOptionMarketValue,
//     shortOptionMarketValue, shortMarketValue and bondValue, with or
//     without moneyMarketFund; when Schwab sent none of them but a
//     cashBalance, to the liquidation value less cashBalance, savings and
//     moneyMarketFund;
//   - A6: it stands for a session, closed or under way.
//
// Its cash is its liquidation value less its positions' market values,
// which holds cash that Schwab files under marginBalance, shortBalance or
// savings; or Schwab's cashBalance when that lies within a cent a position
// of it, which drops the rounding of the market values (D14).
func admit(v *history.ValSnapshot) *anchor {
	a := &anchor{snap: v, positions: len(v.Positions)}
	a.Snapshot, a.Kind, a.FetchedAt = v.Ref, KindSnapshot, v.FetchedAt
	a.MarketDate, a.InSession = v.MarketDate, v.InSessionDate != ""
	if a.InSession {
		a.MarketDate = v.InSessionDate
	}
	a.through = a.MarketDate
	if f := nytime.DateOf(v.FetchedAt); a.MarketDate != "" && f > a.MarketDate {
		morning, err := clock(f, overnightEnds)
		if _, ok, onErr := nyse.On(f); err == nil && onErr == nil && ok && !v.FetchedAt.Before(morning) {
			a.through = f
		}
	}
	refuse := func(code string, ids []string, format string, args ...any) {
		a.Refused = append(a.Refused, Reason{Code: code, IDs: ids, Refs: []string{v.Ref}, Text: fmt.Sprintf(format, args...)})
	}
	if slices.Contains(v.Flags, "no_account_number") {
		refuse("no_account_number", nil, "%s has no readable account number", v.Ref)
	}
	if v.LiquidationCents == nil {
		refuse("no_liquidation_value", nil, "%s has no current liquidationValue on the cent grid", v.Ref)
	}
	values := int64(0)
	read := true
	for _, p := range v.Positions {
		var lacks []string
		if p.LongMicros == nil || p.ShortMicros == nil {
			lacks = append(lacks, "its quantities")
		}
		cents, ok := int64(0), false
		if p.MarketValue != nil {
			cents, ok = dollarCents(*p.MarketValue)
		}
		if !ok {
			lacks = append(lacks, "its market value")
		}
		if p.Instrument == "" {
			lacks = append(lacks, "an instrument")
		}
		if p.Problems {
			lacks = append(lacks, "what Schwab sent in it, which the store could not read")
		}
		if len(lacks) > 0 {
			read = false
			name := p.Symbol
			if name == "" {
				name = "a position of no symbol"
			}
			refuse("position_unread", nonEmpty(p.Instrument), "%s's position of %s lacks %s", v.Ref, name, strings.Join(lacks, ", "))
			continue
		}
		values += cents
		a.held.addMicros(p.Instrument, *p.LongMicros-*p.ShortMicros)
	}
	if read {
		a.checkPositions(values, refuse)
	}
	if v.MarketDate == "" && v.InSessionDate == "" {
		refuse("before_calendar", nil, "%s was taken before the NYSE calendar starts, so it stands for no session", v.Ref)
	}
	if len(a.Refused) > 0 {
		a.held = holdings{}
		return a
	}
	a.Admitted = true
	a.held.cash = *v.LiquidationCents - values
	a.CashCents, a.CashFrom = a.held.cash, cashFromLiquidation
	if b := v.CashBalanceCents; b != nil && abs(*b-a.held.cash) <= int64(a.positions) {
		a.held.cash, a.CashCents, a.CashFrom = *b, *b, cashFromBalance
	} else {
		text := fmt.Sprintf("%s's cash is its liquidation value less its positions' market values, %s; Schwab sent no cashBalance",
			v.Ref, formatCents(a.CashCents))
		if b != nil {
			text = fmt.Sprintf("%s's cash is its liquidation value less its positions' market values, %s, which differs from its cashBalance, %s, by %s",
				v.Ref, formatCents(a.CashCents), formatCents(*b), formatCents(a.CashCents-*b))
		}
		a.Notes = append(a.Notes, Reason{Code: "cash_from_liquidation", Refs: []string{v.Ref}, Text: text})
	}
	return a
}

// checkPositions checks A4 of a's positions, whose market values sum to
// values cents, against Schwab's figures, refusing a through refuse when
// they do not confirm the positions or there are none to check them with.
func (a *anchor) checkPositions(values int64, refuse func(code string, ids []string, format string, args ...any)) {
	v := a.snap
	figure := func(name string) (cents int64, sent, read bool) {
		c, sent := v.Figures[name]
		if !sent {
			return 0, false, true
		}
		if c == nil {
			return 0, true, false
		}
		return *c, true, true
	}
	unreadable := func(name string) {
		refuse("positions_unchecked", nil, "%s's %s is off the cent grid or no number, so its positions cannot be checked", v.Ref, name)
	}
	tolerance := int64(a.positions)
	var sum int64
	sentAny := false
	for _, name := range holdingFigures {
		c, sent, read := figure(name)
		if !read {
			unreadable(name)
			return
		}
		sentAny = sentAny || sent
		sum += c
	}
	mmf, _, read := figure("moneyMarketFund")
	if !read {
		unreadable("moneyMarketFund")
		return
	}
	if sentAny {
		if abs(values-sum) <= tolerance || abs(values-sum-mmf) <= tolerance {
			return
		}
		refuse("positions_incomplete", nil,
			"%s's positions' market values sum to %s, and Schwab's holding figures to %s (%s with moneyMarketFund): a position is missing, or one too many",
			v.Ref, formatCents(values), formatCents(sum), formatCents(sum+mmf))
		return
	}
	savings, _, read := figure("savings")
	if !read {
		unreadable("savings")
		return
	}
	if v.CashBalanceCents == nil || v.LiquidationCents == nil {
		refuse("positions_unchecked", nil, "Schwab sent none of %s's holding figures, nor a cashBalance and a liquidation value, to check its positions against", v.Ref)
		return
	}
	want := *v.LiquidationCents - *v.CashBalanceCents - savings - mmf
	if abs(values-want) > tolerance {
		refuse("positions_incomplete", nil,
			"%s's positions' market values sum to %s, and its liquidation value less its cashBalance, savings and moneyMarketFund to %s: a position is missing, or one too many",
			v.Ref, formatCents(values), formatCents(want))
	}
}

// conflicts refuses, of anchors, an account's in order of fetch, those of
// an instant that another snapshot of the account shares, unless every
// snapshot of the instant is admitted and gives the same holdings and cash
// (A5): Schwab answered differently at one time.
func conflicts(anchors []*anchor) {
	for i := 0; i < len(anchors); {
		j := i + 1
		for j < len(anchors) && anchors[j].FetchedAt.Equal(anchors[i].FetchedAt) {
			j++
		}
		group := anchors[i:j]
		i = j
		if len(group) == 1 {
			continue
		}
		agree := true
		for _, a := range group {
			agree = agree && a.Admitted && a.held.equal(group[0].held)
		}
		if agree {
			continue
		}
		refs := make([]string, len(group))
		for k, a := range group {
			refs[k] = a.Snapshot
		}
		for _, a := range group {
			a.Refused = append(a.Refused, Reason{
				Code: "conflict", Refs: refs,
				Text: strings.Join(refs, ", ") + ", of the same instant, give different holdings or cash, or are not all admitted",
			})
			a.Admitted, a.held, a.CashCents, a.CashFrom, a.Notes = false, holdings{}, 0, "", nil
		}
	}
}

// open works out the opening holdings of a's admitted anchors (D13): what
// each held, less what every counted row posted at or before its fetch
// moved, so that what a held at the end of a day D is the anchor's opening
// holdings plus L(D). It notes on each anchor the rows whose posting
// window its fetch falls inside (posting_assumed).
func (a *account) open() {
	windows := slices.DeleteFunc(slices.Clone(a.rows), func(r *row) bool { return !r.from.Before(r.to) })
	slices.SortStableFunc(windows, func(x, y *row) int { return x.from.Compare(y.from) })
	var posted holdings
	var active []*row
	next, nextWindow := 0, 0
	for _, x := range a.anchors {
		if !x.Admitted {
			continue
		}
		t := x.FetchedAt
		for ; next < len(a.byPosting) && !t.Before(a.byPosting[next].at); next++ {
			posted.add(a.byPosting[next].moved, 1)
		}
		for ; nextWindow < len(windows) && !t.Before(windows[nextWindow].from); nextWindow++ {
			active = append(active, windows[nextWindow])
		}
		active = slices.DeleteFunc(active, func(r *row) bool { return !t.Before(r.to) })
		x.open = x.held.clone()
		x.open.add(posted, -1)
		x.assumed = slices.SortedFunc(slices.Values(active), func(p, q *row) int { return p.index - q.index })
		if len(x.assumed) == 0 {
			continue
		}
		refs := make([]string, len(x.assumed))
		for i, r := range x.assumed {
			refs[i] = r.Ref
		}
		x.Notes = append(x.Notes, Reason{
			Code: "posting_assumed", Refs: refs,
			Text: fmt.Sprintf("%s was fetched inside the posting window of %s, which it takes as posted by their posted dates: "+
				"before it when posted on the day it was fetched, at or after 16:00 New York", x.Snapshot, strings.Join(refs, ", ")),
		})
	}
}

// prevSessions compares, of each of a's admitted snapshots, the quantities
// of the session before its market date that Schwab sent in its positions,
// previousSessionLongQuantity less previousSessionShortQuantity, summed by
// instrument, with what a held of each instrument at the end of that
// session's day by the path back from the anchor of a's chain fetched at
// the snapshot's instant, which holds what the snapshot holds (conflicts):
// they agree when each differs from it by no more than 50 millionths for
// each History row of the instrument that enters that path, as a
// stretch's quantities may (Anchor.PrevSessionAgrees), and else the
// snapshot is noted prev_session_differs. That is the data of open
// question S13, whether those quantities are what the account held at the
// close of the session before, and nothing reads it: it changes no day's
// value, mark or reasons. A snapshot is not compared when it has no
// position, when one of its positions carries neither quantity, when
// something breaks the path back to the day (back): a day that no carrier
// covers, a row of unknown amount, quantity or day that may enter it, or a
// doubt that no stretch settles; or when a crossable stretch that does not
// agree lies on that path or holds the day in doubt, which shows that the
// rows do not explain what the snapshots held on the way, as when a
// position moved by no row of the store, so that a difference would say
// that again and nothing of S13. The stretches on the path are those from
// the latest anchor whose market date is on or before the day to the
// snapshot's anchor: inDoubt gives the first of them, with any other that
// holds the day, as one between two snapshots of the day does, but not
// the rest, which lie between anchors of later market dates and so hold
// no day as early: from a snapshot taken in the session of the snapshot's
// market date, or at 16:05 when the snapshot was taken at 00:05, or from
// the zero anchor of a start on a Sunday, of the Friday before, when the
// snapshot was taken on Monday before the session opened. Without such a
// stretch, as before an account's first two snapshots, nothing tells such
// a position from S13's answer. It runs once a's doubts are settled.
func (a *account) prevSessions() {
	for _, x := range a.anchors {
		if !x.Admitted || len(x.snap.Positions) == 0 {
			continue
		}
		prev := map[string]int64{}
		for _, p := range x.snap.Positions {
			if p.PrevLongMicros == nil && p.PrevShortMicros == nil {
				prev = nil
				break
			}
			if p.PrevLongMicros != nil {
				prev[p.Instrument] += *p.PrevLongMicros
			}
			if p.PrevShortMicros != nil {
				prev[p.Instrument] -= *p.PrevShortMicros
			}
		}
		k, _ := slices.BinarySearchFunc(a.chain, x.FetchedAt, func(y *anchor, t time.Time) int { return y.FetchedAt.Compare(t) })
		for k < len(a.chain) && a.chain[k].FetchedAt.Equal(x.FetchedAt) && a.chain[k].Kind != KindSnapshot {
			k++
		}
		d, ok := session(x.MarketDate, -1)
		if prev == nil || k == len(a.chain) || !a.chain[k].FetchedAt.Equal(x.FetchedAt) || !ok || len(a.back(a.chain[k], d)) > 0 {
			continue
		}
		// The stretches on the path back to the day are those from the
		// latest anchor whose market date is on or before it to the
		// snapshot's anchor.
		l := a.latest(d)
		path := a.stretches[min(max(l, 0), k):k]
		if len(a.inDoubt(l, calendarDay{day: d, session: d})) > 0 || slices.ContainsFunc(path, func(s Stretch) bool { return s.Crossable && !s.Agrees }) {
			continue
		}
		y := a.chain[k]
		rebuilt := y.open.clone()
		rebuilt.add(a.sums.at(d), 1)
		var ids, differ []string
		for _, id := range slices.Sorted(maps.Keys(prev)) {
			// The History rows of the instrument that enter the path are
			// counted only when the difference may be within them.
			diff := abs(prev[id] - rebuilt.micros[id])
			if diff == 0 || diff <= historyTolerance*int64(len(a.history[id])) && diff <= historyTolerance*int64(a.historyRows(y, d, id)) {
				continue
			}
			ids = append(ids, id)
			differ = append(differ, fmt.Sprintf("%s %s, rebuilt %s", id, formatMicros(prev[id]), formatMicros(rebuilt.micros[id])))
		}
		x.PrevSessionAgrees = new(len(differ) == 0)
		if len(differ) > 0 {
			x.Notes = append(x.Notes, Reason{
				Code: "prev_session_differs", IDs: ids, Refs: []string{x.Snapshot},
				Text: fmt.Sprintf("%s's quantities of %s, the session before its market date, as Schwab sent them, are not those that the rows "+
					"rebuild back from it at the end of that day: %s (open question S13)", x.Snapshot, d, strings.Join(differ, "; ")),
			})
		}
	}
}

// abs returns |v|.
func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// nonEmpty returns s as a list, none when it is "".
func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}
