package valuation

import (
	"cmp"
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
// opening holdings are 0. Its market date is the last session on or before
// the day before, or the day before when the calendar holds none, and so
// is the last day whose rows it may hold; its ref is A, the account's id
// and :start. It is admitted unless something before the day contradicts
// the decision (start_contradicted): a counted row booked before it that
// moved something, or whose amount or quantity the store could not read;
// or a snapshot fetched before its start that shows it holding something
// (holdsSomething). An undated row contradicts nothing, though it may enter
// any day.
func (a *account) startOf() (*anchor, error) {
	at, err := clock(a.Start, 0)
	if err != nil {
		return nil, fmt.Errorf("account %d's start: %w", a.ID, err)
	}
	eve := mustAddDays(a.Start, -1)
	z := &anchor{snap: &history.ValSnapshot{AccountID: a.ID, LiquidationCents: new(int64)}}
	z.Snapshot, z.Kind, z.FetchedAt = fmt.Sprintf("A%d:start", a.ID), KindStart, at.Add(-time.Nanosecond)
	z.MarketDate = eve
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
		if !x.FetchedAt.Before(at) {
			break
		}
		if holdsSomething(x.snap) {
			snapshots, first = append(snapshots, x.Snapshot), min(first, nytime.DateOf(x.FetchedAt))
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
		what = append(what, refsText(snapshots, "snapshots")+" fetched before it held something")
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

// endOf returns why a's end, the day a.End of your decision, does not
// stand, none when it does (D30, as revision F2 has it). It stands when a
// path reaches 0 by it: the day before it, its eve, is exact or rebuilt
// and holds nothing, no cash and no instrument, and no counted row booked
// on or after it moved something, or what the store could not read, nor
// does a snapshot fetched from its start hold something. Every day from it
// is then exact and 0; else each is missing, end_not_empty, with what
// keeps the end from standing: that the eve is missing, with the eve's own
// reasons beside it, which keep the end from standing as they keep the eve
// from a value, so that what recovers the eve recovers the days from the
// end too; what the eve, exact or rebuilt, holds; or the rows and
// snapshots after it. places are a's places of days, which may hold the
// eve; else the eve is placed, and checked, on its own, as every day of a
// path is checked whichever days the series asks for. pr and instruments
// price it.
func (a *account) endOf(places []place, days []calendarDay, pr *prices, instruments map[string]history.ValInstrument) []Reason {
	eve := mustAddDays(a.End, -1)
	var p place
	if i, ok := slices.BinarySearchFunc(days, eve, func(c calendarDay, d nytime.Date) int { return cmp.Compare(c.day, d) }); ok {
		p = places[i]
	} else {
		s, _ := sessionOf(eve)
		ps := []place{a.place(calendarDay{eve, s})}
		a.check(ps, instruments)
		a.windows(ps)
		p = ps[0]
	}
	ended := fmt.Sprintf("A%d ended on %s, by your decision", a.ID, a.End)
	// missing returns the reasons of the days from the end when the eve is
	// missing for reasons.
	missing := func(reasons []Reason) []Reason {
		return append([]Reason{{
			Code: "end_not_empty",
			Text: fmt.Sprintf("%s, which needs the end of %s, the day before, exact or rebuilt and holding nothing; it is missing, for the reasons beside this",
				ended, eve),
		}}, reasons...)
	}
	// What the eve holds is known when it is exact or rebuilt.
	var out []Reason
	switch d := a.mark(p, pr, instruments, false); {
	case d.Mark == Missing:
		out = missing(d.Reasons)
	case !p.held.equal(holdings{}):
		out = append(out, Reason{
			Code: "end_not_empty", IDs: slices.Sorted(maps.Keys(p.held.micros)),
			Text: fmt.Sprintf("%s, but at the end of %s, the day before, it held %s", ended, eve, heldText(p.held)),
		})
	}
	at, err := clock(a.End, 0)
	if err != nil {
		return append(out, Reason{Code: "end_not_empty", Text: ended + ", which is no date"})
	}
	var refs []string
	for _, r := range a.rows {
		if r.Day >= a.End && (!r.moved.equal(holdings{}) || r.unknown()) {
			refs = append(refs, r.Ref)
		}
	}
	for _, x := range a.anchors {
		if !x.FetchedAt.Before(at) && holdsSomething(x.snap) {
			refs = append(refs, x.Snapshot)
		}
	}
	if len(refs) > 0 {
		out = append(out, Reason{
			Code: "end_not_empty", Refs: refs,
			Text: fmt.Sprintf("%s, but %s from it moved or held something", ended, refsText(refs, "rows and snapshots")),
		})
	}
	return out
}

// decidedDay returns the day p that your decision of a's start or end
// gives (p.decided): before its start, exact and 0, from its zero anchor,
// noted account_start; from its end, exact and 0, its flows known, noted
// account_end, when the end stands, and else missing, with why not
// (a.unended).
func (a *account) decidedDay(p place) Day {
	d := Day{Day: p.day, Mark: Missing, Covered: p.covered}
	if p.decided == pathEnd && len(a.unended) > 0 {
		d.Reasons = a.unended
		return d
	}
	d.Mark, d.Cents, d.CashCents, d.Path = Exact, new(int64), new(int64), p.decided
	if p.decided == pathStart {
		d.Anchor, d.Notes = a.start.Snapshot, a.start.Notes
		return d
	}
	d.Covered = true
	d.Notes = []Reason{{
		Code: "account_end",
		Text: fmt.Sprintf("A%d ended on %s, by your decision, holding nothing at the end of the day before: it held nothing from that day", a.ID, a.End),
	}}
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
