package valuation

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The kinds of anchor (Anchor.Kind).
const (
	// KindSnapshot is a snapshot of the store.
	KindSnapshot = "snapshot"
	// KindStart is the zero anchor of your decision that an account
	// started on a day (schwabtx edit A… -start DATE).
	KindStart = "start"
)

// How your decision of an account's start or end gives a day (Day.Path).
const (
	pathStart = "start"
	pathEnd   = "end"
)

// firstDay is the first day that a date names: your decision that an
// account started on a day covers every day before it from this one.
const firstDay nytime.Date = "0001-01-01"

// startOf returns the zero anchor of your decision that a started on the
// day a.Start (D30, as revision F2 has it): at the start of that day, an
// instant before 00:00 New York, it held nothing, no cash and no
// instrument, so that what it held at the end of a day is what the counted
// rows booked from that day to it moved, whenever they were posted: its
// opening holdings are 0. So it holds every row booked before the day and
// none booked from it (row.postedBefore), and a row booked from the day
// that was posted before 00:00, as a deposit timed the evening before,
// enters what the account held at the end of each day from its own by
// the paths from it, and so do its amount, when the store could not read
// it, and its doubts. Its market date is the last session on or before
// the day before, or the day before when the calendar holds none, and so
// is the last day whose rows it may hold; its ref is A, the account's id
// and :start. It is admitted unless something before the day contradicts
// the decision (start_contradicted): a counted row booked before it that
// moved something, or whose amount or quantity the store could not read;
// or a snapshot whose holdings are of a day before it, the last day whose
// rows they may hold (anchor.through) before it, that shows it holding
// something (holdsSomething): one fetched before its start, or on the day
// before 04:00, as at 00:05, which holds what the account held at the end
// of the day before. An undated row contradicts nothing, though it may
// enter any day.
func (a *account) startOf() (*anchor, error) {
	at, err := clock(a.Start, 0)
	if err != nil {
		return nil, fmt.Errorf("account %d's start: %w", a.ID, err)
	}
	eve := mustAddDays(a.Start, -1)
	z := &anchor{snap: &history.ValSnapshot{AccountID: a.ID, LiquidationCents: new(int64)}}
	z.Snapshot, z.Kind, z.FetchedAt = fmt.Sprintf("A%d:start", a.ID), KindStart, at.Add(-time.Nanosecond)
	z.MarketDate, z.start = eve, a.Start
	if s, ok := sessionOf(eve); ok {
		z.MarketDate = s
	}
	z.through = z.MarketDate
	z.snap.Ref, z.snap.FetchedAt, z.snap.MarketDate = z.Snapshot, z.FetchedAt, z.MarketDate
	var rows, snapshots []string
	first := a.Start
	for _, r := range a.rows {
		if r.Day >= a.Start {
			break
		}
		if !r.moved.equal(holdings{}) || r.unknown() {
			rows, first = append(rows, r.Ref), min(first, r.Day)
		}
	}
	for _, x := range a.anchors {
		// One taken before the calendar starts is of no session, and holds
		// what the account held on the day it was fetched.
		day := x.through
		if day == "" {
			day = nytime.DateOf(x.FetchedAt)
		}
		if day < a.Start && holdsSomething(x.snap) {
			snapshots, first = append(snapshots, x.Snapshot), min(first, day)
		}
	}
	if len(rows) == 0 && len(snapshots) == 0 {
		z.Admitted = true
		z.Notes = []Reason{{
			Code: "account_start", Refs: []string{z.Snapshot},
			Text: fmt.Sprintf("A%d started on %s, by your decision: it held nothing before that day", a.ID, a.Start),
		}}
		return z, nil
	}
	var what []string
	if len(rows) > 0 {
		what = append(what, refsText(rows, "rows")+" booked before it moved something")
	}
	if len(snapshots) > 0 {
		what = append(what, refsText(snapshots, "snapshots")+" of a day before it held something")
	}
	z.Refused = []Reason{{
		Code: "start_contradicted", Refs: slices.Concat(rows, snapshots),
		Text: fmt.Sprintf("your decision that A%d started on %s, holding nothing before it, is contradicted: %s, the first on %s",
			a.ID, a.Start, strings.Join(what, ", and "), first),
	}}
	return z, nil
}

// holdsSomething reports whether v shows its account holding something: a
// liquidation value or a cash balance other than 0, or a position. A
// snapshot whose answer left out its liquidation value shows nothing held
// by that, though the engine refuses it as an anchor.
func holdsSomething(v *history.ValSnapshot) bool {
	return v.LiquidationCents != nil && *v.LiquidationCents != 0 || v.CashBalanceCents != nil && *v.CashBalanceCents != 0 || len(v.Positions) > 0
}

// decided returns c with the days before start covered, as your decision
// that the account started on start says: it held nothing on them and no
// row moved it, so that a path crosses them and their flows are known, and
// none of them is a History file's of unknown completeness, or filtered,
// or of rows that api_file alone covers, any more.
func (c carriers) decided(start nytime.Date) carriers {
	d := coveredBy(dayRun{firstDay, mustAddDays(start, -1)})
	c.covered = coveredBy(slices.Concat(c.covered.runs, d.runs)...)
	c.unknown, c.filtered, c.weak = c.unknown.minus(d), c.filtered.minus(d), c.weak.minus(d)
	return c
}

// endPlaces returns the day before a's end, its eve, and the day a.End
// itself, placed as the paths give them, whatever your decision of the end
// says (byPaths), and checked, as every day of a path is checked whichever
// days the series asks for; instruments name what they hold. The series
// prices them with its own days, which need not hold them (endOf).
func (a *account) endPlaces(instruments map[string]history.ValInstrument) []place {
	var ps []place
	for _, d := range []nytime.Date{mustAddDays(a.End, -1), a.End} {
		s, _ := sessionOf(d)
		ps = append(ps, a.byPaths(calendarDay{d, s}))
	}
	a.check(ps, instruments)
	a.windows(ps)
	return ps
}

// endOf works out whether a's end, the day a.End of your decision, stands
// (D30, as revision F2 has it), from ends, the day before it, its eve, and
// the day itself, as endPlaces places them, which pr and instruments
// price; and keeps in a the two days, marked (a.ends), the index of the
// one that the end rests on (a.endRest), what the days from it rest on
// (a.endNotes), and why it does not stand, none when it does (a.unended).
//
// It stands when a path reaches 0 by it: when the day itself is exact or
// rebuilt and holds nothing at its end, no cash and no instrument, and no
// counted row booked after it moved something, or what the store could
// not read, nor does a snapshot fetched from 00:00 New York of the day
// after hold something (holdsSomething), so that the rows of the day that
// emptied the account are its flows; or when its eve is exact or rebuilt
// and holds nothing, and no counted row booked from the day itself moved
// something or is of what the store could not read, nor does a snapshot
// fetched from its start hold something, as when no path gives the day
// itself, no carrier covering it once the account's history stops. A day
// whose cash is within the rounding of the anchor that its holdings come
// from, and which holds no instrument, holds nothing, noted cash_rounding
// (emptyAt).
//
// Every day from the end is then exact and 0; else each is missing,
// end_not_empty, with what keeps the day itself from it: that it is
// missing, with its own reasons beside, which keep the end from standing
// as they keep the day from a value, so that what recovers the day
// recovers the days from the end too; what it held at its end; or the rows
// and snapshots after it.
func (a *account) endOf(ends []place, pr *prices, instruments map[string]history.ValInstrument) {
	a.ends, a.endRest, a.endNotes, a.unended = make([]Day, len(ends)), -1, nil, nil
	for i, p := range ends {
		a.ends[i] = a.mark(p, pr, instruments, true)
	}
	ended := fmt.Sprintf("A%d ended on %s, by your decision", a.ID, a.End)
	// after returns the refs of a's counted rows booked from the day from
	// that moved something, or what the store could not read, and of its
	// snapshots fetched from 00:00 New York of that day that hold
	// something.
	after := func(from nytime.Date) []string {
		var refs []string
		for _, r := range a.rows {
			if r.Day >= from && (!r.moved.equal(holdings{}) || r.unknown()) {
				refs = append(refs, r.Ref)
			}
		}
		at, err := clock(from, 0)
		for _, x := range a.anchors {
			if err == nil && !x.FetchedAt.Before(at) && holdsSomething(x.snap) {
				refs = append(refs, x.Snapshot)
			}
		}
		return refs
	}
	eve, day := ends[0], ends[1]
	later := after(mustAddDays(a.End, 1))
	empty, notes := emptyAt(day)
	if a.ends[1].Mark != Missing && empty && len(later) == 0 {
		a.endRest, a.endNotes = 1, append([]Reason{{
			Code: "account_end",
			Text: ended + ", holding nothing at the end of that day: it held nothing from then",
		}}, notes...)
		return
	}
	if emptyEve, eveNotes := emptyAt(eve); a.ends[0].Mark != Missing && emptyEve && len(after(a.End)) == 0 {
		a.endRest, a.endNotes = 0, append([]Reason{{
			Code: "account_end",
			Text: ended + ", holding nothing at the end of the day before: it held nothing from that day",
		}}, eveNotes...)
		return
	}
	switch {
	case a.ends[1].Mark == Missing:
		a.unended = append([]Reason{{
			Code: "end_not_empty",
			Text: ended + ", which needs the end of that day, or of the day before when nothing is booked from it, exact or rebuilt " +
				"and holding nothing; the day is missing, for the reasons beside this",
		}}, a.ends[1].Reasons...)
	case !empty:
		a.unended = append(a.unended, Reason{
			Code: "end_not_empty", IDs: slices.Sorted(maps.Keys(day.held.micros)),
			Text: fmt.Sprintf("%s, but at the end of that day it held %s", ended, heldText(day.held)),
		})
	}
	if len(later) > 0 {
		a.unended = append(a.unended, Reason{
			Code: "end_not_empty", Refs: later,
			Text: fmt.Sprintf("%s, but %s after it moved or held something", ended, refsText(later, "rows and snapshots")),
		})
	}
}

// emptyAt reports whether p, a day placed, held nothing at its end: no
// instrument, and no cash, or cash within the rounding of the anchor that
// its holdings come from, a cent a position of one whose cash is its
// liquidation value less its positions' market values (D14), with the note
// that takes it as 0 (cash_rounding).
func emptyAt(p place) (bool, []Reason) {
	switch x := p.from; {
	case !p.held.equal(holdings{cash: p.held.cash}):
		return false, nil
	case p.held.cash == 0:
		return true, nil
	case x == nil || x.CashFrom != cashFromLiquidation || abs(p.held.cash) > int64(x.positions):
		return false, nil
	}
	return true, []Reason{{
		Code: "cash_rounding", Refs: []string{p.from.Snapshot},
		Text: fmt.Sprintf("at the end of %s the account held %s of cash, within the rounding of the cash of %s, its liquidation value less "+
			"its positions' market values, a cent a position: taken as 0", p.day, formatCents(p.held.cash), p.from.Snapshot),
	}}
}

// decidedDay returns the day p that your decision of a's start or end
// gives (p.decided): before its start, exact and 0, from its zero anchor,
// noted account_start; from its end, exact and 0, noted account_end, when
// the end stands, and else missing, with why not (a.unended). The days
// from an end that stands have their flows known, none, but the day itself
// when the end rests on it, whose rows, which emptied the account, are its
// flows, known when a carrier covers it.
func (a *account) decidedDay(p place) Day {
	d := Day{Day: p.day, Mark: Missing, Covered: p.covered}
	if p.decided == pathEnd && (len(a.ends) == 0 || a.endRest < 0) {
		d.Reasons = a.unended
		return d
	}
	d.Mark, d.Cents, d.CashCents, d.Path = Exact, new(int64), new(int64), p.decided
	if p.decided == pathStart {
		d.Anchor, d.Notes = a.start.Snapshot, a.start.Notes
		return d
	}
	d.Covered = p.day > a.End || a.endRest == 0 || a.ends[1].Covered
	d.Notes = a.endNotes
	return d
}

// heldText writes what h holds: its cash, when not 0, and each instrument,
// in order.
func heldText(h holdings) string {
	var parts []string
	if h.cash != 0 {
		parts = append(parts, formatCents(h.cash)+" of cash")
	}
	for _, id := range slices.Sorted(maps.Keys(h.micros)) {
		parts = append(parts, formatMicros(h.micros[id])+" "+id)
	}
	return joinAnd(parts)
}
