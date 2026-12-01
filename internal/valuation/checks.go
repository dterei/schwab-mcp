package valuation

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The checks of a path's holdings (D28 of the design, as R2 of its
// revisions adds to them). They run on an account's days once every day is
// placed, since a check of a path looks at all of its days at once, and
// before the prices step: a day that a check finds wrong is left to no
// path, so that nothing prices it. A day that a crossable stretch that
// does not agree leaves to no path (inDoubt) is not checked, nor does a
// check decide it again.

// identityChanges are the actions of History's rows, in lower case, that
// write a change of a security's identity as two rows of two securities,
// the new one's shares in and the old CUSIP's out (D24): earlier rows of
// the old ticker then push one of them below 0.
var identityChanges = []string{"reverse split", "stock merger", "name change", "conversion"}

// A piece is the days of places, an account's days in order, whose
// holdings come from one anchor by one way, back, at or forward, by their
// indexes, in order.
type piece struct {
	x    *anchor
	path string
	days []int
}

// piecesOf returns the pieces of places: each anchor's days back, at and
// forward, in order of their first day.
func piecesOf(places []place) []*piece {
	type key struct {
		x    *anchor
		path string
	}
	var out []*piece
	byKey := map[key]*piece{}
	for i, p := range places {
		if p.from == nil {
			continue
		}
		k := key{p.from, p.path}
		pc := byKey[k]
		if pc == nil {
			pc = &piece{x: p.from, path: p.path}
			byKey[k] = pc
			out = append(out, pc)
		}
		pc.days = append(pc.days, i)
	}
	return out
}

// check leaves to no path the days of places, a's days in order, that the
// checks of D28 find wrong, each with every reason that a check gives it;
// instruments name the options. Of each anchor's days, back, at and
// forward, each a piece (piecesOf):
//
//   - a holding below 0 by more than History's places, on a run of days
//     whose first day holds no row that opens a short of it, and that does
//     not hold the market date of the piece's anchor holding it short,
//     voids the piece, every day of it (negative_holding,
//     negativeRuns): the row missing, or the one too many, may be on any
//     day between the run and the anchor (DC example A);
//   - an opening row of an option on a day of a piece back or forward,
//     whose direction what the path holds of the option just before it
//     contradicts, an opening sale while long or an opening buy while
//     short, leaves every day of the piece to the option's expiration to no
//     path (option_without_end, R2): a row of the option's end is missing;
//   - an option held on a day after its expiration, back or forward, leaves
//     that day to no path (option_without_end); an anchor's own day is not
//     checked, since Schwab's snapshots may hold an option after its
//     expiration (DU Appendix A.4);
//   - a day by any path that one of a pair of rows that should move the
//     account together enters and the other does not is left to no path:
//     an option's end and the trade of its underlying at its strike that an
//     assignment or an exercise brings, within five sessions after it
//     (assignment_unaligned), on which the account holds neither; or a
//     sweep and its opposite, booked on two days (sweep_split), on which
//     one of them moves the account's cash and the other not.
func (a *account) check(places []place, instruments map[string]history.ValInstrument) {
	why := map[int][]Reason{}
	add := func(i int, r Reason) {
		if !slices.ContainsFunc(why[i], func(o Reason) bool { return sameReason(o, r) }) {
			why[i] = append(why[i], r)
		}
	}
	// rowDays are the days of a's rows of each instrument, in order, each
	// once, found once for each.
	rowDays := map[string][]nytime.Date{}
	daysOf := func(id string) []nytime.Date {
		if days, ok := rowDays[id]; ok {
			return days
		}
		var days []nytime.Date
		for _, r := range a.rows {
			if (r.moved.micros[id] != 0 || slices.Contains(r.idsUnknown, id)) && (len(days) == 0 || days[len(days)-1] != r.Day) {
				days = append(days, r.Day)
			}
		}
		rowDays[id] = days
		return days
	}
	for _, pc := range piecesOf(places) {
		for _, r := range a.negativeRuns(pc, places, instruments, daysOf) {
			for _, i := range pc.days {
				add(i, r)
			}
		}
		if pc.path == pathAt {
			continue
		}
		for _, c := range a.contradictions(pc, places, instruments) {
			v := instruments[c]
			for _, i := range pc.days {
				if v.Expiration == "" || places[i].day <= v.Expiration {
					add(i, withoutEnd(c, v, true))
				}
			}
		}
		for _, i := range pc.days {
			for _, id := range slices.Sorted(maps.Keys(places[i].held.micros)) {
				if v := instruments[id]; v.Kind == "option" && v.Expiration != "" && places[i].day > v.Expiration {
					add(i, withoutEnd(id, v, false))
				}
			}
		}
	}
	pairs := a.pairs(instruments)
	for i, p := range places {
		if p.from == nil {
			continue
		}
		for _, pr := range pairs {
			if pr.a.enters(p.from, p.day) != pr.b.enters(p.from, p.day) {
				add(i, pr.reason)
			}
		}
	}
	for i, rs := range why {
		p := &places[i]
		p.from, p.path, p.held, p.reasons, p.notes = nil, "", holdings{}, rs, nil
	}
}

// negativeRuns returns the reason negative_holding of each instrument that
// a day of pc, a piece of places, holds below 0 on a run of days that
// nothing explains (check). Such a day holds it below 0 by more than
// History's places, since heldAt takes a holding within them as 0. Its run
// is the days, one after another, that the piece's path, O + L(D), holds
// it below 0 by as much: found along the days of the account's rows of it,
// which daysOf gives and on which alone that changes, and not along the
// piece's days, since the series' first day, or a day that no carrier
// covers, may cut off the start of a run that a row before it opened. The
// run is explained when a counted row of the account booked on its first
// day opens a short of it, or when the piece's anchor holds it short and
// the run holds the anchor's market date. Its text names the likely cause:
// an option without the row of its end, a change of identity that History
// writes as two rows of two securities, two securities of one id, or else
// a row missing or one too many.
func (a *account) negativeRuns(pc *piece, places []place, instruments map[string]history.ValInstrument, daysOf func(string) []nytime.Date) []Reason {
	var ids []string
	for _, i := range pc.days {
		for id, m := range places[i].held.micros {
			if m < 0 && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	x := pc.x
	var out []Reason
	for _, id := range ids {
		days := daysOf(id)
		// below reports whether the path holds id below 0 at the end of d by
		// more than History's places, as heldAt takes a holding as 0.
		below := func(d nytime.Date) bool {
			h := x.open.micros[id] + a.sums.at(d).micros[id]
			return h < -historyTolerance*int64(a.historyRows(x, d, id))
		}
		var end nytime.Date
		for _, i := range pc.days {
			d := places[i].day
			if places[i].held.micros[id] >= 0 || end != "" && d <= end {
				continue
			}
			// p is the index of the last row day on or before d, -1 for none;
			// the path holds id on d as it does at the end of that day.
			p, found := slices.BinarySearch(days, d)
			if !found {
				p--
			}
			// The run starts on the row day after the last one before d on
			// which the path holds id at 0 or more; on the first row day
			// when the path holds it so before every row; and "", before
			// every row, when it does not.
			start := nytime.Date("")
			j := p - 1
			for j >= 0 && below(days[j]) {
				j--
			}
			switch {
			case j >= 0:
				start = days[j+1]
			case p >= 0 && !below(mustAddDays(days[0], -1)):
				start = days[0]
			}
			// It ends on the day before the first row day after d on which
			// the path holds id at 0 or more, everyDay when none does.
			end = everyDay
			for _, e := range days[p+1:] {
				if !below(e) {
					end = mustAddDays(e, -1)
					break
				}
			}
			reaches := (start == "" || start <= x.MarketDate) && end >= x.MarketDate
			if start != "" && a.opensShortOn(id, start) || x.held.micros[id] < 0 && reaches {
				continue
			}
			out = append(out, a.negative(id, instruments[id]))
			break
		}
	}
	return out
}

// opensShortOn reports whether a counted row of a booked on the day d opens
// a short of the instrument id: a sale of it that may open a short
// position, a short sale, an option written or a leg whose positionEffect
// is OPENING (history.ValMove.OpensShort).
func (a *account) opensShortOn(id string, d nytime.Date) bool {
	i, _ := slices.BinarySearchFunc(a.rows, d, func(r *row, d nytime.Date) int { return strings.Compare(string(r.Day), string(d)) })
	for ; i < len(a.rows) && a.rows[i].Day == d; i++ {
		if slices.ContainsFunc(a.rows[i].Moves, func(m history.ValMove) bool {
			return m.Instrument == id && m.Micros != nil && *m.Micros < 0 && (m.OpensShort || m.PositionEffect == "OPENING")
		}) {
			return true
		}
	}
	return false
}

// negative returns the reason negative_holding of the instrument id, v, of
// a, with the likely cause: an option, which a row of its end that the
// store lacks leaves held, or held the other way, before its opening row
// (D29); a row of a's that changes its identity (D24); two securities that
// share its id (D12); or else a row missing or one too many. Its text
// names no day or anchor, so that the days of each path it voids are one
// issue.
func (a *account) negative(id string, v history.ValInstrument) Reason {
	cause := "a row of it that the store lacks, or one that it holds too many"
	switch {
	case v.Kind == "option":
		cause = "a row of its end, Expired, Assigned or Exercised, that the store lacks, or one of the wrong sign"
	case slices.ContainsFunc(a.rows, func(r *row) bool {
		return r.Source == "file" && slices.Contains(identityChanges, strings.ToLower(r.Kind)) && r.moved.micros[id] != 0
	}):
		cause = "a change of its identity, which History writes as two rows of two securities, the new one's shares in and the old CUSIP's out (D24)"
	case v.Conflict != "":
		cause = "two securities that share its id: " + v.Conflict
	}
	return Reason{
		Code: "negative_holding", IDs: []string{id},
		Text: fmt.Sprintf("a path holds %s below 0, by more than History's places allow, from a day on which no row opens a short of it, "+
			"and not up to an anchor that holds it short: likely %s; the row at fault may be on any day between there and the path's anchor, "+
			"so that none of the path's days is known", id, cause),
	}
}

// contradictions returns the options of which an opening row booked on a
// day of pc, a piece of places back or forward, goes against what the
// path holds of the option at the end of the day before (R2): an opening
// sale while it holds the option long, or an opening buy while it holds
// it short, by more than History's places. That an opening row of a
// written option comes while the path holds it long is what a row of the
// option's end missing leaves on a path back from after its expiration, as
// of a covered call that expired with no row of it.
func (a *account) contradictions(pc *piece, places []place, instruments map[string]history.ValInstrument) []string {
	first, last := places[pc.days[0]].day, places[pc.days[len(pc.days)-1]].day
	var out []string
	// The rows booked from first to last, which a's rows hold in order of
	// day, so that the pieces of all of a's anchors cost a's rows once.
	i, _ := slices.BinarySearchFunc(a.rows, first, func(r *row, d nytime.Date) int { return strings.Compare(string(r.Day), string(d)) })
	for _, r := range a.rows[i:] {
		if r.Day > last {
			break
		}
		for _, id := range slices.Sorted(maps.Keys(r.moved.micros)) {
			if instruments[id].Kind != "option" || slices.Contains(out, id) || !opens(r, id) {
				continue
			}
			before := mustAddDays(r.Day, -1)
			held := pc.x.open.micros[id] + a.sums.at(before).micros[id]
			tol := historyTolerance * int64(a.historyRows(pc.x, before, id))
			if q := r.moved.micros[id]; q < 0 && held > tol || q > 0 && held < -tol {
				out = append(out, id)
			}
		}
	}
	return out
}

// withoutEnd returns the reason option_without_end of the option id, v:
// held after its expiration, or, when opening says so, opened against
// what the path holds of it (R2). Its text names no day or anchor.
func withoutEnd(id string, v history.ValInstrument, opening bool) Reason {
	r := Reason{Code: "option_without_end", IDs: []string{id}}
	if opening {
		r.Text = fmt.Sprintf("an opening row of %s goes against what a path holds of it just before it, an opening sale while long or an opening buy "+
			"while short: a row of its end is missing, so that what the path holds of it to its expiration, %s, is not known", id, v.Expiration)
		return r
	}
	r.Text = fmt.Sprintf("%s expired on %s, and a path holds it after then: a row of its end, Expired, Assigned or Exercised, is missing", id, v.Expiration)
	return r
}

// A pair is two counted rows of an account that should move it together,
// and the reason of a day that one of them enters by its path and the
// other does not (check).
type pair struct {
	a, b   *row
	reason Reason
}

// pairs returns a's pairs (check), in order:
//
//   - an option's end, a History Assigned, Exercised or Exchange or
//     Exercise row or another row of no cash that moves only the option
//     and opens no position of it, and the trade of its underlying booked
//     within five sessions after it, of the contracts times the multiplier
//     in shares, at a price within half a cent of the strike, which an
//     assignment or an exercise brings, as History books the stock on the
//     day of settlement (RM example 4);
//   - a sweep and its opposite in the account (PairKind sweep), booked on
//     two days.
func (a *account) pairs(instruments map[string]history.ValInstrument) []pair {
	var out []pair
	byRef := map[string]*row{}
	for _, r := range a.rows {
		byRef[r.Ref] = r
	}
	for i, r := range a.rows {
		if r.PairKind == "sweep" && r.PairAccountID == a.ID {
			if o := byRef[r.PairRef]; o != nil && o.Day != r.Day && o.index > i {
				out = append(out, pair{r, o, Reason{
					Code: "sweep_split", Refs: []string{r.Ref, o.Ref},
					Text: fmt.Sprintf("%s and %s, a sweep and its opposite, are booked on %s and %s, so that on the days between, one of them moves "+
						"the account's cash and the other does not, though where a swept balance sits is not known (S7)", r.Ref, o.Ref, r.Day, o.Day),
				}})
			}
		}
		if len(r.moved.micros) != 1 || r.moved.cash != 0 || r.cashUnknown {
			continue
		}
		var id string
		for c := range r.moved.micros {
			id = c
		}
		v := instruments[id]
		if v.Kind != "option" || v.Underlying == "" || opens(r, id) || r.Source == "file" && strings.ToLower(r.Kind) == "expired" {
			continue
		}
		multiplier := v.Multiplier
		if multiplier == 0 {
			multiplier = 100
		}
		shares := int64(math.Round(float64(abs(r.moved.micros[id])) * multiplier))
		last, ok := session(r.Day, splitSessions)
		if !ok {
			continue
		}
		for _, o := range a.rows[i+1:] {
			if o.Day > last {
				break
			}
			if o.Day == r.Day || abs(o.moved.micros[v.Underlying]) != shares || !slices.ContainsFunc(o.Moves, func(m history.ValMove) bool {
				return m.Instrument == v.Underlying && m.Price != nil && math.Abs(*m.Price-v.Strike) <= 0.005
			}) {
				continue
			}
			out = append(out, pair{r, o, Reason{
				Code: "assignment_unaligned", IDs: []string{id, v.Underlying}, Refs: []string{r.Ref, o.Ref},
				Text: fmt.Sprintf("%s ends %s on %s, and %s trades %s of %s at its strike on %s, as an assignment or an exercise brings, "+
					"so that on the days between, the account holds neither (S4)", r.Ref, id, r.Day, o.Ref, formatMicros(shares), v.Underlying, o.Day),
			}})
			break
		}
	}
	return out
}
