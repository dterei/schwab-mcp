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
// placed, and before the prices step: a day that a check finds wrong is
// left to no path, so that nothing prices it. A check of a path looks at
// every day that the path gives, not only at the days that the series asks
// for, so that a day's mark does not depend on which days those are. A day
// that a crossable stretch that does not agree leaves to no path
// (inDoubt) is not checked, nor does a check decide it again.

// identityChanges are the actions of History's rows, in lower case, that
// write a change of a security's identity as two rows of two securities,
// the new one's shares in and the old CUSIP's out (D24): earlier rows of
// the old ticker then push one of them below 0.
var identityChanges = []string{"reverse split", "stock merger", "name change", "conversion"}

// A piece is the days that an anchor's path one way, back, at or forward,
// may give: x is the anchor, k its index in its account's chain, and its
// days are from from to to, both included, "" for no first day and
// everyDay for no last. Back, they are the days from the market date of
// the anchor before x, whose path forward gives them too, to the day
// before x's market date; at, the days from x's market date to the sixth
// after it, which hold those whose last session it is; forward, the days
// from x's market date to the day before the next anchor's. Which of them
// the path gives, reaches says.
type piece struct {
	x        *anchor
	k        int
	path     string
	from, to nytime.Date
}

// pieceOf returns the piece of the anchor at index k of a's chain that goes
// the way path says.
func (a *account) pieceOf(k int, path string) piece {
	x := a.chain[k]
	pc := piece{x: x, k: k, path: path, from: x.MarketDate, to: everyDay}
	switch path {
	case pathAt:
		// No run of days without a session since 2000 is longer than six;
		// of the days to the sixth after x's market date, those whose last
		// session is later x stands for none of (reaches).
		pc.to = mustAddDays(x.MarketDate, 6)
	case pathBack:
		pc.from, pc.to = "", mustAddDays(x.MarketDate, -1)
		if k > 0 {
			pc.from = a.chain[k-1].MarketDate
		}
	case pathForward:
		if k+1 < len(a.chain) {
			pc.to = mustAddDays(a.chain[k+1].MarketDate, -1)
		}
	}
	return pc
}

// reaches reports whether the path of pc gives the day d, one of its
// days, as place finds it: at, when its anchor stands for the day; back or
// forward, when nothing breaks the path from its anchor to the day (back,
// forward), whether or not place takes the other anchor's path for it.
func (a *account) reaches(pc piece, d nytime.Date) bool {
	s, ok := sessionOf(d)
	if !ok {
		return false
	}
	switch pc.path {
	case pathAt:
		c := calendarDay{d, s}
		e, _ := a.standing(c)
		return e == pc.k && len(a.inDoubt(a.latest(d), c)) == 0
	case pathBack:
		return len(a.back(pc.x, d)) == 0
	}
	return len(a.forward(pc.x, d)) == 0
}

// check leaves to no path the days of places, a's days in order, that the
// checks of D28 find wrong, each with every reason that a check gives it;
// instruments name the options. Each anchor's days back, at and forward
// are a piece (pieceOf), which the first two checks look at whole, every
// day that its path gives, whichever of them places holds, and whose days
// in places they void:
//
//   - a holding below 0 by more than History's places, on a run of days
//     that holds a day that the piece's path gives, whose first day holds
//     no row that opens a short of it, and that holds the market date of no
//     anchor that holds it short as much as the path does, voids the piece,
//     every day of it (negative_holding, negativeRuns): the row missing, or
//     the one too many, may be on any day between the run and the anchor
//     (DC example A); and, of a piece back or forward, each of the anchor's
//     own days whose window holds a row of the instrument that the path
//     crosses too, posted after the anchor's fetch going forward and at or
//     before it going back, which may be that row;
//   - an opening row of an option booked on the day after a day of a piece
//     back or forward, whose direction what the path holds of the option at
//     the end of that day contradicts, an opening sale while long or an
//     opening buy while short, leaves every day of the piece to the
//     option's expiration to no path (option_without_end, R2): a row of the
//     option's end is missing, or is a row that the holding rests on, in
//     doubt or of an unknown quantity, which each day names too (restsOn);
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
	// voids are the reasons negative_holding of each piece, by its anchor
	// and way, and ends the options that an opening row on it contradicts,
	// with what that rests on, each worked out once.
	type key struct {
		x    *anchor
		path string
	}
	voids, ends := map[key][]Reason{}, map[key][]contradiction{}
	checked := map[key]bool{}
	index := map[*anchor]int{}
	for k, x := range a.chain {
		index[x] = k
	}
	checkPiece := func(x *anchor, path string) {
		if k := (key{x, path}); !checked[k] {
			checked[k] = true
			pc := a.pieceOf(index[x], path)
			voids[k] = a.negativeRuns(pc, instruments)
			if path != pathAt {
				ends[k] = a.contradictions(pc, instruments)
			}
		}
	}
	for _, p := range places {
		if p.from == nil {
			continue
		}
		checkPiece(p.from, p.path)
		if p.path == pathAt {
			checkPiece(p.from, pathBack)
			checkPiece(p.from, pathForward)
		}
	}
	pairs := a.pairs(instruments)
	for i, p := range places {
		if p.from == nil {
			continue
		}
		k := key{p.from, p.path}
		for _, r := range voids[k] {
			add(i, r)
		}
		for _, c := range ends[k] {
			if v := instruments[c.id]; v.Expiration == "" || p.day <= v.Expiration {
				add(i, withoutEnd(c.id, v, true))
				for _, r := range c.rests {
					add(i, r)
				}
			}
		}
		if p.path == pathAt {
			for _, path := range []string{pathBack, pathForward} {
				for _, r := range voids[key{p.from, path}] {
					if a.crossedIn(p.from, p.day, r.IDs[0], path == pathForward) {
						add(i, r)
					}
				}
			}
		} else {
			for _, id := range slices.Sorted(maps.Keys(p.held.micros)) {
				if v := instruments[id]; v.Kind == "option" && v.Expiration != "" && p.day > v.Expiration {
					add(i, withoutEnd(id, v, false))
				}
			}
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

// crossedIn reports whether the window of the day d of the anchor x, which
// stands for it, holds a counted row of a's that moved the instrument id,
// by a quantity known or not, posted after x's fetch when after says so,
// else at or before it (windows).
func (a *account) crossedIn(x *anchor, d nytime.Date, id string, after bool) bool {
	return slices.ContainsFunc(a.rows, func(r *row) bool {
		before, _ := r.postedBy(x.FetchedAt)
		return before != after && (slices.Contains(r.exact, id) || slices.Contains(r.idsUnknown, id)) && r.enters(x, d)
	})
}

// negativeRuns returns the reason negative_holding of each instrument that
// the path of pc, O + L(D) from its anchor, holds below 0 by more than
// History's places, as heldAt takes a holding within them as 0, on a day
// that the path gives (reaches), on a run of days that nothing explains
// (explained). The path's holding changes only on the days of the
// account's rows of the instrument, so that its runs are found along them,
// and the days from one of them to the next, or before the first, are
// looked at one by one only when the path holds it below 0 there. A run is
// the days, one after another, that the path holds it below 0 by as much,
// which may start before the piece's days, as before a day that no carrier
// covers, and end after them. Its text names the likely cause: an option
// without the row of its end, a change of identity that History writes as
// two rows of two securities, two securities of one id, or else a row
// missing or one too many.
func (a *account) negativeRuns(pc piece, instruments map[string]history.ValInstrument) []Reason {
	x := pc.x
	// lo and hi bound the days that the path may give: back, none before
	// the last day that no carrier covers before the last day whose rows x
	// may hold; forward, none from the first day after x's market date that
	// no carrier covers.
	lo, hi := pc.from, pc.to
	switch pc.path {
	case pathBack:
		r, ok := a.carriers.covered.run(x.through)
		if !ok {
			return nil
		}
		lo = max(lo, mustAddDays(r.From, -1))
	case pathForward:
		r, ok := a.carriers.covered.run(x.MarketDate)
		if !ok {
			return nil
		}
		hi = min(hi, r.To)
	}
	if lo > hi {
		return nil
	}
	ids := slices.Collect(maps.Keys(x.open.micros))
	for id := range a.sums.ids {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []Reason
	for _, id := range slices.Compact(ids) {
		var days []nytime.Date
		var sums []int64
		if st := a.sums.ids[id]; st != nil {
			days, sums = st.days, st.sums
		}
		// below reports whether the path holds id below 0 at the end of d by
		// more than History's places, as heldAt takes a holding as 0; none of
		// them is more than 50 millionths for each of a's History rows of it.
		below := func(d nytime.Date) bool {
			h := x.open.micros[id]
			if st := a.sums.ids[id]; st != nil {
				h += st.at(d)
			}
			return h < -historyTolerance*int64(len(a.history[id])) || h < -historyTolerance*int64(a.historyRows(x, d, id))
		}
		// j is the index of the last row day on or before lo, -1 for none:
		// the path holds id from each row day to the day before the next as
		// it does at the end of that day, and before the first as x does,
		// less what the rows posted by its fetch moved.
		j, found := slices.BinarySearch(days, lo)
		if !found {
			j--
		}
		for ; j < len(days) && (j < 0 || days[j] <= hi); j++ {
			from, to, h := lo, hi, x.open.micros[id]
			if j >= 0 {
				from, h = max(from, days[j]), h+sums[j]
			}
			if j+1 < len(days) {
				to = min(to, mustAddDays(days[j+1], -1))
			}
			if h >= 0 {
				continue
			}
			d := from
			for d <= to && (!below(d) || !a.reaches(pc, d)) {
				d = mustAddDays(d, 1)
			}
			if d > to {
				continue
			}
			start, end := runOf(days, d, below)
			if !a.explained(x, id, start, end) {
				out = append(out, a.negative(id, instruments[id]))
				break
			}
			// The days to the run's end are explained with it.
			if end == everyDay {
				break
			}
			if k, found := slices.BinarySearch(days, end); found {
				j = k
			} else {
				j = k - 1
			}
		}
	}
	return out
}

// runOf returns the run below 0 that holds the day d, on which a path
// holds an instrument below 0 as below says, which changes only on days,
// the days of the account's rows of it, in order: from the row day after
// the last one before d on which the path holds it at 0 or more; from the
// first row day when the path holds it so before every row; and from "",
// before every row, when it does not. It ends on the day before the first
// row day after d on which the path holds it at 0 or more, on everyDay
// when there is none.
func runOf(days []nytime.Date, d nytime.Date, below func(nytime.Date) bool) (start, end nytime.Date) {
	// p is the index of the last row day on or before d, -1 for none.
	p, found := slices.BinarySearch(days, d)
	if !found {
		p--
	}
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
	end = everyDay
	for _, e := range days[p+1:] {
		if !below(e) {
			end = mustAddDays(e, -1)
			break
		}
	}
	return start, end
}

// explained reports whether a run below 0 of the instrument id, from start
// to end ("" before every row, everyDay for no end), on the path from x,
// is explained (D28): when a counted row of a booked on its first day
// opens a short of it; or when it holds the market date of an admitted
// anchor of a that holds the id short as much as the path does: whose
// opening holdings of it are x's within 50 millionths for each History
// row of it posted between their fetches, so that the anchor's own path
// holds what x's does. x itself is such an anchor when it holds the id
// short.
func (a *account) explained(x *anchor, id string, start, end nytime.Date) bool {
	if start != "" && a.opensShortOn(id, start) {
		return true
	}
	for _, z := range a.chain {
		if z.held.micros[id] >= 0 || start != "" && start > z.MarketDate || end < z.MarketDate {
			continue
		}
		from, to := x.FetchedAt, z.FetchedAt
		if to.Before(from) {
			from, to = to, from
		}
		n := 0
		for _, r := range a.postedIn(from, to) {
			if r.Source == "file" && slices.Contains(r.exact, id) {
				n++
			}
		}
		if abs(z.open.micros[id]-x.open.micros[id]) <= historyTolerance*int64(n) {
			return true
		}
	}
	return false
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
			"and on the market date of no anchor that holds it short as much as the path does: likely %s; the row at fault may be on any day "+
			"between there and the path's anchor, so that none of the path's days is known", id, cause),
	}
}

// A contradiction is an option of which an opening row goes against what
// a path holds of it just before the row (R2), and the reasons of the rows
// that the holding rests on that may be the row of the option's end
// (restsOn).
type contradiction struct {
	id    string
	rests []Reason
}

// contradictions returns the options of which an opening row goes against
// what the path of pc, a piece back or forward, holds of the option at the
// end of the day before the row's, one of the piece's days (R2): an opening
// sale while it holds the option long, or an opening buy while it holds it
// short, by more than History's places. Those are the rows booked from the
// day after the piece's first day to the day after its last, which a's
// rows hold in order of day, so that the pieces of all of a's anchors cost
// a's rows once; whether or not the path gives the day before the row: a
// day that no carrier covers, which keeps the path from it, need not hold
// the row of the option's end either, so that the days that the path gives
// may lack it all the same. That an opening row of a written option comes
// while the path holds it long is what a row of the option's end missing
// leaves on a path back from after its expiration, as of a covered call
// that expired with no row of it; or a row of its end that may count and
// does not, or whose quantity is not known, which the path takes as moving
// none of it, and which is named with it.
func (a *account) contradictions(pc piece, instruments map[string]history.ValInstrument) []contradiction {
	var out []contradiction
	i := 0
	if pc.from != "" {
		i, _ = slices.BinarySearchFunc(a.rows, pc.from, func(r *row, d nytime.Date) int {
			if r.Day > d {
				return 1
			}
			return -1
		})
	}
	for _, r := range a.rows[i:] {
		before := mustAddDays(r.Day, -1)
		if before > pc.to {
			break
		}
		for _, id := range slices.Sorted(maps.Keys(r.moved.micros)) {
			if instruments[id].Kind != "option" || slices.ContainsFunc(out, func(c contradiction) bool { return c.id == id }) || !opens(r, id) {
				continue
			}
			held := pc.x.open.micros[id]
			if st := a.sums.ids[id]; st != nil {
				held += st.at(before)
			}
			tol := historyTolerance * int64(a.historyRows(pc.x, before, id))
			if q := r.moved.micros[id]; q < 0 && held > tol || q > 0 && held < -tol {
				out = append(out, contradiction{id, a.restsOn(pc.x, before, id)})
			}
		}
	}
	return out
}

// restsOn returns the reasons of the rows of the instrument id that what a
// held of it at the end of d by x's path rests on, each of which, of an
// option, may be the row of its end: each row in doubt that moves it, as
// the store counts it or taken otherwise, that no stretch settles
// (doubtsIn), and each counted row of an unknown quantity of it
// (unknownIn), that may enter that day by the path.
func (a *account) restsOn(x *anchor, d nytime.Date, id string) []Reason {
	var out []Reason
	for _, o := range a.doubts {
		if !o.settled && (o.r.moved.micros[id] != 0 || o.alt.micros[id] != 0 || slices.Contains(o.r.idsUnknown, id)) && o.r.mayEnter(x, d) {
			out = append(out, o.reason)
		}
	}
	for _, r := range a.unknown {
		if slices.Contains(r.idsUnknown, id) && r.mayEnter(x, d) {
			out = append(out, r.unknownRow())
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
