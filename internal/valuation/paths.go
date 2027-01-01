package valuation

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// How a day's holdings come from an anchor (Day.Path).
const (
	pathAt      = "at"
	pathBack    = "back"
	pathForward = "forward"
)

// A calendarDay is a day of the series and its last session: the session
// on or before it, whose closes price it (D20); "" for a day before the
// calendar's first session.
type calendarDay struct {
	day, session nytime.Date
}

// calendar returns every calendar day from from to to, weekends and
// holidays among them, each with its last session.
func calendar(from, to nytime.Date) ([]calendarDay, error) {
	var sessions []nyse.Session
	if to >= nyse.First {
		// No run of days without a session since 2000 is longer than six.
		var err error
		if sessions, err = nyse.Between(max(nyse.First, mustAddDays(from, -15)), to); err != nil {
			return nil, err
		}
	}
	var out []calendarDay
	var last nytime.Date
	next := 0
	for d := from; d <= to; d = mustAddDays(d, 1) {
		for ; next < len(sessions) && sessions[next].Date <= d; next++ {
			last = sessions[next].Date
		}
		out = append(out, calendarDay{d, last})
	}
	return out, nil
}

// LastEnded returns the last day that has ended at now, the last that a
// series values (D20): today in New York once its session has closed, or
// when it has none, else yesterday.
func LastEnded(now time.Time) nytime.Date {
	today := nytime.DateOf(now)
	if s, ok, err := nyse.On(today); err == nil && ok && now.Before(s.Close) {
		return mustAddDays(today, -1)
	}
	return today
}

// DayRows is the longest span of days whose table shows each of them when
// it is not told which; a longer span's shows each month's last day.
const DayRows = 62

// RowDays returns the days from from to to that a table of a series shows,
// as schwabtx values and get_value_history show it: from and to, and
// between them each day when every is day, each Sunday when it is week,
// and each month's last day when it is month; when every is "", each day
// of a span of up to DayRows days, else each month's last day. It returns
// none when from or to is not a date, or from is after to.
func RowDays(from, to nytime.Date, every string) []nytime.Date {
	f, err := time.Parse(time.DateOnly, string(from))
	if err != nil {
		return nil
	}
	t, err := time.Parse(time.DateOnly, string(to))
	if err != nil || f.After(t) {
		return nil
	}
	if every == "" {
		every = "month"
		if int(t.Sub(f).Hours())/24+1 <= DayRows {
			every = "day"
		}
	}
	var out []nytime.Date
	for d := f; !d.After(t); d = d.AddDate(0, 0, 1) {
		switch {
		case d.Equal(f), d.Equal(t), every == "day",
			every == "week" && d.Weekday() == time.Sunday,
			every == "month" && d.AddDate(0, 0, 1).Month() != d.Month():
			out = append(out, nytime.Date(d.Format(time.DateOnly)))
		}
	}
	return out
}

// firstReached returns the first day of accounts that a path reaches: of
// each admitted anchor, the day before the run of coverage that holds its
// market date, or that market date when none does; to when no account has
// an admitted anchor; never before the calendar's first day, nor after
// to.
func firstReached(accounts []*account, to nytime.Date) nytime.Date {
	first := to
	for _, a := range accounts {
		for _, x := range a.chain {
			d := x.MarketDate
			if r, ok := a.carriers.covered.run(d); ok {
				d = mustAddDays(r.From, -1)
			}
			if a.start != nil && a.start.Admitted {
				d = max(d, mustAddDays(a.Start, -1))
			}
			first = min(first, d)
		}
	}
	return min(max(first, nyse.First), to)
}

// A place is where an account's holdings at the end of a day come from
// (D18): what the paths give marking, which prices them.
type place struct {
	calendarDay
	// from is the anchor whose holdings the day takes, nil when none does,
	// and path how: at, an anchor that stands for the day, or back or
	// forward along the rows from one.
	from *anchor
	path string
	// own is the anchor whose own day it is, whose figure Schwab's beside
	// the day is (D18's exact candidate): the one that stands for it, at;
	// else the first, by fetch, of the admitted anchors fetched outside a
	// session whose market date is the day's last session, which a
	// crossable stretch from it that does not agree, a row of unknown
	// amount, quantity or day, or a day that no carrier covers keeps from
	// standing for it (ownOf); nil when none is.
	own *anchor
	// held are the holdings at the end of the day, when from is set:
	// from's opening holdings and what the counted rows of every day to
	// the end of the day moved, a holding within History's places of 0
	// taken as 0.
	held holdings
	// window are, when the path is at, the counted rows that enter held
	// by from's path (row.enters), in order: those that the posting rule
	// moves to the day from from, which the day holds and from does not, or
	// from holds and the day does not, and which Schwab's figure beside the
	// day names (windows).
	window []*row
	// reasons say why no anchor gives the day, when from is nil; notes say
	// what its holdings rest on when one does.
	reasons, notes []Reason
	// covered says that a carrier covers the day, so that its flows are
	// known.
	covered bool
	// decided is, of a day that your decision of the account's start or
	// end gives, how: start, before the day it started, which the day
	// holds nothing by; end, from the day it ended, which holds nothing
	// when the end stands (endOf). Neither has an anchor that it comes
	// from. "" of any other day, a day before the start that a stretch
	// from the zero anchor holds in doubt among them.
	decided string
}

// beforeCalendar is why a day before the NYSE calendar's first session has
// no value, and no close.
var beforeCalendar = Reason{
	Code: "before_calendar",
	Text: "no session's closes price a day before the NYSE calendar's first session, on 2000-01-03",
}

// place returns where a's holdings at the end of the day c come from
// (D16-D18, D30):
//
//   - before the day that a started, by your decision, from nowhere and
//     nothing (start): the day held nothing, whatever the paths would give
//     it; or, when something before that day contradicts the decision,
//     nowhere (start_contradicted, startOf); or, on a day of the stretch
//     from the zero anchor, crossable, that does not agree, nowhere
//     (disagrees), as below: what the account held after the start is
//     then not what its rows from it moved, so that it may have held
//     something before it, as when it held the first snapshot's holdings
//     already and the store holds no deposit of them;
//   - from the day that a ended, by your decision, from nowhere (end):
//     the day holds nothing when the end stands, which endOf works out
//     from that day and the day before as the paths give them (byPaths),
//     priced with the series' days, and is else missing;
//   - before the calendar's first session, nowhere (before_calendar);
//   - with no admitted anchor, nowhere (no_anchor);
//   - on a day of a crossable stretch that does not agree, nowhere
//     (disagrees): every day from its first anchor's market date to the
//     day before the last day whose rows its second may hold, and every
//     day that its first anchor, fetched outside a session, would stand
//     for (D17, D19). The row that Δ measures may be on any of them; or
//     have been posted after the first anchor's fetch and booked on or
//     before its market date, so that the first anchor's days are in doubt
//     too; or, when the second was fetched on a later session's day from
//     04:00, before that session opened, booked on that day and posted
//     before the fetch, so that the second's days before it are in doubt
//     as well. When the two are of one market date, as at 16:05 on Friday
//     and at 00:05 on Saturday, the first's days are the second's, and in
//     doubt as much: the row, which the second holds and the first does
//     not, may be booked on that date, as interest posted in the evening
//     is, so that the date's days hold it, or on the next session's day, as
//     an evening's fill may be (probe Q2), so that they do not. The
//     second's other days keep their mark (D17);
//   - else from the anchor that stands for the day (at): of those fetched
//     outside a session whose market date is the day's last session, so
//     that a Friday evening's, or one taken at 00:05 on Saturday or on
//     Monday before the open, stands for Friday, Saturday and Sunday, the
//     first by fetch whose holdings at the end of the day no row of
//     unknown amount, quantity or day may enter, nor a doubt that no
//     stretch settles, and whose path to the day crosses only covered days
//     (standing);
//   - else along the rows, H(D) = O + L(D), from A, the latest anchor
//     whose market date is on or before the day, forward, or from B, the
//     next, back: from A when both paths reach it, whose stretch then
//     agrees; from the one that reaches it when one does (one_sided). A
//     row in doubt posted between A's fetch and B's enters the day by one
//     of the two paths only, so that when the stretch that it is posted in
//     agrees, within a tolerance that it would not, it is settled, and
//     else the other path, which it does not enter, gives the day;
//   - else nowhere, with what keeps each anchor that might stand for the
//     day from it, and what breaks each path: the days no carrier covers,
//     the first of them going forward and the last going back (not_whole,
//     or before_history going back past the first day that a carrier
//     covers), each row of unknown amount, quantity or day that may enter
//     the day's holdings by the anchor or the path (unknown_row,
//     row.mayEnter), and each doubt that they rest on and no stretch
//     settles (D27, doubtsIn).
//
// A path forward from A crosses every day from its market date to the
// day, that day's rows among them; a path back from B every day after the
// day to B's market date. An anchor fetched on a session's day from 04:00,
// before the session opened, holds the rows of that day posted before its
// fetch, which a path from it, or its holdings at the end of a day it
// stands for, undo: they cross every day after the day to that one too. A
// day whose path, or whose anchor's holdings, cross a day that api_file
// alone covers is noted history_not_established. The day before the first
// day that a carrier covers, reached back with nothing held and no cash,
// is noted empty_before_history: it is the account's start, as far as the
// store knows (D30).
//
// Whatever gives a day's holdings, or none, the anchor whose own day it is
// is beside it, for Schwab's figure (own): the one that stands for it, at,
// or else the first by fetch of those fetched outside a session whose
// market date is the day's last session, which D18 takes for the day's
// exact candidate, though a stretch, a row or a day that no carrier covers
// keeps it from standing for the day.
func (a *account) place(c calendarDay) place {
	if a.End != "" && c.day >= a.End && (a.start == nil || c.day >= a.Start) {
		return place{calendarDay: c, covered: a.carriers.covered.has(c.day), decided: pathEnd}
	}
	return a.byPaths(c)
}

// byPaths returns where a's holdings at the end of the day c come from, as
// place does, but that your decision of a's end gives no day: from it, as
// the paths give them, as endOf places the days that the end may rest on.
func (a *account) byPaths(c calendarDay) place {
	p := place{calendarDay: c, covered: a.carriers.covered.has(c.day)}
	switch z := a.start; {
	case z != nil && c.day < a.Start && z.Admitted:
		// Of the stretches that hold the day in doubt, only the one from the
		// zero anchor says that the account may have held something before
		// the start; a later anchor's own days may reach back before it, as
		// one fetched at 00:05 on the start's day does, which says nothing
		// of that.
		rs := slices.DeleteFunc(a.inDoubt(a.latest(c.day), c), func(r Reason) bool { return r.Refs[0] != z.Snapshot })
		if len(rs) > 0 {
			p.reasons, p.own = rs, a.ownOf(c)
			return p
		}
		p.decided = pathStart
		return p
	case z != nil && c.day < a.Start:
		// The anchor whose own day it is is beside it still, as it is beside
		// any day that no path gives.
		p.reasons = z.Refused
		if c.session != "" && len(a.chain) > 0 {
			p.own = a.ownOf(c)
			if e, _ := a.standing(c); e >= 0 && len(a.inDoubt(a.latest(c.day), c)) == 0 {
				p.own = a.chain[e]
			}
		}
		return p
	}
	switch {
	case c.session == "":
		// One text of every such day, which names their one cause and no
		// day, so that it says the issue of their days too.
		p.reasons = []Reason{beforeCalendar}
		return p
	case len(a.chain) == 0:
		p.reasons = []Reason{a.noAnchor()}
		return p
	}
	p.own = a.ownOf(c)
	// k is the index in the chain of A, -1 for none: the first anchor
	// whose market date is after the day is B.
	k := a.latest(c.day)
	if rs := a.inDoubt(k, c); len(rs) > 0 {
		p.reasons = rs
		return p
	}
	e, unstood := a.standing(c)
	if e >= 0 {
		x := a.chain[e]
		p.from, p.path, p.own = x, pathAt, x
		var dust []Reason
		p.held, dust = a.heldAt(x, c.day)
		if !a.confirmed(e, c.day) {
			p.notes = append(p.notes, Reason{
				Code: "unconfirmed", Refs: []string{x.Snapshot},
				Text: fmt.Sprintf("%s was fetched before the end of %s, and nothing confirms the rows posted from then to the end of the day: "+
					"no carrier covers every day from %s to it, and no snapshot fetched after it is reached through stretches that agree",
					x.Snapshot, c.day, x.MarketDate),
			})
		}
		p.notes = append(p.notes, a.carriers.established(mustAddDays(c.day, 1), x.through)...)
		p.notes = append(p.notes, dust...)
		return p
	}
	var x, y *anchor
	var forward, back []Reason
	if k >= 0 {
		x = a.chain[k]
		forward = a.forward(x, c.day)
	}
	if k+1 < len(a.chain) {
		y = a.chain[k+1]
		back = a.back(y, c.day)
	}
	reachX, reachY := x != nil && len(forward) == 0, y != nil && len(back) == 0
	var dust []Reason
	switch {
	case reachX:
		p.from, p.path = x, pathForward
		p.held, dust = a.heldAt(x, c.day)
		if !reachY {
			p.notes = append(p.notes, oneSided(x, "forward"))
		}
		p.notes = append(p.notes, a.carriers.established(x.MarketDate, max(c.day, x.through))...)
	case reachY:
		p.from, p.path = y, pathBack
		p.held, dust = a.heldAt(y, c.day)
		p.notes = append(p.notes, oneSided(y, "back"))
		if !p.covered && a.carriers.covered.gap(c.day).From == "" && p.held.equal(holdings{}) {
			p.notes = append(p.notes, Reason{
				Code: "empty_before_history",
				Text: fmt.Sprintf("the account held nothing at the end of %s, the day before its history, as the store holds it, starts", c.day),
			})
		}
		p.notes = append(p.notes, a.carriers.established(mustAddDays(c.day, 1), y.through)...)
	default:
		for _, r := range slices.Concat(unstood, forward, back) {
			if !slices.ContainsFunc(p.reasons, func(o Reason) bool { return sameReason(o, r) }) {
				p.reasons = append(p.reasons, r)
			}
		}
		return p
	}
	p.notes = append(p.notes, dust...)
	return p
}

// latest returns the index in a's chain of the latest anchor whose market
// date is on or before the day d, -1 for none.
func (a *account) latest(d nytime.Date) int {
	k, _ := slices.BinarySearchFunc(a.chain, d, func(x *anchor, d nytime.Date) int {
		if x.MarketDate > d {
			return 1
		}
		return -1
	})
	return k - 1
}

// inDoubt returns the reason disagrees of each of a's crossable stretches
// that do not agree whose days hold the day c (D17, D19): from its first
// anchor's market date to the day before the last day whose rows its
// second may hold, and, when its first anchor was fetched outside a
// session, every day whose last session is that anchor's market date,
// which, when the second is of the same market date, are the second's
// days too. k is the index in a's chain of the latest anchor whose market
// date is on or before the day, -1 for none: no stretch from a later
// anchor holds the day; and, the anchors' market dates and the last days
// whose rows they may hold being in order, once a stretch's second may
// hold no row of a day after the day, and its first's market date is
// before the day's last session, no stretch before it holds the day.
func (a *account) inDoubt(k int, c calendarDay) []Reason {
	var out []Reason
	for j := min(k, len(a.stretches)-1); j >= 0 && (c.day < a.chain[j+1].through || a.chain[j].MarketDate == c.session); j-- {
		if s := a.stretches[j]; s.Crossable && !s.Agrees && (c.day < a.chain[j+1].through || !a.chain[j].InSession) {
			out = append(out, disagreeing(s))
		}
	}
	slices.Reverse(out)
	return out
}

// standing returns the index in a's chain of the anchor that stands for
// the day c, -1 for none (D18, D19): of the anchors fetched outside a
// session whose market date is the day's last session, the first, by
// fetch, whose holdings at the end of the day no row of unknown amount,
// quantity or day may enter, nor a doubt that no stretch settles (doubtsIn),
// and whose path to the day crosses only covered days: every day after it
// to the last day whose rows the anchor may hold. When none does, it
// returns what keeps each of them from it: each such row (unknown_row),
// each such doubt, and the first of those days that no carrier covers
// (not_whole). A crossable stretch from one of them that does not agree
// leaves the day to no anchor, as inDoubt says first.
func (a *account) standing(c calendarDay) (int, []Reason) {
	var why []Reason
	for i := a.firstOf(c.session); i < len(a.chain) && a.chain[i].MarketDate == c.session; i++ {
		x := a.chain[i]
		if x.InSession || x.Kind == KindStart {
			continue
		}
		unknown := append(a.unknownIn(x, c.day), a.doubtsIn(x, c.day)...)
		g, gapped := a.carriers.covered.firstOut(mustAddDays(c.day, 1), x.through)
		if len(unknown) == 0 && !gapped {
			return i, nil
		}
		if gapped {
			why = append(why, a.carriers.gapAt(g, false))
		}
		why = append(why, unknown...)
	}
	return -1, why
}

// ownOf returns the anchor whose own day c is, D18's exact candidate,
// whether or not it stands for the day: the first, by fetch, of a's
// admitted anchors fetched outside a session whose market date is the
// day's last session; nil when none is. Of those, standing gives the one
// that stands for the day, the first that nothing keeps from it.
func (a *account) ownOf(c calendarDay) *anchor {
	for i := a.firstOf(c.session); i < len(a.chain) && a.chain[i].MarketDate == c.session; i++ {
		if !a.chain[i].InSession && a.chain[i].Kind != KindStart {
			return a.chain[i]
		}
	}
	return nil
}

// firstOf returns the index in a's chain of the first anchor whose market
// date is d or later, len(a.chain) when none is.
func (a *account) firstOf(d nytime.Date) int {
	i, _ := slices.BinarySearchFunc(a.chain, d, func(x *anchor, d nytime.Date) int { return cmp.Compare(x.MarketDate, d) })
	return i
}

// confirmed reports whether the window of the day d of the anchor at index
// e of a's chain, which stands for it, is confirmed (D19): the rows posted
// between the anchor's fetch and the end of the day, which its holdings
// are taken with. It is when (a) the anchor was fetched at or after the
// end of the day, so that the window holds no time, and it places no row
// that moved something by assumption, which (a) does not confirm (R4);
// (b) a carrier covers every day from its market date to the day, so that
// the store holds their rows whole; or (c) every stretch from it to the
// first admitted anchor fetched at or after the end of the day agrees,
// crossable or not, so that what the rows do not explain is within the
// tolerance.
func (a *account) confirmed(e int, d nytime.Date) bool {
	x := a.chain[e]
	end, err := clock(d, 24)
	if err != nil {
		return false
	}
	if !x.FetchedAt.Before(end) && len(x.doubts) == 0 || a.carriers.covered.every(x.MarketDate, d) {
		return true
	}
	for k := e; k < len(a.stretches); k++ {
		if !a.stretches[k].Agrees {
			return false
		}
		if !a.chain[k+1].FetchedAt.Before(end) {
			return true
		}
	}
	return false
}

// forward returns what breaks the path forward from x, an anchor whose
// market date is on or before d, to d: the first day that no carrier
// covers from x's market date to d, or, when it is later, to the last day
// whose rows x may hold, whose rows booked after d the path undoes; each
// row of unknown amount, quantity or day that may enter what the account
// held at the end of d by x's path; and each doubt that no stretch settles
// that it rests on (doubtsIn). None when the path reaches d.
func (a *account) forward(x *anchor, d nytime.Date) []Reason {
	var out []Reason
	if g, ok := a.carriers.covered.firstOut(x.MarketDate, max(d, x.through)); ok {
		out = append(out, a.carriers.gapAt(g, false))
	}
	return slices.Concat(out, a.unknownIn(x, d), a.doubtsIn(x, d))
}

// back returns what breaks the path back from y, an anchor whose market
// date is after d, to d: the last day that no carrier covers after d to
// the last day whose rows y may hold, its market date or the day of a
// fetch before a session opened; each row of unknown amount, quantity or
// day that may enter what the account held at the end of d by y's path;
// and each doubt that no stretch settles that it rests on (doubtsIn). None
// when the path reaches d.
func (a *account) back(y *anchor, d nytime.Date) []Reason {
	var out []Reason
	if g, ok := a.carriers.covered.lastOut(mustAddDays(d, 1), y.through); ok {
		out = append(out, a.carriers.gapAt(g, true))
	}
	return slices.Concat(out, a.unknownIn(y, d), a.doubtsIn(y, d))
}

// unknownIn returns, as the reason unknown_row, each of a's counted rows of
// unknown amount, quantity or day that may enter what a held at the end of
// d by x's path (row.mayEnter): one that x places by assumption may enter
// it whichever day d is.
func (a *account) unknownIn(x *anchor, d nytime.Date) []Reason {
	var out []Reason
	for _, r := range a.unknown {
		if r.mayEnter(x, d) {
			out = append(out, r.unknownRow())
		}
	}
	return out
}

// unknownRow returns r, a row of unknown amount, quantity or day, as the
// reason unknown_row.
func (r *row) unknownRow() Reason {
	var what []string
	if r.cashUnknown {
		what = append(what, "amount")
	}
	if len(r.idsUnknown) > 0 {
		what = append(what, "quantity of "+strings.Join(r.idsUnknown, " and "))
	}
	if r.undated {
		what = append(what, "day")
	}
	return Reason{
		Code: "unknown_row", IDs: r.idsUnknown, Refs: []string{r.Ref},
		Text: fmt.Sprintf("the store could not read %s's %s", r.Ref, strings.Join(what, " or ")),
	}
}

// heldAt returns what a held at the end of d by x's path, its opening
// holdings and the sums to d, and the notes on it: a holding within 50
// millionths of 0 for each History row of it that enters the path is taken
// as 0, noted dust, since History writes four places of each.
func (a *account) heldAt(x *anchor, d nytime.Date) (holdings, []Reason) {
	h := x.open.clone()
	h.add(a.sums.at(d), 1)
	var notes []Reason
	for _, id := range slices.Sorted(maps.Keys(h.micros)) {
		m := h.micros[id]
		if abs(m) > historyTolerance*int64(len(a.history[id])) {
			continue
		}
		n := a.historyRows(x, d, id)
		if abs(m) > historyTolerance*int64(n) {
			continue
		}
		delete(h.micros, id)
		notes = append(notes, Reason{
			Code: "dust", IDs: []string{id},
			Text: fmt.Sprintf("a holding of %s %s, within 50 millionths of 0 for each of the %d History rows of it on the path from %s, is taken as 0",
				formatMicros(m), id, n, x.Snapshot),
		})
	}
	return h, notes
}

// historyRows counts a's History rows of the instrument id that enter what
// a held at the end of d by x's path.
func (a *account) historyRows(x *anchor, d nytime.Date, id string) int {
	n := 0
	for _, r := range a.history[id] {
		if r.enters(x, d) {
			n++
		}
	}
	return n
}

// windows finds the window of each of places, a's days in order, whose
// holdings an anchor that stands for it gives: the counted rows that enter
// what a held at the end of the day by the anchor's path (row.enters).
// Those are the rows of exactly one of two sets, the rows posted at or
// before the anchor's fetch and the rows booked on or before the day, each
// a prefix of a's rows in one of their two orders, by when they were
// posted (byPosting) and by day (rows). A row that joins either prefix, or
// leaves it, joins the window or leaves it. The days being in order, the
// second prefix only grows; and so does the first, since the anchor that
// stands for a later day was fetched no earlier than the one that stands
// for an earlier day. What keeps an anchor from a day and not from a later
// one keeps every later anchor of its market date from the earlier day too
// (standing): a row of unknown amount or quantity posted before its fetch
// and booked after the earlier day, which a later anchor holds as well; or
// a day after the earlier day that no carrier covers, which a later
// anchor's holdings cross as well, the last day whose rows it may hold
// being no earlier. Were one fetched earlier, the rows posted between the
// two fetches would leave the first prefix as they joined it. So finding
// every day's window costs a's rows and the windows' rows, and not every
// row for each day: it returns how many rows it visits, each time that one
// joins or leaves the window and each time that it puts one in a day's.
func (a *account) windows(places []place) int {
	// in are the rows of the window, by index in a's rows.
	in := map[int]bool{}
	visits := 0
	toggle := func(r *row) {
		visits++
		if in[r.index] {
			delete(in, r.index)
		} else {
			in[r.index] = true
		}
	}
	posted, booked := 0, 0
	for j := range places {
		p := &places[j]
		if p.path != pathAt {
			continue
		}
		t := p.from.FetchedAt
		for ; posted < len(a.byPosting) && !t.Before(a.byPosting[posted].at); posted++ {
			toggle(a.byPosting[posted])
		}
		for ; posted > 0 && t.Before(a.byPosting[posted-1].at); posted-- {
			toggle(a.byPosting[posted-1])
		}
		for ; booked < len(a.rows) && a.rows[booked].Day <= p.day; booked++ {
			toggle(a.rows[booked])
		}
		for _, k := range slices.Sorted(maps.Keys(in)) {
			p.window = append(p.window, a.rows[k])
		}
		visits += len(in)
	}
	return visits
}

// noAnchor returns the reason no_anchor of a, which has no admitted
// anchor: its snapshots, each with why it was refused. It is the same on
// each of a's days, so that it is worked out once, and its refs are not
// shared with a reason that appends to them.
func (a *account) noAnchor() Reason {
	if a.none == nil {
		a.none = new(a.noAnchorOf())
	}
	r := *a.none
	r.Refs = slices.Clip(r.Refs)
	return r
}

// noAnchorOf returns noAnchor's reason of a.
func (a *account) noAnchorOf() Reason {
	r := Reason{Code: "no_anchor", Text: "the store holds no snapshot of the account"}
	if len(a.anchors) == 0 {
		return r
	}
	var parts []string
	for _, x := range a.anchors {
		var why []string
		for _, f := range x.Refused {
			if !slices.Contains(why, f.Code) {
				why = append(why, f.Code)
			}
		}
		r.Refs = append(r.Refs, x.Snapshot)
		parts = append(parts, x.Snapshot+" ("+strings.Join(why, ", ")+")")
	}
	r.Text = "none of the account's snapshots anchors it: " + strings.Join(parts, ", ")
	return r
}

// disagreeing returns the reason disagrees of a day of s, a crossable
// stretch that does not agree: its anchors, and what the rows do not
// explain.
func disagreeing(s Stretch) Reason {
	ids, delta := deltaText(s)
	return Reason{
		Code: "disagrees", IDs: ids, Refs: []string{s.From, s.To},
		Text: fmt.Sprintf("%s to %s does not agree: the rows posted between them leave %s unexplained, which its candidates may explain",
			s.From, s.To, delta),
	}
}

// deltaText returns the instruments of what the rows do not explain of s,
// Δ, by id, and Δ in words, its cash and then each instrument; "" when it
// is 0.
func deltaText(s Stretch) ([]string, string) {
	ids := slices.Sorted(maps.Keys(s.Micros))
	var parts []string
	if s.CashCents != 0 {
		parts = append(parts, formatCents(s.CashCents)+" of cash")
	}
	for _, id := range ids {
		parts = append(parts, formatMicros(s.Micros[id])+" "+id)
	}
	return ids, strings.Join(parts, " and ")
}

// oneSided returns the note one_sided of a day that only the path from x,
// going way, reaches.
func oneSided(x *anchor, way string) Reason {
	return Reason{Code: "one_sided", Refs: []string{x.Snapshot}, Text: fmt.Sprintf("only the path %s from %s reaches the day", way, x.Snapshot)}
}

// sameReason reports whether a and b say the same.
func sameReason(a, b Reason) bool {
	return a.Code == b.Code && a.Text == b.Text && slices.Equal(a.IDs, b.IDs) && slices.Equal(a.Refs, b.Refs)
}
